package biz

import "testing"

func TestValidWindowStart(t *testing.T) {
	for s, want := range map[string]bool{
		"Thu 04:00": true, "04:00": true, "sun 23:59": true, "MON 00:00": true,
		"Thu 4:00": false, "25:00": false, "Thux 04:00": false, "": false,
		"04:00\nX=1": false, "Thu  04:00": false, "Thu 04:60": false,
	} {
		if got := ValidWindowStart(s); got != want {
			t.Errorf("ValidWindowStart(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestValidWindowLength(t *testing.T) {
	for s, ok := range map[string]bool{
		"30m": true, "1h30m": true, "168h": true, "2h": true,
		"29m": false, "168h1s": false, "": false, "1d": false, "-1h": false,
	} {
		if err := ValidWindowLength(s); (err == nil) != ok {
			t.Errorf("ValidWindowLength(%q) err = %v, want ok=%v", s, err, ok)
		}
	}
}

func TestValidStackNames(t *testing.T) {
	for s, want := range map[string]bool{
		"web": true, "db_1": true, "a": true, "0x": true, "a-b": true,
		"": false, "Web": false, "-a": false, "a/b": false, "../x": false, "a b": false,
		"a234567890123456789012345678901234567890123456789012345678901234": false,
	} {
		if got := ValidStackName(s); got != want {
			t.Errorf("ValidStackName(%q) = %v, want %v", s, got, want)
		}
	}
	if errs := ValidateStacks([]string{"web", "Bad", "web"}); errs["compose_stacks[1]"] == "" ||
		errs["compose_stacks[2]"] != "duplicate" || len(errs) != 2 {
		t.Errorf("ValidateStacks = %v", errs)
	}
	many := make([]string, 33)
	for i := range many {
		many[i] = "s" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	if errs := ValidateStacks(many); errs["compose_stacks"] == "" {
		t.Errorf("33 stacks accepted: %v", errs)
	}
}

func TestValidDataDiskPath(t *testing.T) {
	for s, want := range map[string]bool{
		"/dev/disk/by-id/virtio-DATA0": true, "/dev/disk/by-id/nvme-Samsung_SSD_970_S4EWNX0M:1": true,
		"/dev/sdb": false, "/dev/disk/by-id/../sda": false, "/dev/disk/by-id/": false,
		"/dev/disk/by-id/a b": false, "": false, "/dev/disk/by-id/x/y": false,
	} {
		if got := ValidDataDiskPath(s); got != want {
			t.Errorf("ValidDataDiskPath(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestLifecycleEnums(t *testing.T) {
	for s, want := range map[string]UpdateSource{"": UpdateDefault, "internal": UpdateInternal,
		"public": UpdatePublic, "disabled": UpdateDisabled} {
		if got, ok := ParseUpdateSource(s); !ok || got != want {
			t.Errorf("ParseUpdateSource(%q) = %q %v", s, got, ok)
		}
	}
	if _, ok := ParseUpdateSource("nebraska"); ok {
		t.Error("bad source accepted")
	}
	if r, ok := ParseRebootStrategy(""); !ok || r != RebootAuto {
		t.Errorf("empty strategy = %q", r)
	}
	if _, ok := ParseRebootStrategy("etcd-lock"); ok {
		t.Error("etcd-lock accepted")
	}
	if f, ok := ParseDataFS(""); !ok || f != DataFSExt4 {
		t.Errorf("empty fs = %q", f)
	}
	if f, ok := ParseDataFS("xfs"); !ok || f != DataFSXFS {
		t.Errorf("xfs = %q", f)
	}
	if _, ok := ParseDataFS("btrfs"); ok {
		t.Error("btrfs accepted")
	}
}

func TestValidComposeVersionAndGroup(t *testing.T) {
	if !ValidComposeVersion("5.8.1") || ValidComposeVersion("v5.8.1") || ValidComposeVersion("") {
		t.Error("compose version validation")
	}
	for s, want := range map[string]bool{"stable": true, "my-group.1": true,
		"0a7c5e2c-6b1e-4f7e-9a0e-0d6f3c1b2a90": true, "": false, "-x": false, "a b": false, "a\n": false} {
		if got := ValidUpdateGroup(s); got != want {
			t.Errorf("ValidUpdateGroup(%q) = %v", s, got)
		}
	}
}

func TestResolveUpdateSource(t *testing.T) {
	cases := []struct {
		stored     UpdateSource
		configured bool
		want       UpdateSource
	}{
		{UpdateDefault, true, UpdateInternal},
		{UpdateDefault, false, UpdateDisabled},
		{UpdatePublic, false, UpdatePublic},
		{UpdateDisabled, true, UpdateDisabled},
		{UpdateInternal, true, UpdateInternal},
	}
	for _, c := range cases {
		if got := ResolveUpdateSource(c.stored, c.configured); got != c.want {
			t.Errorf("ResolveUpdateSource(%q,%v) = %q, want %q", c.stored, c.configured, got, c.want)
		}
	}
}

func TestResolvedWindowStart(t *testing.T) {
	p := &Profile{WindowStart: "Thu 04:00", WindowLength: "2h"}
	if got := ResolvedWindowStart(p, &Machine{}); got != "Thu 04:00" {
		t.Errorf("no override = %q", got)
	}
	if got := ResolvedWindowStart(p, &Machine{WindowStartOverride: "Fri 01:00"}); got != "Fri 01:00" {
		t.Errorf("override = %q", got)
	}
	if got := ResolvedWindowStart(&Profile{}, &Machine{WindowStartOverride: "Fri 01:00"}); got != "" {
		t.Errorf("override without profile window = %q", got)
	}
	if got := ResolvedWindowStart(p, nil); got != "Thu 04:00" {
		t.Errorf("nil machine = %q", got)
	}
}
