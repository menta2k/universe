package bootsrv

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/autoinstall"
)

const (
	testBase = "http://boot:8082"
	testMAC  = "52:54:00:fc:00:01"
)

type harness struct {
	srv    *Server
	h      http.Handler
	boot   *fakeBoot
	tokens *fakeTokens
	arts   fakeArtifacts
	cloud  *fakeCloud
	events *eventLog
	prober *fakeProber
}

func flatcarDecision() *biz.BootDecision {
	return &biz.BootDecision{
		Machine: &biz.Machine{ID: "m1", MAC: testMAC, Name: "fc1",
			InstallNetwork: biz.InstallNetwork{Address: "10.0.0.10/24", Gateway: "10.0.0.1"}},
		Session: &biz.Session{ID: "s1", MachineID: "m1", State: biz.SessionActive},
		Profile: &biz.Profile{ID: "p1", OSFamily: biz.OSFlatcar, Release: "stable",
			SSHAuthorizedKeys: []string{"ssh-ed25519 AAAA k"}},
	}
}

func newHarness(t *testing.T, dec *biz.BootDecision) *harness {
	t.Helper()
	hs := &harness{
		boot: &fakeBoot{dec: dec}, tokens: newFakeTokens(),
		arts: fakeArtifacts{byName: map[string]*biz.Artifact{}}, cloud: &fakeCloud{},
		events: &eventLog{}, prober: &fakeProber{ok: true},
	}
	hs.srv = NewServer(testBase, hs.boot, hs.arts, hs.cloud, hs.tokens, staticCreds{},
		biz.NewEventRecorder(hs.events, hs.events, testLog()), testLog(), BootOptions{
			NFSRoot: true, NFSServerIP: "10.0.0.1", ServeISO: true,
			FlatcarInstallTimeout: 90 * time.Minute, VerifyTimeout: 30 * time.Minute, Prober: hs.prober,
		})
	hs.h = hs.srv.Handler()
	return hs
}

type staticCreds struct{}

func (staticCreds) MintOneTime() (string, error) { return "$6$fixed$hash", nil }

func (hs *harness) do(method, path string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	rec := httptest.NewRecorder()
	hs.h.ServeHTTP(rec, req)
	return rec
}

func (hs *harness) installToken(t *testing.T) string {
	t.Helper()
	tok, _ := hs.tokens.Issue(t.Context(), SeedPayload{SessionID: "s1", MachineID: "m1",
		OSFamily: string(biz.OSFlatcar), FlatcarVersion: "4757.2.5", Purpose: PurposeInstall})
	return tok
}

func TestFlatcarIPXEResolvesNewestInChannel(t *testing.T) {
	hs := newHarness(t, flatcarDecision())
	hs.arts.addFlatcarSet(t, "stable", "4000.0.0")
	hs.arts.addFlatcarSet(t, "stable", "4757.2.5")
	hs.arts.addFlatcarSet(t, "beta", "4800.0.0")
	rec := hs.do("GET", "/boot/ipxe/"+testMAC, nil)
	tok := "tok00000000000000000000000000001"
	want := "#!ipxe\n" +
		"kernel " + testBase + "/boot/file/flatcar-4757.2.5/kernel initrd=initrd flatcar.first_boot=1 " +
		"ignition.config.url=" + testBase + "/boot/ignition/" + tok + " ifname=boot:" + testMAC + " ip=boot:dhcp console=tty0 console=ttyS0\n" +
		"initrd " + testBase + "/boot/file/flatcar-4757.2.5/initrd\nboot\n"
	if rec.Body.String() != want {
		t.Fatalf("script =\n%s\nwant\n%s", rec.Body.String(), want)
	}
	if p := hs.tokens.get(tok).p; p.FlatcarVersion != "4757.2.5" || p.OSFamily != "flatcar" {
		t.Errorf("payload = %+v", p)
	}
}

func TestFlatcarIPXEPinnedMatchesByVersionAlone(t *testing.T) {
	dec := flatcarDecision()
	dec.Profile.FlatcarVersion = "4800.0.0" // fetched under beta, profile is stable
	hs := newHarness(t, dec)
	hs.arts.addFlatcarSet(t, "beta", "4800.0.0")
	if body := hs.do("GET", "/boot/ipxe/"+testMAC, nil).Body.String(); !strings.Contains(body, "flatcar-4800.0.0/kernel") {
		t.Fatalf("script = %s", body)
	}
}

func TestFlatcarIPXEMissingFiles(t *testing.T) {
	hs := newHarness(t, flatcarDecision())
	body := hs.do("GET", "/boot/ipxe/"+testMAC, nil).Body.String()
	if body != "#!ipxe\necho netbootd: missing Flatcar boot files (stable)\nsleep 30\nexit\n" {
		t.Fatalf("script = %q", body)
	}
	ev := hs.events.find(biz.PhaseIPXEScript, biz.OutcomeError)
	if ev == nil || ev.Detail["reason"] != "missing_boot_files" {
		t.Errorf("event = %+v", ev)
	}
}

func TestIgnitionEndpoint(t *testing.T) {
	hs := newHarness(t, flatcarDecision())
	tok := hs.installToken(t)
	rec := hs.do("GET", "/boot/ignition/"+tok, nil)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/vnd.coreos.ignition+json" {
		t.Fatalf("status=%d ct=%s body=%s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	var cfg struct{ Ignition struct{ Version string } }
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil || cfg.Ignition.Version != "3.4.0" {
		t.Fatalf("ignition = %+v err=%v", cfg, err)
	}
	inst := hs.tokens.get(tok)
	if inst.ttl != 90*time.Minute || hs.boot.marks != 1 {
		t.Errorf("ttl=%s marks=%d", inst.ttl, hs.boot.marks)
	}
	vt := inst.p.VerifyToken
	if v := hs.tokens.get(vt); v == nil || v.p.Purpose != PurposeVerify || v.ttl != 120*time.Minute {
		t.Fatalf("verify token = %+v", v)
	}
	// A retry reuses the verify token and still marks (the repo keeps the
	// first install_started_at).
	hs.do("GET", "/boot/ignition/"+tok, nil)
	if got := hs.tokens.get(tok).p.VerifyToken; got != vt || len(hs.tokens.m) != 2 {
		t.Errorf("verify token reissued: %s vs %s (%d tokens)", got, vt, len(hs.tokens.m))
	}
}

func TestIgnitionDenials(t *testing.T) {
	hs := newHarness(t, flatcarDecision())
	if rec := hs.do("GET", "/boot/ignition/nope", nil); rec.Code != 403 {
		t.Errorf("bad token: %d", rec.Code)
	}
	ubuntu, _ := hs.tokens.Issue(t.Context(), SeedPayload{SessionID: "s1", MachineID: "m1"})
	if rec := hs.do("GET", "/boot/ignition/"+ubuntu, nil); rec.Code != 404 {
		t.Errorf("ubuntu token on ignition: %d", rec.Code)
	}
	fc := hs.installToken(t)
	if rec := hs.do("GET", "/boot/seed/"+fc+"/user-data", nil); rec.Code != 404 {
		t.Errorf("flatcar token on seed: %d", rec.Code)
	}
	hs.boot.dec.Machine.Name = "Bad_Name" // render fails
	rec := hs.do("GET", "/boot/ignition/"+fc, nil)
	if rec.Code != 500 || rec.Body.Len() != 0 {
		t.Errorf("render error: status=%d body=%q", rec.Code, rec.Body.String())
	}
	if hs.boot.marks != 0 {
		t.Error("a failed render must not start the install clock")
	}
}

func TestFlatcarMirror(t *testing.T) {
	hs := newHarness(t, flatcarDecision())
	hs.arts.addFlatcarSet(t, "stable", "4757.2.5")
	img := "/boot/flatcar/4757.2.5/flatcar_production_image.bin.bz2"
	rec := hs.do("HEAD", img, nil)
	if rec.Code != 200 || rec.Header().Get("Content-Length") == "" {
		t.Fatalf("HEAD: %d %v", rec.Code, rec.Header())
	}
	req := httptest.NewRequest("GET", img, nil)
	req.Header.Set("Range", "bytes=0-3")
	r := httptest.NewRecorder()
	hs.h.ServeHTTP(r, req)
	if r.Code != http.StatusPartialContent || r.Body.String() != "cont" {
		t.Errorf("range: %d %q", r.Code, r.Body.String())
	}
	if rec := hs.do("GET", img+".sig", nil); rec.Code != 200 {
		t.Errorf("sig: %d", rec.Code)
	}
	for _, p := range []string{
		"/boot/flatcar/4757.2.5/flatcar_production_pxe.vmlinuz",
		"/boot/flatcar/4757.2.5/..%2f..%2fetc%2fpasswd",
		"/boot/flatcar/current/flatcar_production_image.bin.bz2",
		"/boot/flatcar/9.9.9/flatcar_production_image.bin.bz2",
	} {
		if rec := hs.do("GET", p, nil); rec.Code != 404 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
}

func TestFlatcarBootFileKey(t *testing.T) {
	hs := newHarness(t, flatcarDecision())
	hs.arts.addFlatcarSet(t, "stable", "4757.2.5")
	if rec := hs.do("GET", "/boot/file/flatcar-4757.2.5/kernel", nil); rec.Code != 200 || rec.Header().Get("Content-Length") == "" {
		t.Errorf("kernel: %d", rec.Code)
	}
	if rec := hs.do("GET", "/boot/file/flatcar-bogus/kernel", nil); rec.Code != 404 {
		t.Errorf("bad key: %d", rec.Code)
	}
}

func TestUbuntuIPXEUnchanged(t *testing.T) {
	dec := &biz.BootDecision{
		Machine: &biz.Machine{ID: "m1", MAC: testMAC, Name: "u1"},
		Session: &biz.Session{ID: "s1", MachineID: "m1", State: biz.SessionActive},
		Profile: &biz.Profile{ID: "p1", OSFamily: biz.OSUbuntu, Release: "noble", UbuntuRelease: biz.ReleaseNoble},
	}
	hs := newHarness(t, dec)
	hs.srv.opts.NFSRoot, hs.srv.opts.ServeISO = false, false
	body := hs.do("GET", "/boot/ipxe/"+testMAC, nil).Body.String()
	tok := "tok00000000000000000000000000001"
	cmdline, err := autoinstall.Cmdline(autoinstall.Input{Machine: dec.Machine, Profile: dec.Profile,
		Session: dec.Session, BootURL: testBase, SeedToken: tok, OneTimePasswordHash: "$6$fixed$hash"})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("#!ipxe\nkernel %s/boot/file/noble/kernel initrd=initrd %s\ninitrd %s/boot/file/noble/initrd\nboot\n",
		testBase, cmdline, testBase)
	if body != want {
		t.Errorf("ubuntu script changed:\n%s\nwant\n%s", body, want)
	}
}
