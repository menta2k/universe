package biz

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// flatcarSetup arms a machine on a Flatcar profile.
func flatcarSetup(t *testing.T) (*SessionUsecase, *MachineUsecase, *fakeSessionRepo, *fakeMachineRepo, *fakeEventRepo, *Machine) {
	t.Helper()
	machines, sessions, profiles := newFakeMachineRepo(), newFakeSessionRepo(), newFakeProfileRepo()
	profiles.byID["fc"] = &Profile{ID: "fc", Name: "fc", Version: 1, OSFamily: OSFlatcar, Release: "stable",
		SSHAuthorizedKeys: []string{"ssh-ed25519 AAAA k"}}
	evRepo := &fakeEventRepo{}
	events := NewEventRecorder(evRepo, &fakePublisher{}, testLogger())
	machineUC := NewMachineUsecase(machines, sessions, profiles, &fakeGate{enabled: true}, events, testLogger())
	m, err := machineUC.Register(context.Background(), RegisterInput{MAC: "52:54:00:fc:00:01", Name: "fc1", ProfileID: "fc"})
	if err != nil {
		t.Fatal(err)
	}
	armed, err := machineUC.Provision(context.Background(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	return NewSessionUsecase(sessions, machines, profiles, events, testLogger()), machineUC, sessions, machines, evRepo, armed
}

func allChecks(prod bool) []VerifyCheck {
	names := []string{"ssh_listening", "firewall_active", "networkd_active", "root_disk", "hostname", "update_conf"}
	if prod {
		names = append(names, "prod_address")
	}
	out := make([]VerifyCheck, len(names))
	for i, n := range names {
		out[i] = VerifyCheck{Name: n, OK: true}
	}
	return out
}

func states(t *testing.T, s *fakeSessionRepo, m *fakeMachineRepo, sid, mid string) (SessionState, ProvisionState, *Session) {
	t.Helper()
	sess, _ := s.GetByID(context.Background(), sid)
	mach, _ := m.GetByID(context.Background(), mid)
	return sess.State, mach.State, sess
}

func hasPhase(ev *fakeEventRepo, p Phase) bool {
	for _, e := range ev.stored {
		if e.Phase == p {
			return true
		}
	}
	return false
}

func TestFlatcarReportOKGoesVerifying(t *testing.T) {
	uc, _, sessions, machines, ev, armed := flatcarSetup(t)
	if err := uc.ReportInstall(context.Background(), armed.ActiveSessionID, InstallReport{Status: "ok", LogTail: ""}); err != nil {
		t.Fatal(err)
	}
	ss, ms, sess := states(t, sessions, machines, armed.ActiveSessionID, armed.ID)
	if ss != SessionVerifying || sess.VerifyingSince == nil || ms != StateInstalling {
		t.Errorf("session=%s since=%v machine=%s", ss, sess.VerifyingSince, ms)
	}
	if !hasPhase(ev, PhaseInstallReport) {
		t.Error("install_report not recorded")
	}
}

func TestFlatcarReportVerify(t *testing.T) {
	ctx := context.Background()
	okProbe := ProbeResult{Target: "10.0.0.10:22", OK: true}
	cases := []struct {
		name      string
		checks    []VerifyCheck
		probe     ProbeResult
		wantErr   error
		wantState SessionState
		wantMach  ProvisionState
		evidence  string
	}{
		{"all pass", allChecks(false), okProbe, nil, SessionCompleted, StateInstalled, ""},
		{"check fails", func() []VerifyCheck { c := allChecks(false); c[1].OK = false; return c }(),
			okProbe, nil, SessionFailed, StateFailed, "failed_checks"},
		{"probe fails", allChecks(false), ProbeResult{Target: "x:22", Error: "timeout"}, nil, SessionFailed, StateFailed, "ssh_probe"},
		{"missing check", allChecks(false)[:3], okProbe, ErrVerifyMalformed, SessionFailed, StateFailed, "reason"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uc, _, sessions, machines, ev, armed := flatcarSetup(t)
			_ = uc.ReportInstall(ctx, armed.ActiveSessionID, InstallReport{Status: "ok", LogTail: ""})
			err := uc.ReportVerify(ctx, armed.ActiveSessionID, tc.checks, tc.probe)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			ss, ms, sess := states(t, sessions, machines, armed.ActiveSessionID, armed.ID)
			if ss != tc.wantState || ms != tc.wantMach {
				t.Errorf("session=%s machine=%s", ss, ms)
			}
			if tc.evidence != "" && sess.Evidence[tc.evidence] == nil {
				t.Errorf("evidence lacks %s: %v", tc.evidence, sess.Evidence)
			}
			if !hasPhase(ev, PhaseVerifyReport) {
				t.Error("verify_report not recorded")
			}
		})
	}
}

func TestFlatcarReportVerifyNotVerifying(t *testing.T) {
	uc, _, _, _, _, armed := flatcarSetup(t)
	err := uc.ReportVerify(context.Background(), armed.ActiveSessionID, allChecks(false), ProbeResult{OK: true})
	if !errors.Is(err, ErrSessionNotVerifying) {
		t.Errorf("err = %v, want ErrSessionNotVerifying", err)
	}
}

func TestUbuntuReportStillCompletes(t *testing.T) {
	uc, machineUC, sessions, machines := newSessionUC(t)
	armed := armMachine(t, machineUC)
	_ = uc.ReportInstall(context.Background(), armed.ActiveSessionID, InstallReport{Status: "ok", LogTail: ""})
	if ss, ms, _ := states(t, sessions, machines, armed.ActiveSessionID, armed.ID); ss != SessionCompleted || ms != StateInstalled {
		t.Errorf("ubuntu: session=%s machine=%s", ss, ms)
	}
}

func TestCancelVerifyingSession(t *testing.T) {
	uc, machineUC, sessions, _, _, armed := flatcarSetup(t)
	_ = uc.ReportInstall(context.Background(), armed.ActiveSessionID, InstallReport{Status: "ok", LogTail: ""})
	if _, err := machineUC.Provision(context.Background(), armed.ID); !errors.Is(err, ErrSessionConflict) {
		t.Errorf("provision while verifying: err = %v, want conflict", err)
	}
	if _, err := machineUC.Cancel(context.Background(), armed.ID); err != nil {
		t.Fatal(err)
	}
	if s, _ := sessions.GetByID(context.Background(), armed.ActiveSessionID); s.State != SessionFailed {
		t.Errorf("session = %s, want failed", s.State)
	}
}

func sweepAt(t *testing.T, sessions *fakeSessionRepo, machines *fakeMachineRepo, mutate func(*Session)) *Session {
	t.Helper()
	ctx := context.Background()
	m, _ := machines.Create(ctx, &Machine{MAC: "52:54:00:0c:0c:0c", Name: "m", State: StateInstalling})
	sess, _ := sessions.Create(ctx, &Session{MachineID: m.ID, ProfileID: "fc"})
	mutate(sessions.byID[sess.ID])
	events := NewEventRecorder(&fakeEventRepo{}, &fakePublisher{}, testLogger())
	NewSessionSweeper(sessions, machines, events, time.Hour, testLogger()).
		WithFlatcarTimeouts(90*time.Minute, 30*time.Minute).sweep(ctx)
	got, _ := sessions.GetByID(ctx, sess.ID)
	return got
}

func TestSweeperFlatcarTimeouts(t *testing.T) {
	ago := func(d time.Duration) *time.Time { v := time.Now().Add(-d); return &v }
	cases := []struct {
		name   string
		mutate func(*Session)
		want   SessionState
		reason string
	}{
		{"install started 70m ago is not stale (F1)", func(s *Session) {
			s.StartedAt, s.InstallStartedAt = time.Now().Add(-2*time.Hour), ago(70*time.Minute)
		}, SessionActive, ""},
		{"install started 95m ago times out", func(s *Session) {
			s.StartedAt, s.InstallStartedAt = time.Now().Add(-2*time.Hour), ago(95*time.Minute)
		}, SessionFailed, "install_timeout"},
		{"never fetched past stale timeout", func(s *Session) {
			s.StartedAt = time.Now().Add(-61 * time.Minute)
		}, SessionStale, "stale timeout"},
		{"verifying past verify timeout", func(s *Session) {
			s.State, s.VerifyingSince = SessionVerifying, ago(31*time.Minute)
		}, SessionFailed, "verify_timeout"},
		{"fresh verifying left alone", func(s *Session) {
			s.State, s.VerifyingSince = SessionVerifying, ago(5*time.Minute)
		}, SessionVerifying, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sweepAt(t, newFakeSessionRepo(), newFakeMachineRepo(), tc.mutate)
			if got.State != tc.want {
				t.Fatalf("state = %s, want %s", got.State, tc.want)
			}
			if tc.reason != "" && got.Evidence["reason"] != tc.reason {
				t.Errorf("reason = %v, want %s", got.Evidence["reason"], tc.reason)
			}
		})
	}
}

func TestRequiredChecksByProfile(t *testing.T) {
	base := "ssh_listening,firewall_active,networkd_active,root_disk,hostname"
	m := &Machine{}
	prod := &Machine{InstallNetwork: InstallNetwork{Address: "10.0.0.10/24"}}
	cases := []struct {
		name string
		p    *Profile
		m    *Machine
		want string
	}{
		{"no profile", nil, m, base},
		{"ubuntu", &Profile{OSFamily: OSUbuntu}, prod, base + ",prod_address"},
		{"ubuntu_cloud", &Profile{OSFamily: OSUbuntuCloud}, m, base},
		{"ubuntu_cloud prod", &Profile{OSFamily: OSUbuntuCloud}, prod, base + ",prod_address"},
		{"flatcar", &Profile{OSFamily: OSFlatcar}, m, base + ",update_conf"},
		{"flatcar data disk", &Profile{OSFamily: OSFlatcar, DataDiskEnabled: true}, m,
			base + ",update_conf,data_disk_mounted,docker_on_data_disk"},
		{"flatcar compose", &Profile{OSFamily: OSFlatcar, ComposeVersion: "5.8.1"}, prod,
			base + ",prod_address,update_conf,compose_available"},
	}
	for _, c := range cases {
		if got := strings.Join(requiredChecks(c.p, c.m), ","); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
