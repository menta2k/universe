package biz

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseOSFamily(t *testing.T) {
	cases := map[string]struct {
		want OSFamily
		ok   bool
	}{
		"":        {OSUbuntu, true},
		"ubuntu":  {OSUbuntu, true},
		"flatcar": {OSFlatcar, true},
		"debian":  {"", false},
		"Flatcar": {"", false},
	}
	for in, tc := range cases {
		got, err := ParseOSFamily(in)
		if tc.ok && (err != nil || got != tc.want) {
			t.Errorf("ParseOSFamily(%q) = %q, %v; want %q", in, got, err, tc.want)
		}
		if !tc.ok && err == nil {
			t.Errorf("ParseOSFamily(%q) accepted", in)
		}
	}
}

func TestValidateRelease(t *testing.T) {
	ok := []struct {
		fam OSFamily
		rel string
	}{{OSUbuntu, "jammy"}, {OSUbuntu, "noble"}, {OSFlatcar, "stable"}, {OSFlatcar, "beta"}, {OSFlatcar, "alpha"}}
	for _, c := range ok {
		if err := ValidateRelease(c.fam, c.rel); err != nil {
			t.Errorf("%s/%s: %v", c.fam, c.rel, err)
		}
	}
	bad := []struct {
		fam OSFamily
		rel string
	}{{OSUbuntu, "stable"}, {OSFlatcar, "noble"}, {OSFlatcar, ""}, {OSUbuntu, ""}, {"x", "noble"}}
	for _, c := range bad {
		if err := ValidateRelease(c.fam, c.rel); err == nil {
			t.Errorf("%s/%s accepted", c.fam, c.rel)
		}
	}
}

func TestValidFlatcarVersion(t *testing.T) {
	for _, v := range []string{"4757.2.5", "1.0.0", "3227.2.0"} {
		if !ValidFlatcarVersion(v) {
			t.Errorf("%q rejected", v)
		}
	}
	for _, v := range []string{"", "current", "4757.2", "4757.2.5.1", "v4757.2.5", "4757.2.5\n", "../1.2.3"} {
		if ValidFlatcarVersion(v) {
			t.Errorf("%q accepted", v)
		}
	}
}

func TestCompareFlatcarVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"4757.2.5", "4757.2.5", 0},
		{"4757.2.10", "4757.2.9", 1},
		{"999.9.9", "4757.0.0", -1},
		{"4757.3.0", "4757.2.99", 1},
	}
	for _, c := range cases {
		if got := CompareFlatcarVersions(c.a, c.b); got != c.want {
			t.Errorf("Compare(%s,%s)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestParseFirewallAllow(t *testing.T) {
	if err := ParseFirewallAllow([]string{"tcp/22", "udp/8472", "tcp/30000-32767", "tcp/65535"}); err != nil {
		t.Fatalf("valid rejected: %v", err)
	}
	for _, bad := range []string{"http/80", "tcp/0", "tcp/70000", "tcp/10-5", "tcp/", "tcp/22 ", "TCP/22", "tcp/1-2-3"} {
		err := ParseFirewallAllow([]string{"tcp/22", bad})
		if err == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		var fe *FirewallAllowError
		if !asFirewallErr(err, &fe) || fe.Index != 1 {
			t.Errorf("%q: want indexed error at 1, got %v", bad, err)
		}
	}
	many := make([]string, 65)
	for i := range many {
		many[i] = fmt.Sprintf("tcp/%d", 1000+i)
	}
	if err := ParseFirewallAllow(many); err == nil {
		t.Error("65 entries accepted")
	}
}

func TestValidInstallDisk(t *testing.T) {
	for _, d := range []string{"/dev/sda", "/dev/vda", "/dev/nvme0n1", "/dev/disk/by-path/pci-0000:00:1f.2-ata-1",
		"/dev/disk/by-id/wwn-0x5000c500a1b2c3d4", "/dev/disk/by-id/nvme-Samsung_SSD_970_EVO_1TB_S467NX0M+1"} {
		if !ValidInstallDisk(d) {
			t.Errorf("%q rejected", d)
		}
	}
	for _, d := range []string{"", "sda", "/dev/", "/dev/../etc/passwd", "/etc/sda", "/dev/sda;rm", "/dev/sd a",
		"/dev/" + strings.Repeat("a", 251)} {
		if ValidInstallDisk(d) {
			t.Errorf("%q accepted", d)
		}
	}
}
