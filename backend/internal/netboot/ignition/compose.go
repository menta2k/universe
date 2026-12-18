package ignition

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/menta2k/universe/backend/internal/biz"
)

// Docker Compose as a systemd system extension (003, research R6/R7).
const (
	composeLinkPath   = "/etc/extensions/docker-compose.raw"
	composeImageDir   = "/opt/extensions/docker-compose/"
	composeTemplate   = "netbootd-compose@.service"
	composeUnitPrefix = "netbootd-compose@"
)

var sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ComposeImageName is the upstream sysext file name for a Compose version.
func ComposeImageName(version string) string { return biz.ComposeImageName(version) }

// addCompose installs the pinned Compose sysext and the stack units. The
// image is fetched by Ignition from the boot server and checked against the
// pinned hash; a missing pin fails the render (nothing partial is served).
func (l *lifecycle) addCompose(in Input) error {
	p := in.Profile
	if p.ComposeVersion == "" {
		return nil
	}
	if !biz.ValidComposeVersion(p.ComposeVersion) {
		return fmt.Errorf("invalid compose version %q", p.ComposeVersion)
	}
	if !sha256HexRe.MatchString(in.ComposeSHA256) {
		return errors.New("compose version has no valid pinned sha256")
	}
	if errs := biz.ValidateStacks(p.ComposeStacks); len(errs) > 0 {
		return fmt.Errorf("invalid compose stacks: %v", errs)
	}
	img := composeImageDir + ComposeImageName(p.ComposeVersion)
	l.files = append(l.files, file{Path: img, Mode: 0o644, Overwrite: ptr(true), Contents: source{
		Source:       in.bootURL() + "/boot/sysext/compose/" + p.ComposeVersion,
		Verification: &verification{Hash: "sha256-" + in.ComposeSHA256},
	}})
	l.links = append(l.links, link{Path: composeLinkPath, Target: img, Hard: ptr(false), Overwrite: ptr(true)})
	if len(p.ComposeStacks) == 0 {
		return nil
	}
	l.units = append(l.units, unit{Name: composeTemplate, Contents: composeUnitText})
	for _, s := range p.ComposeStacks {
		l.units = append(l.units, unit{Name: composeUnitPrefix + s + ".service", Enabled: ptr(true)})
	}
	return nil
}

// composeUnitText starts a stack from /var/lib/apps/<stack> at boot. A stack
// without a compose.yaml is skipped (condition); stop keeps the containers
// so they come back after a maintenance-window reboot.
const composeUnitText = `[Unit]
Description=netbootd compose stack %i
Requires=docker.service
After=docker.service network-online.target systemd-sysext.service
Wants=network-online.target
RequiresMountsFor=/var/lib/apps
ConditionPathExists=/var/lib/apps/%i/compose.yaml

[Service]
Type=oneshot
RemainAfterExit=yes
WorkingDirectory=/var/lib/apps/%i
ExecStart=/usr/bin/docker compose up -d --remove-orphans
ExecStop=/usr/bin/docker compose stop
TimeoutStartSec=15min

[Install]
WantedBy=multi-user.target
`
