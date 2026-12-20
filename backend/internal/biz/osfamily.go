package biz

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// OSFamily selects the installer pipeline for a profile (002-flatcar).
type OSFamily string

const (
	OSUbuntu  OSFamily = "ubuntu"
	OSFlatcar OSFamily = "flatcar"
	// OSUbuntuCloud is the Ubuntu minimal cloud image (004).
	OSUbuntuCloud OSFamily = "ubuntu_cloud"
)

// VerifiesFirstBoot reports whether a successful install still has to be
// confirmed by the installed system before the session completes.
func (f OSFamily) VerifiesFirstBoot() bool { return f == OSFlatcar || f == OSUbuntuCloud }

// HasDataDisk reports whether the family supports the second data disk.
func (f OSFamily) HasDataDisk() bool { return f == OSFlatcar || f == OSUbuntuCloud }

// FlatcarChannel is a Flatcar release channel.
type FlatcarChannel string

const (
	ChannelStable FlatcarChannel = "stable"
	ChannelBeta   FlatcarChannel = "beta"
	ChannelAlpha  FlatcarChannel = "alpha"
)

// MaxFirewallAllow caps the number of extra inbound firewall rules.
const MaxFirewallAllow = 64

var (
	flatcarVersionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	firewallAllowRe  = regexp.MustCompile(`^(tcp|udp)/(\d{1,5})(?:-(\d{1,5}))?$`)
	installDiskRe    = regexp.MustCompile(`^/dev/[A-Za-z0-9/_.:+-]+$`)
)

// ParseOSFamily maps the API value to an OSFamily; empty means Ubuntu (back-compat).
func ParseOSFamily(s string) (OSFamily, error) {
	switch OSFamily(s) {
	case "", OSUbuntu:
		return OSUbuntu, nil
	case OSFlatcar:
		return OSFlatcar, nil
	case OSUbuntuCloud:
		return OSUbuntuCloud, nil
	}
	return "", fmt.Errorf("unknown os family %q", s)
}

// ValidFlatcarChannel reports whether c is stable, beta or alpha.
func ValidFlatcarChannel(c string) bool {
	switch FlatcarChannel(c) {
	case ChannelStable, ChannelBeta, ChannelAlpha:
		return true
	}
	return false
}

// ValidateRelease checks the release against the family's allowed values.
func ValidateRelease(fam OSFamily, release string) error {
	switch fam {
	case OSUbuntu:
		if UbuntuRelease(release) == ReleaseJammy || UbuntuRelease(release) == ReleaseNoble {
			return nil
		}
		return errors.New("must be jammy or noble")
	case OSFlatcar:
		if ValidFlatcarChannel(release) {
			return nil
		}
		return errors.New("must be stable, beta or alpha")
	case OSUbuntuCloud:
		if UbuntuRelease(release) == ReleaseNoble {
			return nil
		}
		return errors.New("must be noble")
	}
	return fmt.Errorf("unknown os family %q", fam)
}

// ValidFlatcarVersion reports whether v looks like a Flatcar version (NNNN.N.N).
func ValidFlatcarVersion(v string) bool { return flatcarVersionRe.MatchString(v) }

// CompareFlatcarVersions compares two valid versions numerically per component.
func CompareFlatcarVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return len(pa) - len(pb)
}

// FirewallAllowError reports the first invalid firewall_allow entry.
type FirewallAllowError struct {
	Index int
	Msg   string
}

func (e *FirewallAllowError) Error() string {
	return fmt.Sprintf("firewall_allow[%d]: %s", e.Index, e.Msg)
}

// Field is the API field key for this error.
func (e *FirewallAllowError) Field() string { return fmt.Sprintf("firewall_allow[%d]", e.Index) }

func asFirewallErr(err error, target **FirewallAllowError) bool { return errors.As(err, target) }

// ParseFirewallAllow validates entries of the form tcp/PORT or udp/PORT-PORT.
func ParseFirewallAllow(entries []string) error {
	if len(entries) > MaxFirewallAllow {
		return &FirewallAllowError{Index: MaxFirewallAllow, Msg: fmt.Sprintf("at most %d entries", MaxFirewallAllow)}
	}
	for i, e := range entries {
		if msg := checkFirewallEntry(e); msg != "" {
			return &FirewallAllowError{Index: i, Msg: msg}
		}
	}
	return nil
}

func checkFirewallEntry(e string) string {
	m := firewallAllowRe.FindStringSubmatch(e)
	if m == nil {
		return "must be tcp/PORT or udp/PORT[-PORT]"
	}
	lo, _ := strconv.Atoi(m[2])
	hi := lo
	if m[3] != "" {
		hi, _ = strconv.Atoi(m[3])
	}
	if lo < 1 || hi > 65535 || lo > 65535 {
		return "ports must be between 1 and 65535"
	}
	if hi < lo {
		return "port range must be ascending"
	}
	return ""
}

// ValidInstallDisk accepts absolute /dev paths (including by-id / by-path
// names) without traversal segments, at most 255 characters.
func ValidInstallDisk(d string) bool {
	if len(d) > 255 || !installDiskRe.MatchString(d) || d == "/dev/" {
		return false
	}
	for _, seg := range strings.Split(d, "/") {
		if seg == ".." || seg == "." {
			return false
		}
	}
	return true
}

// FlatcarVersionSource is the stored-artifact view version resolution needs.
type FlatcarVersionSource interface {
	ListFlatcarVersions(ctx context.Context, channel string) ([]string, error)
	FlatcarVersionComplete(ctx context.Context, version string) (bool, error)
}

// ErrNoFlatcarFiles means no complete Flatcar set is stored for a profile.
var ErrNoFlatcarFiles = errors.New("no complete flatcar boot files stored")

// ResolveFlatcarVersion picks the version a profile installs (research R8):
// its pinned version (matched by version alone) if complete, otherwise the
// newest complete set stored for its channel.
func ResolveFlatcarVersion(ctx context.Context, src FlatcarVersionSource, p *Profile) (string, error) {
	if p.FlatcarVersion != "" {
		ok, err := src.FlatcarVersionComplete(ctx, p.FlatcarVersion)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", ErrNoFlatcarFiles
		}
		return p.FlatcarVersion, nil
	}
	versions, err := src.ListFlatcarVersions(ctx, p.Release)
	if err != nil {
		return "", err
	}
	if len(versions) == 0 {
		return "", ErrNoFlatcarFiles
	}
	return versions[0], nil
}
