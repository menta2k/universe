package biz

import (
	"slices"
	"strings"
	"testing"
)

func TestValidCloudImageVersion(t *testing.T) {
	for v, want := range map[string]bool{
		"20261211": true, "20250220.1": true, "20250220.12": true,
		"": false, "2026-12-11": false, "../x": false, "2026121": false, "202612111": false,
		"20261211.": false, "20261211\n": false, "20261211.1.2": false, "release-20261211": false,
	} {
		if got := ValidCloudImageVersion(v); got != want {
			t.Errorf("ValidCloudImageVersion(%q) = %v", v, got)
		}
	}
}

func TestCompareCloudImageVersions(t *testing.T) {
	got := []string{"20250220.10", "20261211", "20250220", "20250220.2", "20240423"}
	slices.SortFunc(got, CompareCloudImageVersions)
	want := []string{"20240423", "20250220", "20250220.2", "20250220.10", "20261211"}
	if !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestCheckDataMount(t *testing.T) {
	for _, ok := range []string{"/data", "/srv/db", "/mnt/data", "/opt/app", "/pgdata", "/srv/a/b-c_1.d"} {
		if err := CheckDataMount(ok); err != nil {
			t.Errorf("CheckDataMount(%q) = %v", ok, err)
		}
	}
	const system, absolute = "is a system folder", "must be an absolute path"
	for p, want := range map[string]string{
		"/": absolute, "": absolute, "data": absolute, "/data/": absolute, "//data": absolute,
		"/data/../etc": absolute, "/data/./x": absolute, "/.hidden": absolute, "/my data": absolute,
		"/data\n/etc": absolute, "/data%i": absolute, "/data;id": absolute, "/data\\040x": absolute,
		"/" + strings.Repeat("a", 200): absolute,
		"/var":                         system, "/var/lib/db": system, "/etc/x": system, "/home/x": system, "/usr": system,
		"/boot": system, "/root": system, "/run/x": system, "/tmp": system, "/lib64": system,
		"/srv": system, "/mnt": system, "/opt": system, "/opt/netbootd": system, "/opt/netbootd/x": system, "/snap/x": system,
	} {
		if err := CheckDataMount(p); err == nil || err.Error() != want {
			t.Errorf("CheckDataMount(%q) = %v, want %q", p, err, want)
		}
	}
}

func TestOSFamilyCloud(t *testing.T) {
	if f, err := ParseOSFamily("ubuntu_cloud"); err != nil || f != OSUbuntuCloud {
		t.Errorf("parse = %q, %v", f, err)
	}
	if err := ValidateRelease(OSUbuntuCloud, "noble"); err != nil {
		t.Error(err)
	}
	if err := ValidateRelease(OSUbuntuCloud, "jammy"); err == nil || err.Error() != "must be noble" {
		t.Errorf("jammy: %v", err)
	}
}

// A family that a branch does not know must never get the Ubuntu installer's
// behaviour (T013).
func TestFamiliesDoNotFallBackToUbuntu(t *testing.T) {
	cloud := &Artifact{OSFamily: OSUbuntuCloud, Release: "noble", Version: "20261211"}
	key, ok := cloud.key()
	if !ok || key != (ArtifactKey{OSFamily: OSUbuntuCloud, Release: "noble", Version: "20261211"}) {
		t.Errorf("key = %+v, %v", key, ok)
	}
	if got := key.BootPath(); got != "" {
		t.Errorf("cloud image boot path = %q: it would collide with Ubuntu's", got)
	}
	for fam, want := range map[OSFamily]bool{"": false, OSUbuntu: false, OSFlatcar: true, OSUbuntuCloud: true} {
		if fam.VerifiesFirstBoot() != want || fam.HasDataDisk() != want {
			t.Errorf("%q: verifies=%v dataDisk=%v, want %v", fam, fam.VerifiesFirstBoot(), fam.HasDataDisk(), want)
		}
	}
	m := &Machine{DataDisk: "/dev/disk/by-id/a"}
	for fam, want := range map[OSFamily]bool{OSUbuntu: false, OSFlatcar: true, OSUbuntuCloud: true} {
		p := &Profile{OSFamily: fam, DataDiskEnabled: true, InstallDisk: "/dev/disk/by-id/a"}
		if err := checkDataDisk(p, m); (err != nil) != want {
			t.Errorf("%s: same disk accepted = %v", fam, err == nil)
		}
	}
	if err := (&ProfileUsecase{}).checkRender(&Profile{OSFamily: "other"}); err == nil {
		t.Error("unknown family rendered")
	}
	if req := requiredChecks(&Profile{OSFamily: "other"}, m); !slices.Contains(req, "unsupported_os_family") {
		t.Errorf("unknown family can pass verification with %v", req)
	}
}
