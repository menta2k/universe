package cloudimage

import (
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/netboot/shellkit"
)

// placedByPath indexes a []placed for lookups.
func placedByPath(t *testing.T, ps []placed) map[string]placed {
	t.Helper()
	m := make(map[string]placed, len(ps))
	for _, p := range ps {
		if _, dup := m[p.Path]; dup {
			t.Fatalf("duplicate placed path %q", p.Path)
		}
		m[p.Path] = p
	}
	return m
}

func TestHardeningFirewallEqualsFlatcar(t *testing.T) {
	for _, allow := range [][]string{nil, {"tcp/80", "tcp/443"}, {"udp/51820", "tcp/8000-8100"}} {
		files, err := hardening(allow)
		if err != nil {
			t.Fatalf("hardening(%v): %v", allow, err)
		}
		nft := placedByPath(t, files)[nftConfPath]
		// The ruleset is exactly what every family shares (and what Flatcar
		// writes): same bytes for the same firewall_allow.
		if want := shellkit.NFTRuleset(allow); nft.Content != want {
			t.Errorf("nftables.conf for %v differs from the shared ruleset\n got: %q\nwant: %q", allow, nft.Content, want)
		}
	}
}

func TestHardeningModesAndContent(t *testing.T) {
	files, err := hardening([]string{"tcp/80"})
	if err != nil {
		t.Fatalf("hardening: %v", err)
	}
	by := placedByPath(t, files)

	// Modes from contracts §5: all four hardening files are 0644.
	for _, p := range []string{nftConfPath, sshdDropPath, aptConfPath, waitOnlineDropPath} {
		f, ok := by[p]
		if !ok {
			t.Fatalf("missing placed file %q", p)
		}
		if f.Mode != 0o644 {
			t.Errorf("%s mode = %#o, want 0644", p, f.Mode)
		}
	}

	ssh := by[sshdDropPath].Content
	for _, want := range []string{"PasswordAuthentication no", "KbdInteractiveAuthentication no", "PermitRootLogin no", "AuthenticationMethods publickey"} {
		if !strings.Contains(ssh, want) {
			t.Errorf("sshd drop-in missing %q; got:\n%s", want, ssh)
		}
	}
	if apt := by[aptConfPath].Content; !strings.Contains(apt, `Automatic-Reboot "false"`) {
		t.Errorf("apt conf missing the no-auto-reboot setting; got %q", apt)
	}
	if wo := by[waitOnlineDropPath].Content; !strings.Contains(wo, "--any") {
		t.Errorf("wait-online drop-in should relax to --any; got %q", wo)
	}
}

func TestHardeningRejectsBadFirewall(t *testing.T) {
	if _, err := hardening([]string{"tcp/0"}); err == nil {
		t.Fatal("expected error for an out-of-range port")
	}
}
