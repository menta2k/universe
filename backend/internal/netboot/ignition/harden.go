package ignition

import (
	"fmt"
	"strings"

	"github.com/menta2k/universe/backend/internal/biz"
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

// nftRuleset renders the host firewall: input defaults to drop and only lo,
// established traffic, ICMP, SSH and the profile's firewall_allow entries are
// accepted. There is deliberately no forward chain, so Docker's own chains
// (published container ports) keep working.
func nftRuleset(allow []string) (string, error) {
	if err := biz.ParseFirewallAllow(allow); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("#!/usr/sbin/nft -f\n# Managed by netbootd.\n")
	// Create-then-flush makes reloads idempotent without touching other tables.
	b.WriteString("table inet netbootd\nflush table inet netbootd\n\n")
	b.WriteString("table inet netbootd {\n\tchain input {\n")
	b.WriteString("\t\ttype filter hook input priority filter; policy drop;\n")
	b.WriteString("\t\tiif \"lo\" accept\n")
	b.WriteString("\t\tct state established,related accept\n")
	b.WriteString("\t\tct state invalid drop\n")
	b.WriteString("\t\tmeta l4proto { icmp, ipv6-icmp } accept\n")
	b.WriteString("\t\ttcp dport 22 accept\n")
	for _, a := range allow {
		proto, ports, _ := strings.Cut(a, "/")
		fmt.Fprintf(&b, "\t\t%s dport %s accept\n", proto, ports)
	}
	b.WriteString("\t}\n}\n")
	return b.String(), nil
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
