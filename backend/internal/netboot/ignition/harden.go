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

// nftDropin repoints Flatcar's stock nftables.service at netbootd's ruleset.
// The shipped unit runs `nft 'flush ruleset; include "/etc/nftables/rules/main.nft"'`
// and is gated on that file, which netbootd never writes: the service's
// condition therefore fails and the host boots with no input firewall. It also
// flushes the whole ruleset, which would drop Docker's tables. This drop-in
// clears both directives and loads only /var/lib/nftables/rules-save, whose
// create-then-flush of `table inet netbootd` leaves other tables untouched.
const nftDropin = "[Unit]\n" +
	"ConditionPathExists=\n" +
	"ConditionPathExists=" + nftRulesPath + "\n" +
	"[Service]\n" +
	"ExecStart=\n" +
	"ExecStart=/usr/sbin/nft -f " + nftRulesPath + "\n" +
	"ExecReload=\n" +
	"ExecReload=/usr/sbin/nft -f " + nftRulesPath + "\n"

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
	nft := unit{
		Name:    "nftables.service",
		Enabled: ptr(true),
		Dropins: []dropin{{Name: "10-netbootd.conf", Contents: nftDropin}},
	}
	return files, []unit{nft}, nil
}
