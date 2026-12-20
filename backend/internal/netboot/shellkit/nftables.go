package shellkit

import (
	"fmt"
	"strings"
)

// NFTRuleset renders the host firewall shared by every OS family: input
// defaults to drop and only lo, established traffic, ICMP, SSH and the given
// allow entries (already validated as tcp/PORT or udp/PORT[-PORT]) are
// accepted. There is deliberately no forward chain, so Docker's own chains
// (published container ports) keep working.
//
// The output is byte-for-byte what NB/ignition produced before this moved
// here (SC-005); callers validate allow with biz.ParseFirewallAllow first.
func NFTRuleset(allow []string) string {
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
	return b.String()
}
