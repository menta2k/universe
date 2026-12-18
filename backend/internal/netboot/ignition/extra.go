package ignition

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	butane "github.com/coreos/ignition/v2/butane/config"
	"github.com/coreos/ignition/v2/butane/config/common"
	"github.com/coreos/ignition/v2/config/v3_4/types"
	"gopkg.in/yaml.v3"
)

// MaxExtraBytes bounds a profile's butane_extra snippet.
const MaxExtraBytes = 64 << 10

// Paths and units netbootd manages on the installed host; an extra snippet
// may not touch them (research R10).
var (
	reservedFiles = []string{"/etc/hostname", "/etc/ssh/sshd_config", "/var/lib/nftables/rules-save", "/etc/fstab"}
	// Whole trees: hardening (sshd, nftables), networkd (lexical order decides
	// which .network wins), netbootd state, and unit/drop-in files that could
	// override reserved units behind Ignition's systemd section.
	reservedPrefixes = []string{
		"/etc/systemd/network/", "/etc/netbootd/", "/opt/netbootd/", "/var/lib/netbootd/", "/var/lib/nftables/",
		"/etc/ssh/", "/etc/systemd/system/netbootd-", "/etc/systemd/system/nftables.service",
		"/etc/systemd/system/sshd.", "/etc/systemd/system/sshd@",
		// 003 (research R9): updates, extensions, the data disk and the
		// container runtime that lives on it.
		"/etc/flatcar/", "/etc/extensions/", "/opt/extensions/", "/etc/sysupdate.", "/etc/sysupdate.d/",
		// every other systemd-sysext search directory: an image there could
		// shadow the pinned Compose binaries.
		"/var/lib/extensions/", "/run/extensions/", "/usr/local/lib/extensions/",
		"/etc/docker/", "/etc/containerd/",
		"/var/mnt/data", "/var/lib/docker", "/var/lib/containerd", "/var/lib/apps",
		"/etc/systemd/system/docker.service", "/etc/systemd/system/containerd.service",
		"/etc/systemd/system/locksmithd.service", "/etc/systemd/system/update-engine.service",
		"/etc/systemd/system/systemd-sysupdate", "/etc/systemd/system/systemd-sysext.service",
		"/etc/systemd/system/var-",
	}
	reservedUnits = []string{"nftables.service", "docker.service", "containerd.service",
		"locksmithd.service", "update-engine.service", "systemd-sysext.service"}
	reservedUnitPrefix = []string{"netbootd-", "sshd.", "sshd@", "systemd-sysupdate", "var-"}
)

// ExtraValidator adapts ValidateExtra to biz.ButaneValidator.
type ExtraValidator struct{}

func (ExtraValidator) ValidateExtra(src, installUser string) error {
	return ValidateExtra(src, installUser)
}

// ValidateExtra checks an operator Butane snippet: a complete flatcar 1.1.0
// document that translates without any report entry and does not redefine
// what netbootd manages. installUser is the profile's login user.
func ValidateExtra(src, installUser string) error {
	_, err := translateExtra(src, installUser)
	return err
}

// translateExtra validates src and returns its Ignition JSON ("" if empty).
func translateExtra(src, installUser string) (string, error) {
	if strings.TrimSpace(src) == "" {
		return "", nil
	}
	if len(src) > MaxExtraBytes {
		return "", fmt.Errorf("butane snippet exceeds 64 KiB (%d bytes)", len(src))
	}
	var head struct {
		Variant string `yaml:"variant"`
		Version string `yaml:"version"`
	}
	if err := yaml.Unmarshal([]byte(src), &head); err != nil {
		return "", fmt.Errorf("butane snippet is not valid YAML: %w", err)
	}
	if head.Variant != butaneVariant || head.Version != butaneVersion {
		return "", fmt.Errorf("butane snippet must declare variant: %s and version: %s (got %q %q)",
			butaneVariant, butaneVersion, head.Variant, head.Version)
	}
	out, rpt, err := butane.TranslateBytes([]byte(src), common.TranslateBytesOptions{
		TranslateOptions: common.TranslateOptions{NoResourceAutoCompression: true},
	})
	if err != nil {
		return "", fmt.Errorf("butane snippet: %w", err)
	}
	if len(rpt.Entries) > 0 {
		return "", fmt.Errorf("butane snippet: %s", strings.TrimSpace(rpt.String()))
	}
	var cfg types.Config
	if err := json.Unmarshal(out, &cfg); err != nil {
		return "", fmt.Errorf("butane snippet: decode ignition: %w", err)
	}
	if err := extraConflicts(cfg, installUser); err != nil {
		return "", err
	}
	return string(out), nil
}

// extraConflicts reports every netbootd-managed user, path or unit cfg defines.
func extraConflicts(cfg types.Config, installUser string) error {
	var errs []error
	if len(cfg.Ignition.Config.Merge) > 0 || cfg.Ignition.Config.Replace.Source != nil {
		errs = append(errs, errors.New("ignition.config merge/replace is not allowed (it could override netbootd settings)"))
	}
	if len(cfg.Storage.Disks)+len(cfg.Storage.Raid)+len(cfg.Storage.Filesystems)+len(cfg.Storage.Luks) > 0 {
		errs = append(errs, errors.New("storage disks/raid/filesystems/luks are not allowed: flatcar-install owns the disk layout"))
	}
	for _, u := range cfg.Passwd.Users {
		if u.Name == "core" || u.Name == installUser {
			errs = append(errs, fmt.Errorf("user %q is managed by the profile", u.Name))
		}
	}
	paths := make([]string, 0, len(cfg.Storage.Files)+len(cfg.Storage.Links)+len(cfg.Storage.Directories))
	for _, f := range cfg.Storage.Files {
		paths = append(paths, f.Path)
	}
	for _, l := range cfg.Storage.Links {
		paths = append(paths, l.Path)
	}
	for _, d := range cfg.Storage.Directories {
		paths = append(paths, d.Path)
	}
	for _, p := range paths {
		if reservedPath(p) {
			errs = append(errs, fmt.Errorf("path %s is managed by netbootd", p))
		}
	}
	for _, l := range cfg.Storage.Links {
		if l.Target != nil && reservedTarget(l.Path, *l.Target) {
			errs = append(errs, fmt.Errorf("link %s -> %s leads into paths managed by netbootd", l.Path, *l.Target))
		}
	}
	for _, u := range cfg.Systemd.Units {
		if reservedUnit(u.Name) {
			errs = append(errs, fmt.Errorf("unit %s is managed by netbootd", u.Name))
		}
	}
	return errors.Join(errs...)
}

func reservedPath(p string) bool {
	p = path.Clean(p)
	for _, r := range reservedFiles {
		if p == r {
			return true
		}
	}
	for _, r := range reservedPrefixes {
		if strings.HasPrefix(p, r) || p+"/" == r {
			return true
		}
	}
	return false
}

// reservedTarget reports whether a link at linkPath to target lands on a
// reserved path or on a directory above one (a later file could then be
// written through the link).
func reservedTarget(linkPath, target string) bool {
	if !path.IsAbs(target) {
		target = path.Join(path.Dir(linkPath), target)
	}
	t := path.Clean(target)
	if reservedPath(t) {
		return true
	}
	for _, r := range append(append([]string{}, reservedFiles...), reservedPrefixes...) {
		if t == "/" || strings.HasPrefix(r, t+"/") {
			return true
		}
	}
	return false
}

func reservedUnit(name string) bool {
	for _, r := range reservedUnits {
		if name == r {
			return true
		}
	}
	for _, r := range reservedUnitPrefix {
		if strings.HasPrefix(name, r) {
			return true
		}
	}
	return false
}
