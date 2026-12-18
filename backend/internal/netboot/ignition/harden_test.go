package ignition

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSHDConfigKeyOnly(t *testing.T) {
	cfg := sshdConfig()
	for _, want := range []string{
		"PasswordAuthentication no", "KbdInteractiveAuthentication no",
		"AuthenticationMethods publickey", "PermitRootLogin no",
	} {
		if !strings.Contains(cfg, want+"\n") {
			t.Errorf("sshd_config missing %q", want)
		}
	}
}

func TestNFTRuleset(t *testing.T) {
	rs, err := nftRuleset([]string{"tcp/6443", "udp/8472", "tcp/30000-32767"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"table inet netbootd", "policy drop;", `iif "lo" accept`,
		"ct state established,related accept", "meta l4proto { icmp, ipv6-icmp } accept",
		"tcp dport 22 accept", "tcp dport 6443 accept", "udp dport 8472 accept",
		"tcp dport 30000-32767 accept",
	} {
		if !strings.Contains(rs, want) {
			t.Errorf("ruleset missing %q:\n%s", want, rs)
		}
	}
	if strings.Contains(rs, "forward") {
		t.Error("ruleset must not touch forwarding (Docker)")
	}
	if _, err := nftRuleset([]string{"tcp/0"}); err == nil {
		t.Error("invalid firewall_allow accepted")
	}
	if nft, err := exec.LookPath("nft"); err == nil {
		p := filepath.Join(t.TempDir(), "rules")
		_ = os.WriteFile(p, []byte(rs), 0o600)
		if out, err := exec.Command(nft, "-c", "-f", p).CombinedOutput(); err != nil &&
			!strings.Contains(string(out), "Operation not permitted") {
			t.Errorf("nft -c: %v\n%s", err, out)
		}
	}
}

func TestHardeningFragment(t *testing.T) {
	files, units, err := hardening(nil)
	if err != nil {
		t.Fatal(err)
	}
	if fileBody(t, files, sshdConfigPath) == "" || fileBody(t, files, nftRulesPath) == "" {
		t.Fatal("missing hardening files")
	}
	if len(units) != 1 || units[0].Name != "nftables.service" || units[0].Enabled == nil || !*units[0].Enabled {
		t.Errorf("units = %+v", units)
	}
	for _, f := range files {
		if f.Path == sshdConfigPath && (f.Mode != 0o600 || f.Overwrite == nil || !*f.Overwrite) {
			t.Errorf("sshd_config mode/overwrite = %o/%v", f.Mode, f.Overwrite)
		}
	}
}
