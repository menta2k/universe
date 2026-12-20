package biz

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"time"
)

// UbuntuRelease values match the ubuntu_release SQL enum.
type UbuntuRelease string

const (
	ReleaseJammy UbuntuRelease = "jammy"
	ReleaseNoble UbuntuRelease = "noble"
)

// StorageLayout selects the autoinstall storage strategy.
type StorageLayout struct {
	Mode   string `json:"mode"` // lvm | direct | custom
	Custom any    `json:"custom,omitempty"`
}

// Profile is a versioned, declarative definition of an unattended install.
type Profile struct {
	ID      string
	Name    string
	Version int
	// OSFamily selects the installer pipeline (002-flatcar); Release is the
	// family's release: an Ubuntu codename or a Flatcar channel.
	OSFamily OSFamily
	Release  string
	// UbuntuRelease mirrors Release for Ubuntu profiles (empty for Flatcar) so
	// Ubuntu-only code keeps working unchanged.
	UbuntuRelease UbuntuRelease
	// Flatcar-only fields (empty for Ubuntu).
	FlatcarVersion string   // pinned version, empty = newest stored in channel
	InstallDisk    string   // target disk, default /dev/sda
	FirewallAllow  []string // extra inbound ports, e.g. tcp/6443
	ButaneExtra    string   // optional operator Butane merged into the target config
	// Flatcar lifecycle fields (003-flatcar-lifecycle; zero for Ubuntu).
	UpdateSource    UpdateSource   // "" = default (ResolveUpdateSource)
	UpdateGroup     string         // "" = the profile's channel
	RebootStrategy  RebootStrategy // reboot | off
	WindowStart     string         // locksmith window start, "" = no window
	WindowLength    string         // Go duration, set iff WindowStart is
	DataDiskEnabled bool
	DataFS          DataFS   // ext4 | xfs
	ComposeVersion  string   // "" = no Compose
	ComposeStacks   []string // stacks started at boot from /var/lib/apps/<name>
	// Ubuntu cloud image fields (004; zero for other families).
	CloudImageVersion  string // pinned image, "" = newest ready
	DataMount          string // folder of the data disk, "" = /data
	GuestAgent         bool   // install Proxmox's guest agent
	KeyboardLayout     string // e.g. "us", "gb", "de"
	KeyboardVariant    string // optional, e.g. "dvorak"
	Locale             string // e.g. "en_US.UTF-8"
	Timezone           string // optional IANA tz, e.g. "Europe/Sofia"
	StorageLayout      StorageLayout
	NetworkConfig      map[string]any
	DefaultDNS         []string
	Packages           []string
	SSHAuthorizedKeys  []string
	UserDataTemplate   string
	LateCommands       []string
	KernelCmdlineExtra string
	// InstallUsername is the login account created on the installed OS; empty
	// means the default ("ubuntu").
	InstallUsername string
	// InstallPasswordHash is a sha512-crypt ($6$) hash for that account, or empty
	// for key-only access (the installer then gets a discarded one-time hash).
	InstallPasswordHash string
	CreatedAt           time.Time
	UpdatedAt           time.Time
	AssignedMachines    int64
}

// ProfileRepo persists profiles and their revisions.
type ProfileRepo interface {
	GetByID(ctx context.Context, id string) (*Profile, error)
	List(ctx context.Context, page, pageSize int) ([]*Profile, int64, error)
	Create(ctx context.Context, p *Profile) (*Profile, error)
	// Update writes a new version and appends the prior state to revisions.
	Update(ctx context.Context, p *Profile) (*Profile, error)
	// Delete removes a profile; repos enforce the assigned-machine guard via
	// the FK RESTRICT and surface it as ErrProfileInUse.
	Delete(ctx context.Context, id string) error
}

// ErrProfileInUse blocks deletion while machines reference the profile (FR-009).
var ErrProfileInUse = fmt.Errorf("profile is assigned to one or more machines")

// AutoinstallValidator renders a profile against a fixture machine and returns
// an error if the produced document is invalid (FR-008). Implemented by the
// autoinstall package adapter to avoid a biz -> netboot import cycle.
type AutoinstallValidator interface {
	Validate(p *Profile) error
}

// ButaneValidator checks a Flatcar profile's extra Butane snippet: it must
// translate cleanly and not conflict with what netbootd manages (research
// R10). Implemented by the ignition package to avoid an import cycle.
type ButaneValidator interface {
	ValidateExtra(src, installUser string) error
}

// PasswordHasher turns a plaintext install-user password into a crypt hash the
// installer and installed OS accept (sha512-crypt). Implemented in the data
// layer to keep the crypto dependency out of biz.
type PasswordHasher interface {
	Hash(plaintext string) (string, error)
}

// ProfileUsecase implements the full profile lifecycle with save-time
// validation, versioning, and delete guards.
type ProfileUsecase struct {
	repo      ProfileRepo
	validator AutoinstallValidator
	hasher    PasswordHasher
	butane    ButaneValidator
	log       *slog.Logger
	// internalUpdates reports a configured internal update server (003).
	internalUpdates bool
	// compose lists the mirrored, pinned Compose versions (003).
	compose ComposeCatalog
	// cloudImages lists the Ubuntu cloud images ready to install (004).
	cloudImages CloudImageCatalog
}

func NewProfileUsecase(repo ProfileRepo, validator AutoinstallValidator, hasher PasswordHasher, log *slog.Logger) *ProfileUsecase {
	return &ProfileUsecase{repo: repo, validator: validator, hasher: hasher, log: log}
}

// WithButaneValidator enables checking Flatcar profiles' butane_extra.
func (u *ProfileUsecase) WithButaneValidator(v ButaneValidator) *ProfileUsecase {
	u.butane = v
	return u
}

// checkRender validates what the profile renders to: the autoinstall document
// for Ubuntu, the extra Butane snippet for Flatcar.
func (u *ProfileUsecase) checkRender(p *Profile) error {
	switch p.OSFamily {
	case OSUbuntu, "":
		if err := u.validator.Validate(p); err != nil {
			return renderValidationError(err)
		}
		return nil
	case OSUbuntuCloud:
		return nil // every field is checked on its own; nothing is merged in
	case OSFlatcar:
	default:
		return &ValidationError{Fields: map[string]string{"os_family": "is not supported"}}
	}
	if p.ButaneExtra == "" || u.butane == nil {
		return nil
	}
	user := p.InstallUsername
	if user == "" {
		user = "core"
	}
	if err := u.butane.ValidateExtra(p.ButaneExtra, user); err != nil {
		return &ValidationError{Fields: map[string]string{"butane_extra": err.Error()}}
	}
	return nil
}

// ProfileInput is the validated payload for create/update.
type ProfileInput struct {
	Name string
	// OSFamily defaults to Ubuntu when empty; Release falls back to
	// UbuntuRelease for back-compat clients.
	OSFamily       OSFamily
	Release        string
	UbuntuRelease  UbuntuRelease
	FlatcarVersion string
	InstallDisk    string
	FirewallAllow  []string
	ButaneExtra    string
	// Flatcar lifecycle fields (003-flatcar-lifecycle; zero for Ubuntu).
	UpdateSource    UpdateSource   // "" = default (ResolveUpdateSource)
	UpdateGroup     string         // "" = the profile's channel
	RebootStrategy  RebootStrategy // reboot | off
	WindowStart     string         // locksmith window start, "" = no window
	WindowLength    string         // Go duration, set iff WindowStart is
	DataDiskEnabled bool
	DataFS          DataFS   // ext4 | xfs
	ComposeVersion  string   // "" = no Compose
	ComposeStacks   []string // stacks started at boot from /var/lib/apps/<name>
	// Ubuntu cloud image fields (004; zero for other families).
	CloudImageVersion  string // "" = newest ready image
	DataMount          string // "" = /data
	GuestAgent         *bool  // nil = on
	KeyboardLayout     string
	KeyboardVariant    string
	Locale             string
	Timezone           string
	StorageLayout      StorageLayout
	NetworkConfig      map[string]any
	DefaultDNS         []string
	Packages           []string
	SSHAuthorizedKeys  []string
	UserDataTemplate   string
	LateCommands       []string
	KernelCmdlineExtra string
	// InstallUsername overrides the default install account ("ubuntu"); empty
	// keeps the default.
	InstallUsername string
	// Password is the plaintext login password for the install account. It is
	// hashed (sha512-crypt) before storage and never persisted in the clear.
	// Empty on create means no password; empty on update preserves the existing
	// one (send ClearPassword to remove it).
	Password string
	// ClearPassword removes any stored password on update (ignored on create).
	ClearPassword bool
	// hasKeptPassword is set by Update when the target profile already has a
	// password that this input keeps (empty Password, no ClearPassword), so
	// validate() knows access is satisfied even without SSH keys.
	hasKeptPassword bool
}

var (
	keyboardLayoutRe  = regexp.MustCompile(`^[a-z]{2,}$`)
	installUsernameRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
)

// Default values the UI sends for Ubuntu-only settings; on a Flatcar profile
// they count as "not set" (data-model.md).
const (
	defaultKeyboardLayout = "us"
	defaultLocale         = "en_US.UTF-8"
	defaultInstallDisk    = "/dev/sda"
)

// applyDefaults fills in the system settings that have safe defaults so the
// UI (and API clients) can omit them.
func (in *ProfileInput) applyDefaults() {
	if in.OSFamily == "" {
		in.OSFamily = OSUbuntu
	}
	if in.Release == "" {
		in.Release = string(in.UbuntuRelease)
	}
	if in.OSFamily != OSUbuntu {
		in.UbuntuRelease = ""
		if in.InstallDisk == "" {
			in.InstallDisk = defaultInstallDisk
		}
		return
	}
	in.UbuntuRelease = UbuntuRelease(in.Release)
	if in.KeyboardLayout == "" {
		in.KeyboardLayout = defaultKeyboardLayout
	}
	if in.Locale == "" {
		in.Locale = defaultLocale
	}
}

// validate checks the input for its OS family (FR-002–FR-005).
func (in *ProfileInput) validate() error {
	in.applyDefaults()
	fields := map[string]string{}
	in.validateCommon(fields)
	switch in.OSFamily {
	case OSUbuntu:
		in.validateUbuntu(fields)
	case OSFlatcar:
		in.validateFlatcar(fields)
	case OSUbuntuCloud:
		in.validateCloud(fields)
	default:
		fields["os_family"] = "must be ubuntu, flatcar or ubuntu_cloud"
	}
	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

// validateCommon checks the fields shared by every family.
func (in *ProfileInput) validateCommon(fields map[string]string) {
	if in.Name == "" {
		fields["name"] = "name is required"
	}
	for _, k := range in.SSHAuthorizedKeys {
		if k == "" {
			fields["ssh_authorized_keys"] = "SSH keys must not be empty"
		}
	}
	if in.InstallUsername != "" && !installUsernameRe.MatchString(in.InstallUsername) {
		fields["install_username"] = "must start with a letter or underscore and use only a-z, 0-9, - or _"
	}
	if containsNewline(in.KernelCmdlineExtra) {
		fields["kernel_cmdline_extra"] = "must not contain newlines"
	}
}

// validateUbuntu keeps the 001 rules and rejects Flatcar-only fields.
func (in *ProfileInput) validateUbuntu(fields map[string]string) {
	const notUbuntu = "not supported for ubuntu"
	switch in.UbuntuRelease {
	case ReleaseJammy, ReleaseNoble:
	default:
		fields["ubuntu_release"] = "must be jammy or noble"
	}
	if !keyboardLayoutRe.MatchString(in.KeyboardLayout) {
		fields["keyboard_layout"] = "must be a keyboard layout code such as us, gb or de"
	}
	switch in.StorageLayout.Mode {
	case "lvm", "direct", "custom":
	default:
		fields["storage_layout"] = "mode must be lvm, direct or custom"
	}
	if in.StorageLayout.Mode == "custom" && in.StorageLayout.Custom == nil {
		fields["storage_layout"] = "custom layout requires a config body"
	}
	// Access requires SSH keys or a password (a stored password kept on update
	// counts): a machine with neither is unreachable.
	if len(in.SSHAuthorizedKeys) == 0 && in.Password == "" && !in.hasKeptPassword {
		fields["ssh_authorized_keys"] = "provide at least one SSH key or a login password"
	}
	setIf(fields, in.InstallDisk != "", "install_disk", notUbuntu)
	setIf(fields, in.ButaneExtra != "", "butane_extra", notUbuntu)
	setIf(fields, in.FlatcarVersion != "", "flatcar_version", notUbuntu)
	setIf(fields, len(in.FirewallAllow) > 0, "firewall_allow", notUbuntu)
	in.rejectLifecycle(fields)
	in.rejectCloudFields(fields, notUbuntu)
}

// validateFlatcar rejects Ubuntu-only fields and checks the Flatcar ones.
func (in *ProfileInput) validateFlatcar(fields map[string]string) {
	const notFlatcar = "not supported for flatcar"
	if !ValidFlatcarChannel(in.Release) {
		fields["release"] = "must be stable, beta or alpha"
	}
	if in.FlatcarVersion != "" && !ValidFlatcarVersion(in.FlatcarVersion) {
		fields["flatcar_version"] = "must look like 4459.2.4"
	}
	if !ValidInstallDisk(in.InstallDisk) {
		fields["install_disk"] = "must be an absolute /dev path, e.g. /dev/sda or /dev/disk/by-id/..."
	}
	// FR-005/FR-022: SSH is key-only, so a password never grants access.
	if len(in.SSHAuthorizedKeys) == 0 {
		fields["ssh_authorized_keys"] = "flatcar profiles need at least one SSH key"
	}
	in.validateFirewall(fields)
	setIf(fields, in.StorageLayout.Mode != "" || in.StorageLayout.Custom != nil, "storage_layout", notFlatcar)
	setIf(fields, len(in.NetworkConfig) > 0, "network_config", notFlatcar)
	setIf(fields, len(in.Packages) > 0, "packages", notFlatcar)
	setIf(fields, len(in.LateCommands) > 0, "late_commands", notFlatcar)
	setIf(fields, in.UserDataTemplate != "", "user_data_template", notFlatcar)
	setIf(fields, in.KeyboardLayout != "" && in.KeyboardLayout != defaultKeyboardLayout, "keyboard_layout", notFlatcar)
	setIf(fields, in.KeyboardVariant != "", "keyboard_variant", notFlatcar)
	setIf(fields, in.Locale != "" && in.Locale != defaultLocale, "locale", notFlatcar)
	setIf(fields, in.Timezone != "", "timezone", notFlatcar)
	in.validateLifecycle(fields)
	in.rejectCloudFields(fields, notFlatcar)
	// The accepted UI defaults are not stored on a Flatcar profile.
	in.KeyboardLayout, in.Locale = "", ""
}

// validateFirewall checks the extra inbound ports, one error per entry.
func (in *ProfileInput) validateFirewall(fields map[string]string) {
	if len(in.FirewallAllow) > MaxFirewallAllow {
		fields["firewall_allow"] = fmt.Sprintf("at most %d entries", MaxFirewallAllow)
	}
	for i, e := range in.FirewallAllow {
		if msg := checkFirewallEntry(e); msg != "" {
			fields[fmt.Sprintf("firewall_allow[%d]", i)] = msg
		}
	}
}

func setIf(fields map[string]string, cond bool, field, msg string) {
	if cond {
		fields[field] = msg
	}
}

func (in *ProfileInput) toProfile() *Profile {
	return &Profile{
		Name: in.Name, UbuntuRelease: in.UbuntuRelease,
		OSFamily: in.OSFamily, Release: in.Release,
		FlatcarVersion: in.FlatcarVersion, InstallDisk: in.InstallDisk,
		FirewallAllow: in.FirewallAllow, ButaneExtra: in.ButaneExtra,
		KeyboardLayout: in.KeyboardLayout, KeyboardVariant: in.KeyboardVariant,
		Locale: in.Locale, Timezone: in.Timezone,
		StorageLayout: in.StorageLayout,
		NetworkConfig: in.NetworkConfig, DefaultDNS: in.DefaultDNS, Packages: in.Packages,
		SSHAuthorizedKeys: in.SSHAuthorizedKeys, UserDataTemplate: in.UserDataTemplate,
		LateCommands: in.LateCommands, KernelCmdlineExtra: in.KernelCmdlineExtra,
		InstallUsername: in.InstallUsername,
		UpdateSource:    in.UpdateSource, UpdateGroup: in.UpdateGroup,
		RebootStrategy: in.RebootStrategy, WindowStart: in.WindowStart, WindowLength: in.WindowLength,
		DataDiskEnabled: in.DataDiskEnabled, DataFS: in.DataFS,
		ComposeVersion: in.ComposeVersion, ComposeStacks: in.ComposeStacks,
		CloudImageVersion: in.CloudImageVersion, DataMount: in.DataMount,
		GuestAgent: in.GuestAgent != nil && *in.GuestAgent,
	}
}

// hashPassword returns the sha512-crypt hash for a non-empty plaintext.
func (u *ProfileUsecase) hashPassword(plaintext string) (string, error) {
	hash, err := u.hasher.Hash(plaintext)
	if err != nil {
		return "", fmt.Errorf("hash install password: %w", err)
	}
	return hash, nil
}

// Create validates and persists a new profile.
func (u *ProfileUsecase) Create(ctx context.Context, in ProfileInput) (*Profile, error) {
	if err := u.checkLifecycle(ctx, &in, in.validate()); err != nil {
		return nil, err
	}
	p := in.toProfile()
	if in.Password != "" {
		hash, err := u.hashPassword(in.Password)
		if err != nil {
			return nil, err
		}
		p.InstallPasswordHash = hash
	}
	if err := u.checkRender(p); err != nil {
		return nil, err
	}
	created, err := u.repo.Create(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("create profile: %w", err)
	}
	return created, nil
}

// Update validates, bumps the version, and archives the prior revision.
func (u *ProfileUsecase) Update(ctx context.Context, id string, in ProfileInput) (*Profile, error) {
	current, err := u.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	// The OS family is fixed at creation; omitting it keeps the stored one.
	currentFamily := current.OSFamily
	if currentFamily == "" {
		currentFamily = OSUbuntu
	}
	if in.OSFamily == "" {
		in.OSFamily = currentFamily
	} else if in.OSFamily != currentFamily {
		return nil, &ValidationError{Fields: map[string]string{
			"os_family": "cannot be changed; clone the profile with a new os_family instead"}}
	}
	// Decide the effective password before validation: a new one is hashed, an
	// empty input keeps the current hash unless ClearPassword was set.
	passwordHash := current.InstallPasswordHash
	switch {
	case in.ClearPassword:
		passwordHash = ""
	case in.Password != "":
		if passwordHash, err = u.hashPassword(in.Password); err != nil {
			return nil, err
		}
	}
	in.hasKeptPassword = passwordHash != ""
	if err := u.checkLifecycle(ctx, &in, in.validate()); err != nil {
		return nil, err
	}
	p := in.toProfile()
	p.ID = current.ID
	p.Version = current.Version + 1
	p.InstallPasswordHash = passwordHash
	if err := u.checkRender(p); err != nil {
		return nil, err
	}
	updated, err := u.repo.Update(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("update profile: %w", err)
	}
	return updated, nil
}

// Clone copies an existing profile under a new name. A non-empty family that
// differs from the source switches the copy to it: settings that do not apply
// to the new family are reset to its defaults (T055).
func (u *ProfileUsecase) Clone(ctx context.Context, id, newName string, family OSFamily) (*Profile, error) {
	src, err := u.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if newName == "" {
		newName = src.Name + "-copy"
	}
	clone := *src
	clone.ID = ""
	clone.Name = newName
	clone.Version = 1
	if clone.OSFamily == "" {
		clone.OSFamily = OSUbuntu
	}
	if family != "" && family != clone.OSFamily {
		if err := switchFamily(&clone, family); err != nil {
			return nil, err
		}
	}
	created, err := u.repo.Create(ctx, &clone)
	if err != nil {
		return nil, fmt.Errorf("clone profile: %w", err)
	}
	return created, nil
}

// switchFamily resets p's family-specific settings for family.
func switchFamily(p *Profile, family OSFamily) error {
	leaveCloud(p)
	switch family {
	case OSUbuntuCloud:
		if err := switchToCloud(p); err != nil {
			return err
		}
	case OSFlatcar:
		if len(p.SSHAuthorizedKeys) == 0 {
			return &ValidationError{Fields: map[string]string{
				"ssh_authorized_keys": "flatcar profiles need at least one SSH key"}}
		}
		p.Release, p.UbuntuRelease, p.InstallDisk = "stable", "", defaultInstallDisk
		p.StorageLayout, p.NetworkConfig, p.Packages, p.LateCommands = StorageLayout{}, nil, nil, nil
		p.UserDataTemplate, p.KeyboardLayout, p.KeyboardVariant, p.Locale, p.Timezone = "", "", "", "", ""
	case OSUbuntu:
		p.Release, p.UbuntuRelease = string(ReleaseNoble), ReleaseNoble
		p.FlatcarVersion, p.InstallDisk, p.FirewallAllow, p.ButaneExtra = "", "", nil, ""
		p.StorageLayout = StorageLayout{Mode: "lvm"}
		p.KeyboardLayout, p.Locale = defaultKeyboardLayout, defaultLocale
		resetLifecycle(p)
	default:
		return &ValidationError{Fields: map[string]string{"os_family": "must be ubuntu, flatcar or ubuntu_cloud"}}
	}
	p.OSFamily = family
	return nil
}

// Delete removes a profile unless machines are assigned (FR-009).
func (u *ProfileUsecase) Delete(ctx context.Context, id string) error {
	if err := u.repo.Delete(ctx, id); err != nil {
		return err
	}
	return nil
}

func (u *ProfileUsecase) Get(ctx context.Context, id string) (*Profile, error) {
	return u.repo.GetByID(ctx, id)
}

func (u *ProfileUsecase) List(ctx context.Context, page, pageSize int) ([]*Profile, int64, error) {
	return u.repo.List(ctx, page, pageSize)
}

func containsNewline(s string) bool {
	for _, r := range s {
		if r == '\n' || r == '\r' {
			return true
		}
	}
	return false
}

// renderValidationError normalizes an autoinstall render failure into a
// field-scoped validation error the API can surface.
func renderValidationError(err error) error {
	var ve *ValidationError
	if asValidation(err, &ve) {
		return ve
	}
	return &ValidationError{Fields: map[string]string{
		"user_data_template": "profile does not render to a valid autoinstall document: " + err.Error()}}
}
