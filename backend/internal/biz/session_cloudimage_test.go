package biz

import (
	"context"
	"errors"
	"testing"
)

// cloudSetup arms a machine on an Ubuntu cloud-image profile. netcfg, when not
// nil, is set as the machine's raw network_config before provisioning; the
// returned error is Provision's, so a refusal can be asserted.
func cloudSetup(t *testing.T, netcfg map[string]any) (*SessionUsecase, *fakeSessionRepo, *fakeMachineRepo, *fakeEventRepo, *Machine, error) {
	t.Helper()
	machines, sessions, profiles := newFakeMachineRepo(), newFakeSessionRepo(), newFakeProfileRepo()
	profiles.byID["ci"] = &Profile{ID: "ci", Name: "ci", Version: 1, OSFamily: OSUbuntuCloud, Release: "noble",
		InstallDisk: "/dev/sda", SSHAuthorizedKeys: []string{"ssh-ed25519 AAAA k"}}
	evRepo := &fakeEventRepo{}
	events := NewEventRecorder(evRepo, &fakePublisher{}, testLogger())
	machineUC := NewMachineUsecase(machines, sessions, profiles, &fakeGate{enabled: true}, events, testLogger())
	m, err := machineUC.Register(context.Background(), RegisterInput{MAC: "52:54:00:ce:00:01", Name: "ci1", ProfileID: "ci"})
	if err != nil {
		t.Fatal(err)
	}
	if netcfg != nil {
		machines.byID[m.ID].NetworkConfig = netcfg
	}
	sessUC := NewSessionUsecase(sessions, machines, profiles, events, testLogger())
	armed, perr := machineUC.Provision(context.Background(), m.ID)
	return sessUC, sessions, machines, evRepo, armed, perr
}

func hasFamilyEvent(ev *fakeEventRepo, fam OSFamily) bool {
	for _, e := range ev.stored {
		if e.Phase == PhaseInstallReport && e.Detail != nil &&
			e.Detail["os_family"] == string(fam) && e.Detail["next"] == string(SessionVerifying) {
			return true
		}
	}
	return false
}

// A cloud-image install that reports ok waits for verification; it never
// completes straight away (T044).
func TestCloudImageReportOKGoesVerifying(t *testing.T) {
	uc, sessions, machines, ev, armed, err := cloudSetup(t, nil)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if err := uc.ReportInstall(context.Background(), armed.ActiveSessionID, InstallReport{Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	ss, ms, sess := states(t, sessions, machines, armed.ActiveSessionID, armed.ID)
	if ss != SessionVerifying || sess.VerifyingSince == nil || ms != StateInstalling {
		t.Errorf("session=%s since=%v machine=%s; want verifying + installing", ss, sess.VerifyingSince, ms)
	}
	if ss == SessionCompleted {
		t.Error("cloud image must not complete before verification")
	}
	if !hasFamilyEvent(ev, OSUbuntuCloud) {
		t.Error("install_report event should name os_family=ubuntu_cloud and next=verifying")
	}
}

// Provisioning a cloud-image machine that still carries a raw network_config is
// refused with a field error (T044).
func TestCloudImageRefusesRawNetworkConfig(t *testing.T) {
	_, _, _, _, _, err := cloudSetup(t, map[string]any{"version": 2})
	var ve *ValidationError
	if !errors.As(err, &ve) || ve.Fields["network_config"] == "" {
		t.Fatalf("expected a network_config validation error, got %v", err)
	}
}
