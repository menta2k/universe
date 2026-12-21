package biz

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"time"
)

// Firmware is the client firmware type observed via DHCP option 93.
type Firmware string

const (
	FirmwareBIOS    Firmware = "bios"
	FirmwareUEFI    Firmware = "uefi_x64"
	FirmwareUnknown Firmware = "unknown"
)

// ProvisionState is the machine lifecycle state (see data-model.md).
type ProvisionState string

const (
	StateNew        ProvisionState = "new"
	StateReady      ProvisionState = "ready"
	StateInstalling ProvisionState = "installing"
	StateInstalled  ProvisionState = "installed"
	StateFailed     ProvisionState = "failed"
)

// ErrNoActiveSession signals a boot request for a machine that is not armed.
var ErrNoActiveSession = errors.New("machine has no active provisioning session")

var hostnameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Machine is a provisioning target identified by MAC address.
type Machine struct {
	ID            string
	MAC           string
	Name          string
	Firmware      Firmware
	ProfileID     string
	ReservationIP string
	State         ProvisionState
	Notes         string
	// NetworkConfig, when non-empty, is a per-machine netplan that overrides the
	// assigned profile's network for this machine during install (advanced).
	NetworkConfig map[string]any
	// InstallNetwork, when set (Address != ""), is the friendly "production
	// network" for the 2-NIC netboot pattern: the production NIC gets this
	// static config (the only default route) and the provisioning NIC is taken
	// down after install. Takes precedence over NetworkConfig.
	InstallNetwork InstallNetwork
	// Flatcar lifecycle (003): the data disk (by-id path), a per-machine
	// maintenance-window start, and the one-shot wipe-on-next-install flag.
	DataDisk            string
	WindowStartOverride string
	WipeDataNextInstall bool
	// SSHAuthorizedKeys are this machine's own SSH public keys, added at install
	// time to the profile's keys (see BootInfoBySession).
	SSHAuthorizedKeys []string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	ActiveSessionID   string
}

// InstallNetwork is the structured production-network override for a machine.
// It is rendered into an NFS-safe late-command rather than the autoinstall
// network section, so the installer keeps its provisioning-NIC DHCP lease.
type InstallNetwork struct {
	// Address is the production IP in CIDR form, e.g. "10.0.0.10/24". Empty
	// means "no production override".
	Address string `json:"address,omitempty"`
	// Gateway is the default route's next hop; the production NIC carries the
	// only default route after install.
	Gateway string `json:"gateway,omitempty"`
	// DNS is the nameserver list; empty falls back to the profile's DefaultDNS.
	DNS []string `json:"dns,omitempty"`
}

// IsSet reports whether a production network override is configured.
func (n InstallNetwork) IsSet() bool { return n.Address != "" }

// MachineUpdate carries optional field changes (immutability: repos return
// fresh copies; nil pointer = leave unchanged).
type MachineUpdate struct {
	Name          *string
	ProfileID     *string
	ReservationIP *string
	Notes         *string
	Firmware      *Firmware
	State         *ProvisionState
	// NetworkConfig replaces the per-machine network override when non-nil; an
	// empty map clears it (falls back to the profile's network).
	NetworkConfig *map[string]any
	// InstallNetwork replaces the production-network override when non-nil; a
	// zero value (empty Address) clears it.
	InstallNetwork *InstallNetwork
	// Flatcar lifecycle (003); nil leaves the field unchanged.
	DataDisk            *string
	WindowStartOverride *string
	WipeDataNextInstall *bool
	// SSHAuthorizedKeys replaces the machine's own SSH keys when non-nil; an
	// empty list clears them.
	SSHAuthorizedKeys *[]string
}

// MachineFilter narrows List queries.
type MachineFilter struct {
	State     ProvisionState
	ProfileID string
	Query     string
	Page      int
	PageSize  int
}

// UnknownBoot aggregates boot attempts by unregistered MACs (FR-005).
type UnknownBoot struct {
	MAC      string
	LastSeen time.Time
	Attempts int64
}

type MachineRepo interface {
	GetByID(ctx context.Context, id string) (*Machine, error)
	GetByMAC(ctx context.Context, mac string) (*Machine, error)
	List(ctx context.Context, f MachineFilter) ([]*Machine, int64, error)
	Create(ctx context.Context, m *Machine) (*Machine, error)
	Update(ctx context.Context, id string, u MachineUpdate) (*Machine, error)
	Delete(ctx context.Context, id string) error
	ListUnknownBoots(ctx context.Context, page, pageSize int) ([]*UnknownBoot, int64, error)
}

// DhcpGate reports whether the DHCP service is enabled (FR-016: provisioning
// requires the address service to be on).
type DhcpGate interface {
	Enabled(ctx context.Context) (bool, error)
}

// ProfileLookup is the read-only slice of ProfileRepo the machine usecase
// needs (accept a small interface).
type ProfileLookup interface {
	GetByID(ctx context.Context, id string) (*Profile, error)
}

// MachineUsecase implements machine registration and provisioning arming.
type MachineUsecase struct {
	machines MachineRepo
	sessions SessionRepo
	profiles ProfileLookup
	gate     DhcpGate
	events   *EventRecorder
	log      *slog.Logger
}

func NewMachineUsecase(
	machines MachineRepo, sessions SessionRepo, profiles ProfileLookup,
	gate DhcpGate, events *EventRecorder, log *slog.Logger,
) *MachineUsecase {
	return &MachineUsecase{
		machines: machines, sessions: sessions, profiles: profiles,
		gate: gate, events: events, log: log,
	}
}

// RegisterInput is the validated payload for machine creation.
type RegisterInput struct {
	MAC            string
	Name           string
	Firmware       Firmware
	ProfileID      string
	ReservationIP  string
	Notes          string
	NetworkConfig  map[string]any
	InstallNetwork InstallNetwork
	// Flatcar lifecycle (003).
	DataDisk            string
	WindowStartOverride string
	// SSHAuthorizedKeys are SSH public keys for this machine only.
	SSHAuthorizedKeys []string
}

// ValidationError carries per-field messages to the API layer.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("validation failed: %v", e.Fields)
}

// asValidation reports whether err is (or wraps) a *ValidationError.
func asValidation(err error, target **ValidationError) bool {
	return errors.As(err, target)
}

func (in *RegisterInput) validate() error {
	fields := map[string]string{}
	hw, err := net.ParseMAC(in.MAC)
	if err != nil {
		fields["mac"] = "invalid MAC address"
	} else {
		in.MAC = hw.String()
	}
	if !hostnameRe.MatchString(in.Name) {
		fields["name"] = "must be a valid hostname (lowercase, 1-63 chars)"
	}
	if in.ReservationIP != "" && net.ParseIP(in.ReservationIP) == nil {
		fields["reservation_ip"] = "invalid IP address"
	}
	switch in.Firmware {
	case "", FirmwareBIOS, FirmwareUEFI, FirmwareUnknown:
	default:
		fields["firmware"] = "must be bios, uefi_x64 or unknown"
	}
	validateMachineLifecycle(fields, &in.DataDisk, &in.WindowStartOverride)
	in.SSHAuthorizedKeys = validateMachineKeys(fields, in.SSHAuthorizedKeys)
	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

// Register creates a machine; state is ready when a profile is assigned.
func (u *MachineUsecase) Register(ctx context.Context, in RegisterInput) (*Machine, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	if in.ProfileID != "" {
		if _, err := u.profiles.GetByID(ctx, in.ProfileID); err != nil {
			return nil, fmt.Errorf("profile %s: %w", in.ProfileID, err)
		}
	}
	fw := in.Firmware
	if fw == "" {
		fw = FirmwareUnknown
	}
	state := StateNew
	if in.ProfileID != "" {
		state = StateReady
	}
	m, err := u.machines.Create(ctx, &Machine{
		MAC: in.MAC, Name: in.Name, Firmware: fw,
		ProfileID: in.ProfileID, ReservationIP: in.ReservationIP,
		State: state, Notes: in.Notes, NetworkConfig: in.NetworkConfig,
		InstallNetwork: in.InstallNetwork,
		DataDisk:       in.DataDisk, WindowStartOverride: in.WindowStartOverride,
		SSHAuthorizedKeys: in.SSHAuthorizedKeys,
	})
	if err != nil {
		return nil, fmt.Errorf("create machine: %w", err)
	}
	return m, nil
}

// Update applies changes; assigning a profile moves new -> ready.
func (u *MachineUsecase) Update(ctx context.Context, id string, up MachineUpdate) (*Machine, error) {
	current, err := u.machines.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	arming, err := checkMachineUpdate(current, &up)
	if err != nil {
		return nil, err
	}
	if up.ProfileID != nil && *up.ProfileID != "" {
		if _, err := u.profiles.GetByID(ctx, *up.ProfileID); err != nil {
			return nil, fmt.Errorf("profile %s: %w", *up.ProfileID, err)
		}
		if current.State == StateNew {
			ready := StateReady
			up.State = &ready
		}
	}
	m, err := u.machines.Update(ctx, id, up)
	if err != nil {
		return nil, fmt.Errorf("update machine: %w", err)
	}
	if arming {
		u.events.Record(ctx, Event{MachineMAC: m.MAC, Phase: PhaseDataWipeArmed, Outcome: OutcomeOK,
			Detail: map[string]any{"triggered_by": ActorFrom(ctx), "data_disk": m.DataDisk}})
	}
	return m, nil
}

// Provision arms the machine: validates preconditions and opens a session.
// openSession opens the provisioning session, which consumes an armed wipe
// flag in the same transaction (data-model.md), and records the consumption.
func (u *MachineUsecase) openSession(ctx context.Context, m *Machine, profile *Profile) (*Session, error) {
	sess, err := u.sessions.Create(ctx, &Session{
		MachineID: m.ID, ProfileID: profile.ID, ProfileVersion: profile.Version,
	})
	if err != nil {
		if errors.Is(err, ErrSessionConflict) {
			return nil, err
		}
		return nil, fmt.Errorf("open session: %w", err)
	}
	if sess.DataWipeRequested {
		u.events.Record(ctx, Event{SessionID: sess.ID, MachineMAC: m.MAC, Phase: PhaseDataWipeConsumed,
			Outcome: OutcomeOK, Detail: map[string]any{
				"triggered_by": ActorFrom(ctx), "session_id": sess.ID, "data_disk": m.DataDisk}})
	}
	return sess, nil
}

func (u *MachineUsecase) Provision(ctx context.Context, machineID string) (*Machine, error) {
	enabled, err := u.gate.Enabled(ctx)
	if err != nil {
		return nil, fmt.Errorf("check dhcp state: %w", err)
	}
	if !enabled {
		return nil, ErrDhcpDisabled
	}
	m, err := u.machines.GetByID(ctx, machineID)
	if err != nil {
		return nil, err
	}
	if m.ProfileID == "" {
		return nil, &ValidationError{Fields: map[string]string{
			"profile_id": "machine has no profile assigned"}}
	}
	profile, err := u.profiles.GetByID(ctx, m.ProfileID)
	if err != nil {
		return nil, fmt.Errorf("load profile: %w", err)
	}
	if err := checkDataDisk(profile, m); err != nil {
		return nil, err
	}
	if err := checkProvisionNetwork(profile, m); err != nil {
		return nil, err
	}
	if _, err := u.sessions.GetOpenByMachine(ctx, m.ID); err == nil {
		return nil, ErrSessionConflict
	} else if !errors.Is(err, ErrEntityNotFound) {
		return nil, fmt.Errorf("check active session: %w", err)
	}
	sess, err := u.openSession(ctx, m, profile)
	if err != nil {
		return nil, err
	}
	installing := StateInstalling
	updated, err := u.machines.Update(ctx, m.ID, MachineUpdate{State: &installing})
	if err != nil {
		return nil, fmt.Errorf("mark installing: %w", err)
	}
	updated.ActiveSessionID = sess.ID
	u.log.Info("machine armed for provisioning",
		"machine", m.Name, "mac", m.MAC, "session", sess.ID)
	return updated, nil
}

// Cancel aborts the active session, finishing it as failed while returning the
// machine itself to "ready" (see below) rather than to "failed".
func (u *MachineUsecase) Cancel(ctx context.Context, machineID string) (*Machine, error) {
	m, err := u.machines.GetByID(ctx, machineID)
	if err != nil {
		return nil, err
	}
	sess, err := u.sessions.GetOpenByMachine(ctx, m.ID)
	if err != nil {
		if errors.Is(err, ErrEntityNotFound) {
			return nil, ErrNoActiveSession
		}
		return nil, err
	}
	if err := u.sessions.Finish(ctx, sess.ID, SessionFailed, "cancelled", nil); err != nil {
		return nil, fmt.Errorf("cancel session: %w", err)
	}
	// Unarming returns the machine to a clean, editable, re-armable state rather
	// than "failed" (which is reserved for real install failures), so an
	// operator can adjust its config — e.g. the per-machine network override —
	// and provision again.
	ready := StateReady
	updated, err := u.machines.Update(ctx, m.ID, MachineUpdate{State: &ready})
	if err != nil {
		return nil, fmt.Errorf("mark ready: %w", err)
	}
	u.events.Record(ctx, Event{
		SessionID: sess.ID, MachineMAC: m.MAC,
		Phase: PhaseSessionFailed, Outcome: OutcomeOK,
		Detail: map[string]any{"reason": "cancelled by operator"},
	})
	return updated, nil
}

// Get returns a machine with its active session attached.
func (u *MachineUsecase) Get(ctx context.Context, id string) (*Machine, error) {
	m, err := u.machines.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if sess, err := u.sessions.GetOpenByMachine(ctx, m.ID); err == nil {
		m.ActiveSessionID = sess.ID
	}
	return m, nil
}

func (u *MachineUsecase) List(ctx context.Context, f MachineFilter) ([]*Machine, int64, error) {
	return u.machines.List(ctx, f)
}

// Delete removes a machine unless an install is in flight.
func (u *MachineUsecase) Delete(ctx context.Context, id string) error {
	if _, err := u.sessions.GetOpenByMachine(ctx, id); err == nil {
		return ErrSessionConflict
	} else if !errors.Is(err, ErrEntityNotFound) {
		return err
	}
	return u.machines.Delete(ctx, id)
}

func (u *MachineUsecase) ListUnknownBoots(ctx context.Context, page, pageSize int) ([]*UnknownBoot, int64, error) {
	return u.machines.ListUnknownBoots(ctx, page, pageSize)
}

// RecordUnknownBoot logs a denied boot attempt from an unregistered MAC.
func (u *MachineUsecase) RecordUnknownBoot(ctx context.Context, mac string) {
	u.events.Record(ctx, Event{
		MachineMAC: mac, Phase: PhaseUnknownMachine, Outcome: OutcomeDenied,
		Detail: map[string]any{"reason": "mac not registered"},
	})
}

// BootDecision is what the DHCP/boot services need to serve a machine.
type BootDecision struct {
	Machine *Machine
	Session *Session
	Profile *Profile
}

// BootInfo resolves a booting MAC to its armed session. Returns
// ErrEntityNotFound for unknown MACs and ErrNoActiveSession for known
// machines that are not armed (both are non-netboot answers, FR-005).
func (u *MachineUsecase) BootInfo(ctx context.Context, mac string) (*BootDecision, error) {
	m, err := u.machines.GetByMAC(ctx, mac)
	if err != nil {
		return nil, err
	}
	sess, err := u.sessions.GetActiveByMachine(ctx, m.ID)
	if err != nil {
		if errors.Is(err, ErrEntityNotFound) {
			return nil, ErrNoActiveSession
		}
		return nil, err
	}
	profile, err := u.profiles.GetByID(ctx, m.ProfileID)
	if err != nil {
		return nil, fmt.Errorf("load profile for boot: %w", err)
	}
	return &BootDecision{Machine: m, Session: sess, Profile: profile}, nil
}

// BootInfoBySession resolves a boot decision directly from a session id,
// used by the seed endpoints which hold a token bound to a session.
func (u *MachineUsecase) BootInfoBySession(ctx context.Context, sessionID string) (*BootDecision, error) {
	sess, err := u.sessions.GetByID(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	m, err := u.machines.GetByID(ctx, sess.MachineID)
	if err != nil {
		return nil, err
	}
	profile, err := u.profiles.GetByID(ctx, sess.ProfileID)
	if err != nil {
		return nil, fmt.Errorf("load profile for boot: %w", err)
	}
	return &BootDecision{Machine: m, Session: sess, Profile: withMachineKeys(profile, m)}, nil
}

// withMachineKeys returns the profile an install renders from: the machine's
// own SSH keys are added to the profile's (duplicates dropped). The stored
// profile is not changed; a copy is returned when there is anything to add.
func withMachineKeys(p *Profile, m *Machine) *Profile {
	if p == nil || m == nil || len(m.SSHAuthorizedKeys) == 0 {
		return p
	}
	out := *p
	out.SSHAuthorizedKeys = mergeKeys(p.SSHAuthorizedKeys, m.SSHAuthorizedKeys)
	return &out
}

// mergeKeys appends extra keys to base, skipping keys already present
// (compared without surrounding whitespace). It never modifies base.
func mergeKeys(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra))
	seen := make(map[string]bool, len(base)+len(extra))
	for _, k := range append(append([]string{}, base...), extra...) {
		t := strings.TrimSpace(k)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, k)
	}
	return out
}

// maxMachineKeys bounds a machine's own SSH keys.
const maxMachineKeys = 32

// validateMachineKeys checks a machine's own SSH public keys and returns them
// trimmed. Each entry is one public key ("type base64 [comment]"); a private
// key or anything spanning lines is refused.
func validateMachineKeys(fields map[string]string, keys []string) []string {
	if len(keys) > maxMachineKeys {
		fields["ssh_authorized_keys"] = fmt.Sprintf("at most %d keys", maxMachineKeys)
		return keys
	}
	out := make([]string, 0, len(keys))
	for i, k := range keys {
		k = strings.TrimSpace(k)
		f := strings.Fields(k)
		switch {
		case k == "":
			fields["ssh_authorized_keys"] = fmt.Sprintf("key %d is empty", i+1)
		case strings.ContainsFunc(k, func(r rune) bool { return r < ' ' || r == 0x7f }):
			fields["ssh_authorized_keys"] = fmt.Sprintf("key %d spans lines or has control characters: give one key per entry", i+1)
		case strings.Contains(k, "PRIVATE KEY"):
			fields["ssh_authorized_keys"] = fmt.Sprintf("key %d is a private key: give the public key (the .pub file)", i+1)
		case len(f) < 2 || !sshKeyTypeRe.MatchString(f[0]):
			fields["ssh_authorized_keys"] = fmt.Sprintf(`key %d is not an SSH public key (it should start with "ssh-ed25519", "ssh-rsa", "ecdsa-sha2-..." or "sk-...")`, i+1)
		}
		out = append(out, k)
	}
	return out
}

// sshKeyTypeRe matches an OpenSSH public key type. authorized_keys options
// (from=..., command=...) are not accepted: the key type must come first.
var sshKeyTypeRe = regexp.MustCompile(`^(ssh-(ed25519|rsa|dss)|ecdsa-sha2-nistp(256|384|521)|sk-(ssh-ed25519|ecdsa-sha2-nistp256)@openssh\.com)$`)

// ObserveFirmware persists the firmware type reported during PXE boot.
func (u *MachineUsecase) ObserveFirmware(ctx context.Context, machineID string, fw Firmware) {
	if fw == FirmwareUnknown {
		return
	}
	if _, err := u.machines.Update(ctx, machineID, MachineUpdate{Firmware: &fw}); err != nil {
		u.log.Warn("firmware observation not saved", "err", err, "machine", machineID)
	}
}

// ErrDhcpDisabled blocks provisioning while the DHCP service is off.
var ErrDhcpDisabled = errors.New("dhcp service is disabled")

// ErrSessionConflict signals an already-active provisioning session.
var ErrSessionConflict = errors.New("machine already has an active session")
