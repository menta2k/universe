package bootsrv

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

const okBody = `{"checks":[{"name":"ssh_listening","ok":true,"detail":""},{"name":"hostname","ok":true,"detail":"fc1"}]}`

func (hs *harness) verifyToken(t *testing.T) string {
	t.Helper()
	tok, _ := hs.tokens.Issue(t.Context(), SeedPayload{SessionID: "s1", MachineID: "m1", Purpose: PurposeVerify})
	return tok
}

func (hs *harness) postVerify(tok, body, remote string) int {
	req := httptest.NewRequest("POST", "/boot/verify/"+tok, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if remote != "" {
		req.RemoteAddr = remote
	}
	rec := httptest.NewRecorder()
	hs.h.ServeHTTP(rec, req)
	return rec.Code
}

func TestVerifyAccepted(t *testing.T) {
	hs := newHarness(t, flatcarDecision())
	tok := hs.verifyToken(t)
	if code := hs.postVerify(tok, okBody, ""); code != 204 {
		t.Fatalf("status = %d", code)
	}
	c := hs.boot.verifyCalls
	if len(c) != 1 || c[0].session != "s1" || len(c[0].checks) != 2 || !c[0].probe.OK {
		t.Fatalf("calls = %+v", c)
	}
	if hs.prober.targets[0] != "10.0.0.10:22" {
		t.Errorf("probe target = %s, want the production address", hs.prober.targets[0])
	}
	if hs.tokens.get(tok) != nil {
		t.Error("verify token not burned")
	}
}

func TestVerifyProbesSourceIPWithoutProdNet(t *testing.T) {
	dec := flatcarDecision()
	dec.Machine.InstallNetwork = biz.InstallNetwork{}
	hs := newHarness(t, dec)
	hs.postVerify(hs.verifyToken(t), okBody, "192.0.2.9:40000")
	if len(hs.prober.targets) != 1 || hs.prober.targets[0] != "192.0.2.9:22" {
		t.Errorf("targets = %v", hs.prober.targets)
	}
}

func TestVerifyDenials(t *testing.T) {
	hs := newHarness(t, flatcarDecision())
	if code := hs.postVerify(hs.installToken(t), okBody, ""); code != 403 {
		t.Errorf("install token: %d", code)
	}
	if code := hs.postVerify("tok-unknown-0000000000", okBody, ""); code != 403 {
		t.Errorf("unknown token: %d", code)
	}
	vt := hs.verifyToken(t)
	if code := hs.postVerify(vt, "{not json", ""); code != 400 {
		t.Errorf("malformed: %d", code)
	}
	if n := len(hs.boot.verifyCalls); n != 1 || hs.boot.verifyCalls[0].checks != nil {
		t.Errorf("malformed report must fail the session via ReportVerify(nil): %+v", hs.boot.verifyCalls)
	}
	big := `{"checks":[{"name":"x","ok":true,"detail":"` + strings.Repeat("a", 17<<10) + `"}]}`
	if code := hs.postVerify(hs.verifyToken(t), big, ""); code != 400 {
		t.Errorf("oversized: %d", code)
	}
}

func TestVerifyConflictKeepsToken(t *testing.T) {
	hs := newHarness(t, flatcarDecision())
	hs.boot.verifyErr = biz.ErrSessionNotVerifying
	tok := hs.verifyToken(t)
	if code := hs.postVerify(tok, okBody, ""); code != 409 {
		t.Fatalf("status = %d", code)
	}
	if hs.tokens.get(tok) == nil {
		t.Error("token burned on 409")
	}
}

func TestReportCapsLogTail(t *testing.T) {
	hs := newHarness(t, flatcarDecision())
	tok := hs.installToken(t)
	body := "status=failed&log_tail=" + strings.Repeat("a", 70<<10) + "END"
	req := httptest.NewRequest("POST", "/boot/report/"+tok, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	hs.h.ServeHTTP(rec, req)
	if rec.Code != 204 || len(hs.boot.reports) != 1 {
		t.Fatalf("status = %d reports = %v", rec.Code, len(hs.boot.reports))
	}
}
