package biz

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Flatcar day-2 lifecycle settings (003-flatcar-lifecycle): updates and
// maintenance windows, the data disk, and Docker Compose.

// UpdateSource selects where installed hosts get OS updates. The empty value
// is the default: resolved at render time by ResolveUpdateSource.
type UpdateSource string

const (
	UpdateDefault  UpdateSource = ""
	UpdateInternal UpdateSource = "internal"
	UpdatePublic   UpdateSource = "public"
	UpdateDisabled UpdateSource = "disabled"
)

// RebootStrategy is locksmithd's REBOOT_STRATEGY (etcd-lock is out of scope).
type RebootStrategy string

const (
	RebootAuto RebootStrategy = "reboot"
	RebootOff  RebootStrategy = "off"
)

// DataFS is the data-disk filesystem type.
type DataFS string

const (
	DataFSExt4 DataFS = "ext4"
	DataFSXFS  DataFS = "xfs"
)

const (
	maxComposeStacks   = 32
	minWindowLength    = 30 * time.Minute
	maxWindowLength    = 168 * time.Hour
	dataDiskByIDPrefix = "/dev/disk/by-id/"
)

var (
	windowStartRe    = regexp.MustCompile(`(?i)^((mon|tue|wed|thu|fri|sat|sun) )?([01][0-9]|2[0-3]):[0-5][0-9]$`)
	stackNameRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	dataDiskRe       = regexp.MustCompile(`^/dev/disk/by-id/[A-Za-z0-9._:+@-]+$`)
	composeVersionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	updateGroupRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// ParseUpdateSource accepts "", internal, public or disabled.
func ParseUpdateSource(s string) (UpdateSource, bool) {
	switch u := UpdateSource(s); u {
	case UpdateDefault, UpdateInternal, UpdatePublic, UpdateDisabled:
		return u, true
	}
	return "", false
}

// ParseRebootStrategy accepts reboot or off; empty means reboot.
func ParseRebootStrategy(s string) (RebootStrategy, bool) {
	switch r := RebootStrategy(s); r {
	case "":
		return RebootAuto, true
	case RebootAuto, RebootOff:
		return r, true
	}
	return "", false
}

// ParseDataFS accepts ext4 or xfs; empty means ext4.
func ParseDataFS(s string) (DataFS, bool) {
	switch f := DataFS(s); f {
	case "":
		return DataFSExt4, true
	case DataFSExt4, DataFSXFS:
		return f, true
	}
	return "", false
}

// ValidWindowStart reports whether s is a locksmith window start: "HH:MM" or
// "Thu 04:00" (short weekday, any case).
func ValidWindowStart(s string) bool { return windowStartRe.MatchString(s) }

// ValidWindowLength checks a Go duration between 30m and 168h.
func ValidWindowLength(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil {
		return errors.New("must be a duration such as 2h or 1h30m")
	}
	if d < minWindowLength || d > maxWindowLength {
		return errors.New("must be between 30m and 168h")
	}
	return nil
}

// ValidStackName reports whether s is a safe compose stack name: usable as a
// systemd instance name and a single path segment.
func ValidStackName(s string) bool { return stackNameRe.MatchString(s) }

// ValidateStacks returns per-entry field errors (compose_stacks[n]) and a
// list-level error for too many entries.
func ValidateStacks(stacks []string) map[string]string {
	errs := map[string]string{}
	if len(stacks) > maxComposeStacks {
		errs["compose_stacks"] = fmt.Sprintf("at most %d stacks", maxComposeStacks)
	}
	seen := map[string]bool{}
	for i, s := range stacks {
		key := fmt.Sprintf("compose_stacks[%d]", i)
		switch {
		case !ValidStackName(s):
			errs[key] = "lowercase letters, digits, - and _; 1-63 chars, starting with a letter or digit"
		case seen[s]:
			errs[key] = "duplicate"
		}
		seen[s] = true
	}
	return errs
}

// ValidDataDiskPath requires a stable /dev/disk/by-id/ path (no traversal).
func ValidDataDiskPath(s string) bool {
	return dataDiskRe.MatchString(s) && !strings.Contains(s, "..") &&
		len(s) > len(dataDiskByIDPrefix)
}

// ValidComposeVersion reports whether s is an x.y.z Compose version.
func ValidComposeVersion(s string) bool { return composeVersionRe.MatchString(s) }

// ValidUpdateGroup reports whether s is a channel name, group alias or UUID.
func ValidUpdateGroup(s string) bool { return updateGroupRe.MatchString(s) }

// ResolveUpdateSource turns the stored value into the effective one: the
// default ("") is the internal server when one is configured, else disabled.
func ResolveUpdateSource(stored UpdateSource, internalConfigured bool) UpdateSource {
	if stored != UpdateDefault {
		return stored
	}
	if internalConfigured {
		return UpdateInternal
	}
	return UpdateDisabled
}

// ResolvedWindowStart is the window start a host gets: the machine override
// when the profile defines a window, else the profile's (possibly none).
func ResolvedWindowStart(p *Profile, m *Machine) string {
	if p == nil || p.WindowStart == "" {
		return ""
	}
	if m != nil && m.WindowStartOverride != "" {
		return m.WindowStartOverride
	}
	return p.WindowStart
}

// ComposeCatalog lists the Compose versions whose sysext image is stored and
// matches its pin (FR-013). Implemented by the data layer.
type ComposeCatalog interface {
	PinnedVersions(ctx context.Context) ([]string, error)
}

// WithInternalUpdateServer records whether boot_files.flatcar.update_server_url
// is configured, which an explicit update_source=internal requires (FR-011).
func (u *ProfileUsecase) WithInternalUpdateServer(configured bool) *ProfileUsecase {
	u.internalUpdates = configured
	return u
}

// WithComposeCatalog enables checking compose_version against the mirror.
func (u *ProfileUsecase) WithComposeCatalog(c ComposeCatalog) *ProfileUsecase {
	u.compose = c
	return u
}

const notUbuntu = "not supported for ubuntu"

// rejectLifecycle flags any Flatcar lifecycle field set on an Ubuntu profile.
// The UI's defaults (reboot, ext4) count as unset.
func (in *ProfileInput) rejectLifecycle(fields map[string]string) {
	setIf(fields, in.UpdateSource != "", "update_source", notUbuntu)
	setIf(fields, in.UpdateGroup != "", "update_group", notUbuntu)
	setIf(fields, in.RebootStrategy != "" && in.RebootStrategy != RebootAuto, "reboot_strategy", notUbuntu)
	setIf(fields, in.WindowStart != "" || in.WindowLength != "", "window_start", notUbuntu)
	setIf(fields, in.DataDiskEnabled, "data_disk_enabled", notUbuntu)
	setIf(fields, in.DataFS != "" && in.DataFS != DataFSExt4, "data_fs", notUbuntu)
	setIf(fields, in.ComposeVersion != "", "compose_version", notUbuntu)
	setIf(fields, len(in.ComposeStacks) > 0, "compose_stacks", notUbuntu)
	in.RebootStrategy, in.DataFS = "", ""
}

// validateLifecycle checks the Flatcar lifecycle fields' formats and fills
// in the reboot strategy and data filesystem defaults.
func (in *ProfileInput) validateLifecycle(fields map[string]string) {
	if _, ok := ParseUpdateSource(string(in.UpdateSource)); !ok {
		fields["update_source"] = "must be internal, public or disabled (empty for the default)"
	}
	if in.UpdateGroup != "" && !ValidUpdateGroup(in.UpdateGroup) {
		fields["update_group"] = "letters, digits, . _ - (max 64), or a group UUID"
	}
	if r, ok := ParseRebootStrategy(string(in.RebootStrategy)); ok {
		in.RebootStrategy = r
	} else {
		fields["reboot_strategy"] = "must be reboot or off"
	}
	if f, ok := ParseDataFS(string(in.DataFS)); ok {
		in.DataFS = f
	} else {
		fields["data_fs"] = "must be ext4 or xfs"
	}
	in.validateWindow(fields)
	if in.ComposeVersion != "" && !ValidComposeVersion(in.ComposeVersion) {
		fields["compose_version"] = "must look like 5.8.1"
	}
	for k, v := range ValidateStacks(in.ComposeStacks) {
		fields[k] = v
	}
	if len(in.ComposeStacks) > 0 && in.ComposeVersion == "" && fields["compose_stacks"] == "" {
		fields["compose_stacks"] = "requires compose_version"
	}
}

func (in *ProfileInput) validateWindow(fields map[string]string) {
	switch {
	case in.WindowStart == "" && in.WindowLength == "":
	case in.WindowStart == "":
		fields["window_start"] = "required with window_length"
	case !ValidWindowStart(in.WindowStart):
		fields["window_start"] = `must be "HH:MM" or "Thu 04:00"`
	case in.WindowLength == "":
		fields["window_length"] = "required with window_start"
	default:
		if err := ValidWindowLength(in.WindowLength); err != nil {
			fields["window_length"] = err.Error()
		}
	}
}

// checkLifecycle merges err (the input's own validation) with the checks
// that need configuration or the database: an explicit internal update
// source needs a configured server, and compose_version must be mirrored.
func (u *ProfileUsecase) checkLifecycle(ctx context.Context, in *ProfileInput, err error) error {
	fields := map[string]string{}
	var ve *ValidationError
	if errors.As(err, &ve) {
		fields = ve.Fields
	} else if err != nil {
		return err
	}
	if in.OSFamily == OSFlatcar {
		if in.UpdateSource == UpdateInternal && !u.internalUpdates {
			fields["update_source"] = "internal update server is not configured"
		}
		if in.ComposeVersion != "" && fields["compose_version"] == "" {
			if msg, cerr := u.composeMirrored(ctx, in.ComposeVersion); cerr != nil {
				return cerr
			} else if msg != "" {
				fields["compose_version"] = msg
			}
		}
	}
	if in.OSFamily == OSUbuntuCloud && in.CloudImageVersion != "" && fields["cloud_image_version"] == "" {
		msg, cerr := u.checkCloudImage(ctx, in.Release, in.CloudImageVersion)
		if cerr != nil {
			return cerr
		}
		setIf(fields, msg != "", "cloud_image_version", msg)
	}
	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

// composeMirrored returns "" when version is mirrored, else a field message.
func (u *ProfileUsecase) composeMirrored(ctx context.Context, version string) (string, error) {
	var versions []string
	if u.compose != nil {
		var err error
		if versions, err = u.compose.PinnedVersions(ctx); err != nil {
			return "", fmt.Errorf("list compose versions: %w", err)
		}
	}
	for _, v := range versions {
		if v == version {
			return "", nil
		}
	}
	avail := "none"
	if len(versions) > 0 {
		avail = strings.Join(versions, ", ")
	}
	return "not mirrored; available: " + avail, nil
}

// resetLifecycle clears the Flatcar lifecycle fields (clone to Ubuntu).
func resetLifecycle(p *Profile) {
	p.UpdateSource, p.UpdateGroup, p.RebootStrategy = "", "", ""
	p.WindowStart, p.WindowLength = "", ""
	p.DataDiskEnabled, p.DataFS = false, ""
	p.ComposeVersion, p.ComposeStacks = "", nil
}

// validateMachineLifecycle checks a machine's data disk and window override.
func validateMachineLifecycle(fields map[string]string, dataDisk, windowStart *string) {
	if dataDisk != nil && *dataDisk != "" && !ValidDataDiskPath(*dataDisk) {
		fields["data_disk"] = "must be a /dev/disk/by-id/ path"
	}
	if windowStart != nil && *windowStart != "" && !ValidWindowStart(*windowStart) {
		fields["window_start_override"] = `must be "HH:MM" or "Thu 04:00"`
	}
}

// checkMachineUpdate validates the lifecycle part of a machine update and
// reports whether it arms the wipe flag. Arming needs a data disk. An armed
// wipe belongs to the disk it was armed for: changing or clearing data_disk
// disarms it unless the same update arms it again (which counts as arming).
func checkMachineUpdate(current *Machine, up *MachineUpdate) (bool, error) {
	fields := map[string]string{}
	validateMachineLifecycle(fields, up.DataDisk, up.WindowStartOverride)
	if up.SSHAuthorizedKeys != nil {
		keys := validateMachineKeys(fields, *up.SSHAuthorizedKeys)
		up.SSHAuthorizedKeys = &keys
	}
	disk, diskChanged := current.DataDisk, false
	if up.DataDisk != nil {
		disk, diskChanged = *up.DataDisk, *up.DataDisk != current.DataDisk
	}
	arm := up.WipeDataNextInstall != nil && *up.WipeDataNextInstall
	switch {
	case arm && disk == "":
		fields["wipe_data_next_install"] = "requires a data_disk"
	case !arm && diskChanged && current.WipeDataNextInstall:
		off := false
		up.WipeDataNextInstall = &off
	}
	if len(fields) > 0 {
		return false, &ValidationError{Fields: fields}
	}
	return arm && (!current.WipeDataNextInstall || diskChanged), nil
}

// checkDataDisk enforces FR-002 at provision time: a data-disk profile needs
// the machine's data_disk, and it must not be the install disk.
func checkDataDisk(p *Profile, m *Machine) error {
	if !p.OSFamily.HasDataDisk() || !p.DataDiskEnabled {
		return nil
	}
	switch m.DataDisk {
	case "":
		return &ValidationError{Fields: map[string]string{
			"data_disk": "required: the profile enables a data disk"}}
	case p.InstallDisk:
		return &ValidationError{Fields: map[string]string{"data_disk": "must differ from install_disk"}}
	}
	return nil
}
