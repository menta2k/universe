package biz

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// maxDataMount caps the length of a data disk folder.
const maxDataMount = 200

var (
	cloudImageVersionRe = regexp.MustCompile(`^[0-9]{8}(\.[0-9]+)?$`)
	// dataMountRe admits only characters that need no escaping in fstab,
	// systemd unit names and shell.
	dataMountRe = regexp.MustCompile(`^(/[A-Za-z0-9_][A-Za-z0-9._-]*)+$`)

	debPackageRe = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]+$`)
	timezoneRe   = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+){0,2}$`)

	errDataMountPath   = errors.New("must be an absolute path")
	errDataMountSystem = errors.New("is a system folder")
)

// systemFolders are the top-level folders the installed system uses itself.
var systemFolders = map[string]bool{
	"bin": true, "boot": true, "cdrom": true, "dev": true, "etc": true, "home": true, "lib": true,
	"lib32": true, "lib64": true, "libx32": true, "media": true, "proc": true, "root": true, "run": true,
	"sbin": true, "snap": true, "sys": true, "tmp": true, "usr": true, "var": true,
}

// sharedFolders are free for folders of the operator's own, but are not
// themselves a place to mount a disk.
var sharedFolders = map[string]bool{"mnt": true, "opt": true, "srv": true}

// ValidCloudImageVersion reports whether v is the date of a published Ubuntu
// cloud image, e.g. 20261211 or 20250220.1.
func ValidCloudImageVersion(v string) bool { return cloudImageVersionRe.MatchString(v) }

// CompareCloudImageVersions orders two valid versions, oldest first.
func CompareCloudImageVersions(a, b string) int {
	dayA, buildA, _ := strings.Cut(a, ".")
	dayB, buildB, _ := strings.Cut(b, ".")
	x, _ := strconv.Atoi(buildA) // no build number counts as 0
	y, _ := strconv.Atoi(buildB)
	return cmp.Or(strings.Compare(dayA, dayB), cmp.Compare(x, y))
}

// ValidTimezone reports whether tz has the form of a time zone name.
func ValidTimezone(tz string) bool { return len(tz) <= 64 && timezoneRe.MatchString(tz) }

// CheckDataMount checks the folder a cloud image's data disk is mounted at.
func CheckDataMount(p string) error {
	if len(p) > maxDataMount || !dataMountRe.MatchString(p) {
		return errDataMountPath
	}
	seg := strings.Split(p[1:], "/")
	if systemFolders[seg[0]] || sharedFolders[seg[0]] && len(seg) == 1 ||
		seg[0] == "opt" && seg[1] == "netbootd" {
		return errDataMountSystem
	}
	return nil
}

// CloudImageCatalog lists the image versions that are ready to install,
// newest first. Implemented by the data layer.
type CloudImageCatalog interface {
	ReadyCloudImages(ctx context.Context, release string) ([]string, error)
}

// WithCloudImages enables checking a pinned cloud_image_version.
func (u *ProfileUsecase) WithCloudImages(c CloudImageCatalog) *ProfileUsecase {
	u.cloudImages = c
	return u
}

// checkCloudImage returns "" when version is ready to install, else a field
// message.
func (u *ProfileUsecase) checkCloudImage(ctx context.Context, release, version string) (string, error) {
	var ready []string
	if u.cloudImages != nil {
		var err error
		if ready, err = u.cloudImages.ReadyCloudImages(ctx, release); err != nil {
			return "", fmt.Errorf("list cloud images: %w", err)
		}
	}
	if slices.Contains(ready, version) {
		return "", nil
	}
	if len(ready) == 0 {
		return "not stored; available: none", nil
	}
	return "not stored; available: " + strings.Join(ready, ", "), nil
}

// validateCloud rejects settings of other families and checks the ones of the
// Ubuntu minimal cloud image (004 data-model.md).
func (in *ProfileInput) validateCloud(fields map[string]string) {
	if err := ValidateRelease(OSUbuntuCloud, in.Release); err != nil {
		fields["release"] = err.Error()
	}
	if in.CloudImageVersion != "" && !ValidCloudImageVersion(in.CloudImageVersion) {
		fields["cloud_image_version"] = "must look like 20261211"
	}
	in.validateCloudAccess(fields)
	in.validateCloudDisks(fields)
	in.validateFirewall(fields)
	in.validateCloudSystem(fields)
	in.rejectForCloud(fields)
	if in.GuestAgent == nil {
		on := true
		in.GuestAgent = &on
	}
}

func (in *ProfileInput) validateCloudAccess(fields map[string]string) {
	if len(in.SSHAuthorizedKeys) == 0 {
		fields["ssh_authorized_keys"] = "at least one key is required"
	}
	for _, k := range in.SSHAuthorizedKeys {
		if containsNewline(strings.TrimSpace(k)) {
			fields["ssh_authorized_keys"] = "one key per entry"
		}
	}
	if in.InstallUsername == "root" {
		fields["install_username"] = "root login is turned off; choose another name"
	}
}

func (in *ProfileInput) validateCloudDisks(fields map[string]string) {
	switch {
	case !ValidInstallDisk(in.InstallDisk):
		fields["install_disk"] = "must be an absolute /dev path, e.g. /dev/sda or /dev/disk/by-id/..."
	case in.DataDiskEnabled && !ValidDataDiskPath(in.InstallDisk):
		// With two disks, /dev/sda can be either of them after a restart.
		fields["install_disk"] = "must be a /dev/disk/by-id/ path when the data disk is enabled"
	}
	if in.DataMount != "" {
		if !in.DataDiskEnabled {
			fields["data_mount"] = "needs data_disk_enabled"
		} else if err := CheckDataMount(in.DataMount); err != nil {
			fields["data_mount"] = err.Error()
		}
	}
	if in.DataFS == "" {
		in.DataFS = DataFSExt4
	}
	if in.DataFS != DataFSExt4 {
		fields["data_fs"] = "must be ext4"
	}
}

func (in *ProfileInput) validateCloudSystem(fields map[string]string) {
	for i, p := range in.Packages {
		if !debPackageRe.MatchString(p) {
			fields[fmt.Sprintf("packages[%d]", i)] = "not a Debian package name"
		}
	}
	for i, c := range in.LateCommands {
		switch {
		case strings.TrimSpace(c) == "":
			fields[fmt.Sprintf("late_commands[%d]", i)] = "must not be empty"
		case strings.ContainsAny(c, "\r\n\x00"):
			fields[fmt.Sprintf("late_commands[%d]", i)] = "must be one line"
		}
	}
	for _, d := range in.DefaultDNS {
		if _, err := netip.ParseAddr(d); err != nil {
			fields["default_dns"] = "must be IP addresses"
		}
	}
	if in.Timezone != "" && !ValidTimezone(in.Timezone) {
		fields["timezone"] = "must look like Europe/Sofia"
	}
}

// rejectForCloud flags settings of the other families. The UI's defaults
// count as unset and are not stored.
func (in *ProfileInput) rejectForCloud(fields map[string]string) {
	const notCloud = "not supported for ubuntu_cloud"
	setIf(fields, in.StorageLayout.Mode != "" || in.StorageLayout.Custom != nil, "storage_layout", notCloud)
	setIf(fields, len(in.NetworkConfig) > 0, "network_config", notCloud)
	setIf(fields, in.KeyboardLayout != "" && in.KeyboardLayout != defaultKeyboardLayout, "keyboard_layout", notCloud)
	setIf(fields, in.KeyboardVariant != "", "keyboard_variant", notCloud)
	setIf(fields, in.Locale != "" && in.Locale != defaultLocale, "locale", notCloud)
	setIf(fields, in.UserDataTemplate != "", "user_data_template", notCloud)
	setIf(fields, in.KernelCmdlineExtra != "", "kernel_cmdline_extra", notCloud)
	setIf(fields, in.ButaneExtra != "", "butane_extra", notCloud)
	setIf(fields, in.FlatcarVersion != "", "flatcar_version", notCloud)
	setIf(fields, in.UpdateSource != "", "update_source", notCloud)
	setIf(fields, in.UpdateGroup != "", "update_group", notCloud)
	setIf(fields, in.RebootStrategy != "" && in.RebootStrategy != RebootAuto, "reboot_strategy", notCloud)
	setIf(fields, in.WindowStart != "" || in.WindowLength != "", "window_start", notCloud)
	setIf(fields, in.ComposeVersion != "", "compose_version", notCloud)
	setIf(fields, len(in.ComposeStacks) > 0, "compose_stacks", notCloud)
	in.KeyboardLayout, in.Locale, in.RebootStrategy = "", "", ""
}

// rejectCloudFields flags the cloud image's own settings on another family.
func (in *ProfileInput) rejectCloudFields(fields map[string]string, msg string) {
	setIf(fields, in.CloudImageVersion != "", "cloud_image_version", msg)
	setIf(fields, in.DataMount != "", "data_mount", msg)
	setIf(fields, in.GuestAgent != nil && *in.GuestAgent, "guest_agent", msg)
}

// switchToCloud turns a clone into a cloud image profile. Late commands are
// dropped: they run in the installer, first-boot commands in the new VM.
func switchToCloud(p *Profile) error {
	if len(p.SSHAuthorizedKeys) == 0 {
		return &ValidationError{Fields: map[string]string{"ssh_authorized_keys": "at least one key is required"}}
	}
	p.Release, p.UbuntuRelease, p.GuestAgent = string(ReleaseNoble), "", true
	if p.InstallDisk == "" {
		p.InstallDisk = defaultInstallDisk
	}
	p.StorageLayout, p.NetworkConfig, p.LateCommands = StorageLayout{}, nil, nil
	p.UserDataTemplate, p.KeyboardLayout, p.KeyboardVariant, p.Locale = "", "", "", ""
	p.KernelCmdlineExtra, p.FlatcarVersion, p.ButaneExtra = "", "", ""
	resetLifecycle(p)
	in := ProfileInput{Packages: p.Packages, DefaultDNS: p.DefaultDNS, Timezone: p.Timezone,
		SSHAuthorizedKeys: p.SSHAuthorizedKeys, InstallUsername: p.InstallUsername}
	fields := map[string]string{}
	in.validateCloudAccess(fields)
	in.validateCloudSystem(fields)
	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

// leaveCloud clears what another family cannot keep of a cloud image profile.
func leaveCloud(p *Profile) {
	if p.OSFamily != OSUbuntuCloud {
		return
	}
	p.CloudImageVersion, p.DataMount, p.GuestAgent = "", "", false
	p.LateCommands = nil
	resetLifecycle(p)
}
