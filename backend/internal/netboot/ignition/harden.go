package ignition

import (
	"strings"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/shellkit"
)

const (
	sshdConfigPath = "/etc/ssh/sshd_config"
	nftRulesPath   = "/var/lib/nftables/rules-save"
)

// sshdConfig replaces Flatcar's sshd_config (a symlink into /usr, which
// Ignition overwrites with a regular file): public-key only, no root login
// (constitution IV, research R11).
func sshdConfig() string {
	return strings.Join([]string{
		"# Managed by netbootd: public-key authentication only, no root login.",
		"PasswordAuthentication no",
		"KbdInteractiveAuthentication no",
		"AuthenticationMethods publickey",
		"PermitRootLogin no",
		"UsePAM yes",
		"Subsystem sftp internal-sftp",
		"ClientAliveInterval 180",
		"",
	}, "\n")
}

// nftRuleset validates the profile's firewall_allow entries and renders the
// shared host firewall (shellkit.NFTRuleset). The ruleset itself now lives in
// shellkit so every OS family produces the same bytes (SC-005).
func nftRuleset(allow []string) (string, error) {
	if err := biz.ParseFirewallAllow(allow); err != nil {
		return "", err
	}
	return shellkit.NFTRuleset(allow), nil
}

// hardening returns the always-on hardening fragment of the target config.
func hardening(allow []string) ([]file, []unit, error) {
	rules, err := nftRuleset(allow)
	if err != nil {
		return nil, nil, err
	}
	sshd := newFile(sshdConfigPath, 0o600, sshdConfig())
	sshd.Overwrite = ptr(true)
	files := []file{sshd, newFile(nftRulesPath, 0o600, rules)}
	return files, []unit{{Name: "nftables.service", Enabled: ptr(true)}}, nil
}
