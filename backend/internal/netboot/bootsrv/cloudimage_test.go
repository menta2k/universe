package bootsrv

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
)

const (
	testImageVersion = "20261211"
	testSupportID    = "abc123def456"
	testImageSHA     = "998917f30f02a11770923b651ee0b8526b54096b375981b4b3d1fbf232e59b60"
	testSupportSHA   = "1111111111111111111111111111111111111111111111111111111111111111"
)

func cloudDecision() *biz.BootDecision {
	return &biz.BootDecision{
		Machine: &biz.Machine{ID: "m1", MAC: testMAC, Name: "ci1",
			InstallNetwork: biz.InstallNetwork{Address: "10.0.0.10/24", Gateway: "10.0.0.1"}},
		Session: &biz.Session{ID: "s1", MachineID: "m1", State: biz.SessionActive},
		Profile: &biz.Profile{ID: "p1", OSFamily: biz.OSUbuntuCloud, Release: "noble", InstallDisk: "/dev/sda",
			SSHAuthorizedKeys: []string{"ssh-ed25519 AAAA k"}},
	}
}

// newCloudHarness arms a cloud-image session with a ready image, a support set
// and a complete Flatcar stable live system, all stored.
func newCloudHarness(t *testing.T) *harness {
	t.Helper()
	hs := newHarness(t, cloudDecision())
	hs.arts.addFlatcarSet(t, "stable", "4757.2.5")
	// disk.raw.zst file, looked up by key (version).
	diskPath := writeTempFile(t, "disk.raw.zst", "ZSTDDISKBYTES")
	hs.arts.byName["disk-"+testImageVersion] = &biz.Artifact{
		ID: "disk-" + testImageVersion, Kind: biz.ArtifactCloudImage, OSFamily: biz.OSUbuntuCloud,
		Release: "noble", Version: testImageVersion, Filename: "disk.raw.zst", Path: diskPath,
		SizeBytes: 13, SHA256: testImageSHA, UpdatedAt: time.Unix(1700000000, 0),
	}
	// support tar, looked up by filename.
	supName := biz.SupportSetName(testSupportID)
	supPath := writeTempFile(t, supName, "SUPPORTTAR")
	sup := &biz.Artifact{
		ID: supName, Kind: biz.ArtifactSupportPackages, OSFamily: biz.OSUbuntuCloud, Release: "noble",
		Version: testSupportID, Filename: supName, Path: supPath, SizeBytes: 10, SHA256: testSupportSHA,
		UpdatedAt: time.Unix(1700000000, 0),
	}
	hs.arts.byName[supName] = sup
	hs.cloud.ready = map[string][]string{"noble": {testImageVersion}}
	hs.cloud.images = map[string]*biz.CloudImage{testImageVersion: {Release: "noble", Version: testImageVersion, DiskBytes: 8 << 30}}
	hs.cloud.support = sup
	return hs
}

func writeTempFile(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCloudImageIPXE(t *testing.T) {
	hs := newCloudHarness(t)
	rec := hs.do(http.MethodGet, "/boot/ipxe/"+testMAC, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	// Boots the Flatcar live kernel with an ignition config url.
	for _, want := range []string{"#!ipxe", "/boot/file/flatcar-4757.2.5/kernel", "ignition.config.url=", "/boot/ignition/"} {
		if !strings.Contains(body, want) {
			t.Errorf("ipxe script missing %q:\n%s", want, body)
		}
	}
	// The versions were pinned on the session.
	if len(hs.boot.cloudBoot) != 1 || !strings.Contains(hs.boot.cloudBoot[0], testImageVersion+":"+testSupportID+":4757.2.5") {
		t.Errorf("boot files not pinned on session: %v", hs.boot.cloudBoot)
	}
	if hs.events.find(biz.PhaseIPXEScript, biz.OutcomeOK) == nil {
		t.Error("ipxe_script ok not recorded")
	}
}

func TestCloudImageIPXEMissingFiles(t *testing.T) {
	cases := []struct {
		name   string
		mut    func(*harness)
		expect string
	}{
		{"no image", func(hs *harness) { hs.cloud.ready = nil }, "cloud_image"},
		{"no support", func(hs *harness) { hs.cloud.support = nil }, "support_packages"},
		{"no live system", func(hs *harness) {
			for k, a := range hs.arts.byName {
				if a.OSFamily == biz.OSFlatcar {
					delete(hs.arts.byName, k)
				}
			}
		}, "live_system"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hs := newCloudHarness(t)
			c.mut(hs)
			rec := hs.do(http.MethodGet, "/boot/ipxe/"+testMAC, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "missing boot files ("+c.expect+")") {
				t.Errorf("body = %q, want missing %s", rec.Body.String(), c.expect)
			}
			if len(hs.boot.cloudBoot) != 0 {
				t.Error("no versions should be pinned when boot files are missing")
			}
		})
	}
}

func TestCloudImageIgnition(t *testing.T) {
	hs := newCloudHarness(t)
	tok, _ := hs.tokens.Issue(t.Context(), SeedPayload{
		SessionID: "s1", MachineID: "m1", OSFamily: string(biz.OSUbuntuCloud), Purpose: PurposeInstall,
		ImageVersion: testImageVersion, SupportID: testSupportID, LiveVersion: "4757.2.5",
	})
	rec := hs.do(http.MethodGet, "/boot/ignition/"+tok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d\n%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"netbootd-install.service", "install.sh", testImageSHA} {
		if !strings.Contains(body, want) {
			t.Errorf("ignition missing %q", want)
		}
	}
	if hs.boot.marks != 1 {
		t.Errorf("install clock marks = %d, want 1", hs.boot.marks)
	}
}

// A Flatcar token must not resolve the cloud route, nor a cloud token the
// Flatcar render; and a non-install token is forbidden.
func TestCloudImageIgnitionTokenRules(t *testing.T) {
	hs := newCloudHarness(t)
	verify, _ := hs.tokens.Issue(t.Context(), SeedPayload{
		SessionID: "s1", MachineID: "m1", OSFamily: string(biz.OSUbuntuCloud), Purpose: PurposeVerify})
	if rec := hs.do(http.MethodGet, "/boot/ignition/"+verify, nil); rec.Code != http.StatusForbidden {
		t.Errorf("verify token: status = %d, want 403", rec.Code)
	}
	if rec := hs.do(http.MethodGet, "/boot/ignition/deadbeefdeadbeefdeadbeef", nil); rec.Code != http.StatusForbidden {
		t.Errorf("unknown token: status = %d, want 403", rec.Code)
	}
}

// A render error (missing stored image) sends nothing but a 500.
func TestCloudImageIgnitionRenderErrorSendsNothing(t *testing.T) {
	hs := newCloudHarness(t)
	delete(hs.arts.byName, "disk-"+testImageVersion)
	tok, _ := hs.tokens.Issue(t.Context(), SeedPayload{
		SessionID: "s1", MachineID: "m1", OSFamily: string(biz.OSUbuntuCloud), Purpose: PurposeInstall,
		ImageVersion: testImageVersion, SupportID: testSupportID, LiveVersion: "4757.2.5",
	})
	rec := hs.do(http.MethodGet, "/boot/ignition/"+tok, nil)
	if rec.Code != http.StatusInternalServerError || rec.Body.Len() != 0 {
		t.Errorf("status = %d, body = %q; want 500 and empty", rec.Code, rec.Body.String())
	}
}

func TestCloudImageFileRoutes(t *testing.T) {
	hs := newCloudHarness(t)

	// disk.raw.zst: GET, HEAD and a Range request.
	if rec := hs.do(http.MethodGet, "/boot/cloud-image/"+testImageVersion+"/disk.raw.zst", nil); rec.Code != http.StatusOK {
		t.Errorf("disk GET status = %d", rec.Code)
	}
	if rec := hs.do(http.MethodHead, "/boot/cloud-image/"+testImageVersion+"/disk.raw.zst", nil); rec.Code != http.StatusOK {
		t.Errorf("disk HEAD status = %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/boot/cloud-image/"+testImageVersion+"/disk.raw.zst", nil)
	req.Header.Set("Range", "bytes=0-3")
	rec := hs.serve(req)
	if rec.Code != http.StatusPartialContent {
		t.Errorf("disk Range status = %d, want 206", rec.Code)
	}

	// support tar.
	if rec := hs.do(http.MethodGet, "/boot/cloud-image/support/"+testSupportID+".tar", nil); rec.Code != http.StatusOK {
		t.Errorf("support GET status = %d", rec.Code)
	}

	// Bad names: a bad version, a non-disk file, a bad support id.
	for _, bad := range []string{
		"/boot/cloud-image/2026-12-11/disk.raw.zst",
		"/boot/cloud-image/" + testImageVersion + "/other.bin",
		"/boot/cloud-image/support/..%2fetc.tar",
		"/boot/cloud-image/support/notanid!.tar",
	} {
		if rec := hs.do(http.MethodGet, bad, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", bad, rec.Code)
		}
	}
}
