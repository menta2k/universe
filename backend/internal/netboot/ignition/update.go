package ignition

import (
	"fmt"
	"strings"

	"github.com/menta2k/universe/backend/internal/biz"
)

// updateConfPath is Flatcar's update and reboot configuration (research R4).
const updateConfPath = "/etc/flatcar/update.conf"

// updateConfFile renders /etc/flatcar/update.conf for every Flatcar host:
// GROUP, SERVER (omitted for the public server), REBOOT_STRATEGY and, with a
// window, the locksmithd window keys. Every value is validated first, so
// none can carry a newline into the file.
func updateConfFile(in Input) (file, error) {
	p := in.Profile
	stored, ok := biz.ParseUpdateSource(string(p.UpdateSource))
	if !ok {
		return file{}, fmt.Errorf("invalid update source %q", p.UpdateSource)
	}
	src := biz.ResolveUpdateSource(stored, in.UpdateServerURL != "")
	strategy, ok := biz.ParseRebootStrategy(string(p.RebootStrategy))
	if !ok {
		return file{}, fmt.Errorf("invalid reboot strategy %q", p.RebootStrategy)
	}
	group := p.UpdateGroup
	if group == "" {
		group = p.Release
	}
	if !biz.ValidUpdateGroup(group) {
		return file{}, fmt.Errorf("invalid update group %q", group)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "GROUP=%s\n", group)
	switch src {
	case biz.UpdateInternal:
		if !baseURLRe.MatchString(in.UpdateServerURL) || !strings.HasSuffix(in.UpdateServerURL, "/v1/update/") {
			return file{}, fmt.Errorf("invalid or missing update server url %q", in.UpdateServerURL)
		}
		fmt.Fprintf(&b, "SERVER=%s\n", in.UpdateServerURL)
	case biz.UpdateDisabled:
		b.WriteString("SERVER=disabled\n")
	}
	fmt.Fprintf(&b, "REBOOT_STRATEGY=%s\n", strategy)
	if err := writeWindow(&b, in); err != nil {
		return file{}, err
	}
	f := newFile(updateConfPath, 0o644, b.String())
	f.Overwrite = ptr(true)
	return f, nil
}

// writeWindow appends the locksmithd reboot window, if the profile has one.
func writeWindow(b *strings.Builder, in Input) error {
	p := in.Profile
	if p.WindowStart == "" && p.WindowLength == "" {
		return nil
	}
	start := biz.ResolvedWindowStart(p, in.Machine)
	if !biz.ValidWindowStart(start) {
		return fmt.Errorf("invalid maintenance window start %q", start)
	}
	if err := biz.ValidWindowLength(p.WindowLength); err != nil {
		return fmt.Errorf("invalid maintenance window length %q: %w", p.WindowLength, err)
	}
	fmt.Fprintf(b, "LOCKSMITHD_REBOOT_WINDOW_START=%q\nLOCKSMITHD_REBOOT_WINDOW_LENGTH=%s\n", start, p.WindowLength)
	return nil
}
