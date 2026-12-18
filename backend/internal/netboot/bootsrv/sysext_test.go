package bootsrv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
)

// fakeCompose serves one pinned Compose image from a temp file.
type fakeCompose struct {
	pins map[string]string
	arts map[string]*biz.Artifact
}

func (f *fakeCompose) ComposePin(_ context.Context, v string) (string, error) {
	if p, ok := f.pins[v]; ok {
		return p, nil
	}
	return "", biz.ErrEntityNotFound
}

func (f *fakeCompose) ComposeImage(_ context.Context, v string) (*biz.Artifact, error) {
	if a, ok := f.arts[v]; ok {
		return a, nil
	}
	return nil, biz.ErrEntityNotFound
}

func (f *fakeCompose) Open(_ context.Context, a *biz.Artifact) (io.ReadCloser, error) {
	return os.Open(a.Path) // #nosec G304 -- test temp file
}

func composeHarness(t *testing.T, content string) (*harness, *fakeCompose, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "docker-compose-5.8.1-x86-64.raw")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	pin := hex.EncodeToString(sum[:])
	fc := &fakeCompose{pins: map[string]string{"5.8.1": pin}, arts: map[string]*biz.Artifact{
		"5.8.1": {Kind: biz.ArtifactComposeSysext, Version: "5.8.1", Filename: filepath.Base(path),
			Path: path, SHA256: pin, UpdatedAt: time.Unix(1700000000, 0)},
	}}
	hs := newHarness(t, flatcarDecision())
	hs.srv.opts.Compose = fc
	hs.h = hs.srv.Handler()
	return hs, fc, path
}

func TestSysextServesPinnedImage(t *testing.T) {
	hs, _, _ := composeHarness(t, "sysext-image-bytes")
	rec := hs.do(http.MethodGet, "/boot/sysext/compose/5.8.1", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "sysext-image-bytes" ||
		rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("GET = %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"))
	}
	req, _ := http.NewRequest(http.MethodGet, "/boot/sysext/compose/5.8.1", nil)
	req.Header.Set("Range", "bytes=0-5")
	rr := hs.serve(req)
	if rr.Code != http.StatusPartialContent || rr.Body.String() != "sysext" {
		t.Errorf("range = %d %q", rr.Code, rr.Body.String())
	}
	head := hs.do(http.MethodHead, "/boot/sysext/compose/5.8.1", nil)
	if head.Code != http.StatusOK || head.Header().Get("Content-Length") != "18" {
		t.Errorf("HEAD = %d len=%s", head.Code, head.Header().Get("Content-Length"))
	}
	if !hs.events.has(biz.PhaseFileServed, "compose_sysext") {
		t.Error("file_served not recorded")
	}
}

func TestSysextRefuses(t *testing.T) {
	hs, fc, path := composeHarness(t, "sysext-image-bytes")
	for _, p := range []string{"/boot/sysext/compose/9.9.9", "/boot/sysext/compose/latest",
		"/boot/sysext/compose/..%2F..%2Fetc%2Fpasswd"} {
		if rec := hs.do(http.MethodGet, p, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d", p, rec.Code)
		}
	}
	// The recorded hash no longer matches the pin.
	fc.arts["5.8.1"].SHA256 = strings.Repeat("0", 64)
	if rec := hs.do(http.MethodGet, "/boot/sysext/compose/5.8.1", nil); rec.Code != http.StatusNotFound {
		t.Errorf("pin mismatch = %d", rec.Code)
	}
	// Tampered on disk after it was stored.
	hs2, _, path2 := composeHarness(t, "sysext-image-bytes")
	if err := os.WriteFile(path2, []byte("tampered-image-xxx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := hs2.do(http.MethodGet, "/boot/sysext/compose/5.8.1", nil); rec.Code != http.StatusNotFound {
		t.Errorf("tampered = %d", rec.Code)
	}
	_ = path
	// Without a Compose source the route does not exist.
	plain := newHarness(t, flatcarDecision())
	if rec := plain.do(http.MethodGet, "/boot/sysext/compose/5.8.1", nil); rec.Code != http.StatusNotFound {
		t.Errorf("no source = %d", rec.Code)
	}
}

func (hs *harness) serve(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	hs.h.ServeHTTP(rec, req)
	return rec
}

func (e *eventLog) has(phase biz.Phase, kind string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ev := range e.events {
		if ev.Phase == phase && ev.Detail["kind"] == kind {
			return true
		}
	}
	return false
}

func (e *eventLog) count(phase biz.Phase, outcome biz.Outcome) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, ev := range e.events {
		if ev.Phase == phase && ev.Outcome == outcome {
			n++
		}
	}
	return n
}

// M3: the unauthenticated route must not let a host grow the events table:
// only full GETs are recorded, unknown versions record nothing, and a
// tampered file is reported once (and not re-hashed per request).
func TestSysextEventsBounded(t *testing.T) {
	hs, _, path := composeHarness(t, "sysext-image-bytes")
	for i := 0; i < 5; i++ {
		hs.do(http.MethodGet, "/boot/sysext/compose/9.9."+strconv.Itoa(i), nil)
	}
	hs.do(http.MethodGet, "/boot/sysext/compose/5.8.1", nil)
	req, _ := http.NewRequest(http.MethodGet, "/boot/sysext/compose/5.8.1", nil)
	req.Header.Set("Range", "bytes=0-5")
	hs.serve(req)
	hs.do(http.MethodHead, "/boot/sysext/compose/5.8.1", nil)
	if ok, bad := hs.events.count(biz.PhaseFileServed, biz.OutcomeOK), hs.events.count(biz.PhaseFileServed, biz.OutcomeError); ok != 1 || bad != 0 {
		t.Errorf("events ok=%d error=%d, want 1 and 0", ok, bad)
	}
	// Same size, new mtime: the verified-cache entry no longer applies.
	if err := os.WriteFile(path, []byte("tampered-image-xxx"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if rec := hs.do(http.MethodGet, "/boot/sysext/compose/5.8.1", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("tampered after verify = %d", rec.Code)
		}
	}
	if bad := hs.events.count(biz.PhaseFileServed, biz.OutcomeError); bad != 1 {
		t.Errorf("tamper events = %d, want 1", bad)
	}
}
