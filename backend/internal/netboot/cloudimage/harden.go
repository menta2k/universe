package cloudimage

import (
	"strings"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/shellkit"
)

// Paths and modes of the hardening files placed on the installed system
// (contracts §5). Ubuntu's nftables.service reads /etc/nftables.conf directly,
// so the firewall lives there rather than at Flatcar's rules-save path.
const (
	nftConfPath  = "/etc/nftables.conf"
	sshdDropPath = "/etc/ssh/sshd_config.d/10-netbootd.conf"
	aptConfPath  = "/etc/apt/apt.conf.d/52netbootd"
	// waitOnlineDropPath relaxes systemd-networkd-wait-online so a host with
	// one connected NIC among several does not boot with a failed unit
	// (004 T003 hardware finding).
	waitOnlineDropPath = "/etc/systemd/system/systemd-networkd-wait-online.service.d/10-netbootd.conf"
)

// sshdDropin keeps public-key authentication only and forbids root login
// (constitution IV, research R11). On Ubuntu this is a drop-in, so the base
// sshd_config keeps its other defaults.
func sshdDropin() string {
	return strings.Join([]string{
		"# Managed by netbootd: public-key authentication only, no root login.",
		"PasswordAuthentication no",
		"KbdInteractiveAuthentication no",
		"AuthenticationMethods publickey",
		"PermitRootLogin no",
		"",
	}, "\n")
}

// aptConf keeps automatic security updates enabled but never lets them reboot
// the host on their own (contracts §5, research R11).
func aptConf() string {
	return "// Managed by netbootd.\nUnattended-Upgrade::Automatic-Reboot \"false\";\n"
}

// waitOnlineDropin makes systemd-networkd-wait-online succeed once any link is
// online, instead of failing when a secondary NIC never comes up.
func waitOnlineDropin() string {
	return strings.Join([]string{
		"[Service]",
		"ExecStart=",
		"ExecStart=/usr/lib/systemd/systemd-networkd-wait-online --any",
		"",
	}, "\n")
}

// hardening returns the firewall, SSH, apt and wait-online files placed on the
// installed system. The firewall ruleset is exactly Flatcar's for the same
// firewall_allow (shellkit.NFTRuleset); only the path and mode differ.
func hardening(allow []string) ([]placed, error) {
	if err := biz.ParseFirewallAllow(allow); err != nil {
		return nil, err
	}
	return []placed{
		{Path: nftConfPath, Mode: 0o644, Content: shellkit.NFTRuleset(allow)},
		{Path: sshdDropPath, Mode: 0o644, Content: sshdDropin()},
		{Path: aptConfPath, Mode: 0o644, Content: aptConf()},
		{Path: waitOnlineDropPath, Mode: 0o644, Content: waitOnlineDropin()},
	}, nil
}
