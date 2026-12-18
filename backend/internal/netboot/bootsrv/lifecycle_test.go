package bootsrv

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

// T029: the session's wipe flag travels in the install token and reaches
// the renderer; the data disk comes from the machine.
func TestFlatcarWipeFlagInToken(t *testing.T) {
	dec := flatcarDecision()
	dec.Session.DataWipeRequested = true
	dec.Machine.DataDisk = "/dev/disk/by-id/virtio-DATA0"
	dec.Profile.InstallDisk, dec.Profile.DataDiskEnabled = "/dev/disk/by-id/virtio-OS0", true
	hs := newHarness(t, dec)
	hs.arts.addFlatcarSet(t, "stable", "4757.2.5")
	hs.do("GET", "/boot/ipxe/"+testMAC, nil)
	tok := "tok00000000000000000000000000001"
	if p := hs.tokens.get(tok).p; !p.DataWipe {
		t.Fatalf("payload lacks DataWipe: %+v", p)
	}
	rec := hs.do("GET", "/boot/ignition/"+tok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("ignition = %d", rec.Code)
	}
	body, _ := url.PathUnescape(rec.Body.String())
	if !strings.Contains(body, "DATA_WIPE='1'") || !strings.Contains(body, "virtio-DATA0") {
		t.Error("install config lacks the wipe/data disk")
	}
}

// T060: a Compose profile without a pin is a render failure (500).
func TestFlatcarComposeWithoutPinFails(t *testing.T) {
	dec := flatcarDecision()
	dec.Profile.ComposeVersion = "5.8.1"
	hs, _, _ := composeHarness(t, "img")
	hs.boot.dec = dec
	hs.arts.addFlatcarSet(t, "stable", "4757.2.5")
	hs.do("GET", "/boot/ipxe/"+testMAC, nil)
	tok := "tok00000000000000000000000000001"
	if rec := hs.do("GET", "/boot/ignition/"+tok, nil); rec.Code != http.StatusOK {
		t.Fatalf("pinned compose = %d", rec.Code)
	}
	dec.Profile.ComposeVersion = "5.9.0"
	if rec := hs.do("GET", "/boot/ignition/"+tok, nil); rec.Code != http.StatusInternalServerError || rec.Body.Len() != 0 {
		t.Errorf("unpinned compose = %d %q", rec.Code, rec.Body.String())
	}
}

// T028: the preflight's reason and found reach the use case.
func TestReportCarriesPreflightReason(t *testing.T) {
	hs := newHarness(t, flatcarDecision())
	tok := hs.installToken(t)
	form := url.Values{"status": {"failed"}, "reason": {"data_disk_foreign"}, "found": {"xfs label=backup"}}
	req, _ := http.NewRequest(http.MethodPost, "/boot/report/"+tok, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if rec := hs.serve(req); rec.Code != http.StatusNoContent {
		t.Fatalf("report = %d", rec.Code)
	}
	if r := hs.boot.lastReport; r.Reason != "data_disk_foreign" || r.Found != "xfs label=backup" || r.Status != "failed" {
		t.Errorf("report = %+v", r)
	}
	_ = biz.InstallReport{}
}
