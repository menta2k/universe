package biz

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"
)

// SessionState mirrors the session_state SQL enum.
type SessionState string

const (
	SessionActive    SessionState = "active"
	SessionCompleted SessionState = "completed"
	SessionFailed    SessionState = "failed"
	SessionStale     SessionState = "stale"
	// SessionVerifying: a Flatcar install reported ok and the installed host
	// has not yet passed first-boot verification (002-flatcar R12).
	SessionVerifying SessionState = "verifying"
)

// Session is one end-to-end bootstrap attempt (correlation ID for the boot).
type Session struct {
	ID             string
	MachineID      string
	ProfileID      string
	ProfileVersion int
	State          SessionState
	StartedAt      time.Time
	EndedAt        time.Time
	FailurePhase   string
	Evidence       map[string]any
	// InstallStartedAt is set at the first Flatcar Ignition fetch; from then
	// the session is timed by the Flatcar install timeout (R14).
	InstallStartedAt *time.Time
	// VerifyingSince is set when a Flatcar install report is ok (R12).
	VerifyingSince *time.Time
	// DataWipeRequested is the machine's wipe flag, consumed when this
	// session opened (003): only this session may wipe the data disk.
	DataWipeRequested bool
	// Ubuntu cloud image (004): the versions pinned when the boot script was
	// served, so the files stay fixed for the whole install.
	ImageVersion string
	SupportID    string
	LiveVersion  string
}

type SessionRepo interface {
	Create(ctx context.Context, s *Session) (*Session, error)
	GetByID(ctx context.Context, id string) (*Session, error)
	GetActiveByMachine(ctx context.Context, machineID string) (*Session, error)
	// GetOpenByMachine returns the machine's active or verifying session: the
	// one that blocks a new session, and the one cancel acts on.
	GetOpenByMachine(ctx context.Context, machineID string) (*Session, error)
	// Finish transitions active -> terminal state, recording the failure
	// phase and merging evidence. Finishing a non-active session is a no-op
	// (idempotent report callbacks).
	Finish(ctx context.Context, id string, state SessionState, failurePhase string, evidence map[string]any) error
	// ListActiveOlderThan returns active sessions started before the cutoff
	// whose install has not started (install_started_at IS NULL).
	ListActiveOlderThan(ctx context.Context, cutoff time.Time) ([]*Session, error)
	// MarkInstallStarted sets install_started_at once (only when unset) and
	// reports whether it was set by this call.
	MarkInstallStarted(ctx context.Context, id string, at time.Time) (bool, error)
	// ListInstallingOlderThan returns active sessions whose install started
	// before the cutoff.
	ListInstallingOlderThan(ctx context.Context, cutoff time.Time) ([]*Session, error)
	// SetVerifying moves an active session to verifying.
	SetVerifying(ctx context.Context, id string, at time.Time) error
	// SetCloudBootFiles pins the Ubuntu cloud-image versions a session booted
	// with (004); set once when the boot script is served.
	SetCloudBootFiles(ctx context.Context, id, imageVersion, supportID, liveVersion string) error
	// ListVerifyingOlderThan returns verifying sessions that entered that
	// state before the cutoff.
	ListVerifyingOlderThan(ctx context.Context, cutoff time.Time) ([]*Session, error)
}

// SessionUsecase finalizes sessions from install reports (boot path).
type SessionUsecase struct {
	sessions SessionRepo
	machines MachineRepo
	profiles ProfileRepo
	events   *EventRecorder
	log      *slog.Logger
}

func NewSessionUsecase(sessions SessionRepo, machines MachineRepo, profiles ProfileRepo, events *EventRecorder, log *slog.Logger) *SessionUsecase {
	return &SessionUsecase{sessions: sessions, machines: machines, profiles: profiles, events: events, log: log}
}

// ReportInstall handles the installer callback (contracts §3.5): status "ok"
// completes an Ubuntu session, or moves a Flatcar session to verifying (it
// completes only after first-boot verification, R12); anything else fails
// it. Idempotent.
// needsVerify reports whether a successful install moves to verifying
// (Flatcar, Ubuntu cloud image) rather than straight to completed, and the
// family, so the event can name it.
func (u *SessionUsecase) needsVerify(ctx context.Context, sess *Session, ok bool) (bool, OSFamily, error) {
	if !ok || sess.State != SessionActive {
		return false, "", nil
	}
	p, err := u.profiles.GetByID(ctx, sess.ProfileID)
	if err != nil {
		return false, "", fmt.Errorf("load profile: %w", err)
	}
	return p.OSFamily.VerifiesFirstBoot(), p.OSFamily, nil
}

// InstallReport is the installer callback form. Reason and Found are set by
// the Flatcar data-disk preflight (003) and stored sanitised.
type InstallReport struct {
	Status  string
	LogTail string
	Reason  string
	Found   string
}

var (
	reportReasonRe  = regexp.MustCompile(`^[a-z_]{1,64}$`)
	reportFoundDrop = regexp.MustCompile(`[^A-Za-z0-9 ._:=/-]`)
)

// maxReportFound caps the preflight's description of a foreign disk.
const maxReportFound = 200

// sanitized returns the report with Reason dropped unless it is a plain
// token, and Found reduced to safe characters and capped (contracts §2).
func (r InstallReport) sanitized() InstallReport {
	if !reportReasonRe.MatchString(r.Reason) {
		r.Reason = ""
	}
	r.Found = reportFoundDrop.ReplaceAllString(r.Found, "_")
	if len(r.Found) > maxReportFound {
		r.Found = r.Found[:maxReportFound]
	}
	return r
}

// evidence returns the session evidence and the install_report event
// detail of a (sanitised) report.
func (r InstallReport) evidence() (evidence, detail map[string]any) {
	evidence = map[string]any{"report_status": r.Status}
	if r.LogTail != "" {
		evidence["log_tail"] = r.LogTail
	}
	detail = map[string]any{"status": r.Status}
	if r.Reason != "" {
		evidence["reason"], detail["reason"] = r.Reason, r.Reason
		evidence["found"], detail["found"] = r.Found, r.Found
	}
	return evidence, detail
}

// checkProvisionNetwork refuses provisioning a cloud-image machine that still
// carries a raw network_config: the family configures the network through its
// production fields, never a raw netplan (T044, contracts §5).
func checkProvisionNetwork(p *Profile, m *Machine) error {
	if p.OSFamily == OSUbuntuCloud && len(m.NetworkConfig) > 0 {
		return &ValidationError{Fields: map[string]string{
			"network_config": "not supported for ubuntu_cloud; set the machine's production network fields instead"}}
	}
	return nil
}

func (u *SessionUsecase) ReportInstall(ctx context.Context, sessionID string, rep InstallReport) error {
	rep = rep.sanitized()
	status := rep.Status
	sess, err := u.sessions.GetByID(ctx, sessionID)
	if err != nil {
		return err
	}
	m, err := u.machines.GetByID(ctx, sess.MachineID)
	if err != nil {
		return fmt.Errorf("load machine: %w", err)
	}

	ok := status == "ok"
	if verify, fam, err := u.needsVerify(ctx, sess, ok); err != nil {
		return err
	} else if verify {
		return u.startVerifying(ctx, sess, m, fam)
	}
	target, machineState, phase := SessionCompleted, StateInstalled, PhaseSessionCompleted
	if !ok {
		target, machineState, phase = SessionFailed, StateFailed, PhaseSessionFailed
	}
	evidence, detail := rep.evidence()
	failurePhase := ""
	if !ok {
		failurePhase = string(PhaseInstallReport)
	}
	if err := u.sessions.Finish(ctx, sess.ID, target, failurePhase, evidence); err != nil {
		return fmt.Errorf("finish session: %w", err)
	}
	if _, err := u.machines.Update(ctx, m.ID, MachineUpdate{State: &machineState}); err != nil {
		return fmt.Errorf("update machine state: %w", err)
	}
	outcome := OutcomeOK
	if !ok {
		outcome = OutcomeError
	}
	u.events.Record(ctx, Event{
		SessionID: sess.ID, MachineMAC: m.MAC, Phase: PhaseInstallReport, Outcome: outcome,
		Detail: detail,
	})
	u.events.Record(ctx, Event{
		SessionID: sess.ID, MachineMAC: m.MAC, Phase: phase, Outcome: OutcomeOK,
	})
	u.log.Info("install reported", "machine", m.Name, "session", sess.ID, "status", status)
	return nil
}

// startVerifying records the ok install report of a family that verifies
// first boot (Flatcar, Ubuntu cloud image) and waits for its first-boot
// verification (R12). The machine stays installing.
func (u *SessionUsecase) startVerifying(ctx context.Context, sess *Session, m *Machine, fam OSFamily) error {
	if err := u.sessions.SetVerifying(ctx, sess.ID, time.Now()); err != nil {
		return fmt.Errorf("set verifying: %w", err)
	}
	u.events.Record(ctx, Event{
		SessionID: sess.ID, MachineMAC: m.MAC, Phase: PhaseInstallReport, Outcome: OutcomeOK,
		Detail: map[string]any{"status": "ok", "os_family": string(fam), "next": string(SessionVerifying)},
	})
	u.log.Info("install reported, awaiting first-boot verification", "machine", m.Name, "session", sess.ID)
	return nil
}

// VerifyCheck is one first-boot check reported by the installed host.
type VerifyCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// ProbeResult is the server-side TCP probe of the host's SSH port.
type ProbeResult struct {
	Target string `json:"target"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
}

// ErrSessionNotVerifying rejects a verify report for a session that is not
// awaiting one (409).
var ErrSessionNotVerifying = errors.New("session is not awaiting verification")

// ErrVerifyMalformed is a verify report missing a required check (400); the
// session is failed with reason verify_malformed.
var ErrVerifyMalformed = errors.New("verify report is missing required checks")

// maxVerifyChecks bounds the checks accepted in one report.
const maxVerifyChecks = 32

// requiredChecks lists the checks a host must report (contracts §3.6, and
// 003 data-model "Required verify checks"). It is the common base plus the
// additions a family and its options need. p may be nil (profile deleted).
func requiredChecks(p *Profile, m *Machine) []string {
	req := []string{"ssh_listening", "firewall_active", "networkd_active", "root_disk", "hostname"}
	if m.InstallNetwork.Address != "" {
		req = append(req, "prod_address")
	}
	if p == nil {
		return req
	}
	return append(req, familyChecks(p)...)
}

// familyChecks returns the per-family extra checks on top of the base list.
func familyChecks(p *Profile) []string {
	switch p.OSFamily {
	case OSUbuntu, "":
		return nil
	case OSUbuntuCloud:
		var extra []string
		if p.DataDiskEnabled {
			extra = append(extra, "data_disk_mounted")
		}
		if len(p.Packages) > 0 {
			extra = append(extra, "packages")
		}
		if len(p.LateCommands) > 0 {
			extra = append(extra, "commands")
		}
		return extra
	case OSFlatcar:
		extra := []string{"update_conf"}
		if p.DataDiskEnabled {
			extra = append(extra, "data_disk_mounted", "docker_on_data_disk")
		}
		if p.ComposeVersion != "" {
			extra = append(extra, "compose_available")
		}
		return extra
	default:
		// Never reported by any host: a family without its own list cannot pass.
		return []string{"unsupported_os_family"}
	}
}

// ReportVerify finishes a verifying Flatcar session from its first-boot
// report and the server's SSH probe: completed/installed only when every
// check and the probe pass, otherwise failed with evidence (R12).
func (u *SessionUsecase) ReportVerify(ctx context.Context, sessionID string, checks []VerifyCheck, probe ProbeResult) error {
	sess, err := u.sessions.GetByID(ctx, sessionID)
	if err != nil {
		return err
	}
	if sess.State != SessionVerifying {
		return ErrSessionNotVerifying
	}
	m, err := u.machines.GetByID(ctx, sess.MachineID)
	if err != nil {
		return fmt.Errorf("load machine: %w", err)
	}
	profile, err := u.profiles.GetByID(ctx, sess.ProfileID)
	if err != nil && !errors.Is(err, ErrEntityNotFound) {
		return fmt.Errorf("load profile: %w", err)
	}
	evidence := map[string]any{"verify_checks": checks, "ssh_probe": probe}
	failed, missing := evaluateChecks(profile, m, checks)
	outcome := OutcomeOK
	switch {
	case len(missing) > 0 || len(checks) > maxVerifyChecks:
		evidence["reason"], evidence["missing_checks"] = "verify_malformed", missing
	case len(failed) > 0 || !probe.OK:
		evidence["reason"], evidence["failed_checks"] = "verify_failed", failed
	}
	if evidence["reason"] != nil {
		outcome = OutcomeError
	}
	u.events.Record(ctx, Event{
		SessionID: sess.ID, MachineMAC: m.MAC, Phase: PhaseVerifyReport, Outcome: outcome,
		Detail: map[string]any{"checks": checks, "ssh_probe": probe},
	})
	if err := u.finishVerify(ctx, sess, m, outcome == OutcomeOK, evidence); err != nil {
		return err
	}
	if evidence["reason"] == "verify_malformed" {
		return ErrVerifyMalformed
	}
	return nil
}

// evaluateChecks returns the failed and the missing required check names.
func evaluateChecks(p *Profile, m *Machine, checks []VerifyCheck) (failed, missing []string) {
	seen := map[string]bool{}
	for _, c := range checks {
		seen[c.Name] = true
		if !c.OK {
			failed = append(failed, c.Name)
		}
	}
	for _, name := range requiredChecks(p, m) {
		if !seen[name] {
			missing = append(missing, name)
		}
	}
	return failed, missing
}

func (u *SessionUsecase) finishVerify(ctx context.Context, sess *Session, m *Machine, ok bool, evidence map[string]any) error {
	state, machineState, phase, failurePhase := SessionCompleted, StateInstalled, PhaseSessionCompleted, ""
	if !ok {
		state, machineState, phase, failurePhase = SessionFailed, StateFailed, PhaseSessionFailed, string(PhaseVerifyReport)
	}
	if err := u.sessions.Finish(ctx, sess.ID, state, failurePhase, evidence); err != nil {
		return fmt.Errorf("finish session: %w", err)
	}
	if _, err := u.machines.Update(ctx, m.ID, MachineUpdate{State: &machineState}); err != nil {
		return fmt.Errorf("update machine state: %w", err)
	}
	u.events.Record(ctx, Event{SessionID: sess.ID, MachineMAC: m.MAC, Phase: phase, Outcome: OutcomeOK,
		Detail: map[string]any{"reason": evidence["reason"]}})
	u.log.Info("first-boot verification reported", "machine", m.Name, "session", sess.ID, "ok", ok)
	return nil
}

// MarkInstallStarted starts a Flatcar session's install clock (research R14).
// Only the first call has an effect.
func (u *SessionUsecase) MarkInstallStarted(ctx context.Context, sessionID string) error {
	if _, err := u.sessions.MarkInstallStarted(ctx, sessionID, time.Now()); err != nil {
		return fmt.Errorf("mark install started: %w", err)
	}
	return nil
}

// RecordCloudBootFiles pins the Ubuntu cloud-image versions a session booted
// with (004), when its boot script is served.
func (u *SessionUsecase) RecordCloudBootFiles(ctx context.Context, sessionID, imageVersion, supportID, liveVersion string) error {
	if err := u.sessions.SetCloudBootFiles(ctx, sessionID, imageVersion, supportID, liveVersion); err != nil {
		return fmt.Errorf("record cloud boot files: %w", err)
	}
	return nil
}
