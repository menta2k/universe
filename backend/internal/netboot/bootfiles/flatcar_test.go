package bootfiles

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"

	"github.com/menta2k/universe/backend/internal/biz"
)

const fakeVersion = "4459.2.4"

func testLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeRelease is a Flatcar release server for the stable channel.
type fakeRelease struct {
	mu       sync.Mutex
	files    map[string][]byte // path under /stable/amd64-usr/ -> body
	paths    []string
	gate     chan struct{} // when set, the image download blocks on it
	redirect string        // when set, current/version.txt redirects here
}

func newFakeRelease(t *testing.T, signer *testSigner) *fakeRelease {
	t.Helper()
	version := []byte("FLATCAR_BUILD=4459\nFLATCAR_VERSION=" + fakeVersion + "\nFLATCAR_VERSION_ID=" + fakeVersion + "\n")
	fr := &fakeRelease{files: map[string][]byte{
		"current/version.txt":        version,
		fakeVersion + "/version.txt": version,
	}}
	for _, name := range []string{"flatcar_production_pxe.vmlinuz", "flatcar_production_pxe_image.cpio.gz", "flatcar_production_image.bin.bz2"} {
		body := []byte("payload of " + name)
		fr.files[fakeVersion+"/"+name] = body
		fr.files[fakeVersion+"/"+name+".sig"] = signer.sign(t, body)
	}
	return fr
}

func (fr *fakeRelease) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fr.mu.Lock()
	fr.paths = append(fr.paths, r.URL.Path)
	gate, redirect := fr.gate, fr.redirect
	fr.mu.Unlock()
	rel, ok := strings.CutPrefix(r.URL.Path, "/stable/amd64-usr/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	if rel == "current/version.txt" && redirect != "" {
		http.Redirect(w, r, redirect, http.StatusFound)
		return
	}
	if gate != nil && strings.HasSuffix(rel, ".bin.bz2") {
		<-gate
	}
	fr.mu.Lock()
	body, ok := fr.files[rel]
	fr.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(body)
}

// fcStore is an in-memory FlatcarStore.
type fcStore struct {
	mu    sync.Mutex
	saved []*biz.Artifact
}

func (m *fcStore) Save(_ context.Context, a *biz.Artifact, r io.Reader) (*biz.Artifact, error) {
	if _, err := io.ReadAll(r); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *a
	m.saved = append(m.saved, &cp)
	return &cp, nil
}

func (m *fcStore) FlatcarVersionComplete(_ context.Context, v string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, a := range m.saved {
		if a.Version == v {
			n++
		}
	}
	return n == 4, nil
}

func (m *fcStore) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.saved)
}

type eventSink struct {
	mu     sync.Mutex
	events []biz.Event
}

func (e *eventSink) Store(_ context.Context, ev biz.Event) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, ev)
	return nil
}

func (e *eventSink) Publish(context.Context, biz.Event) error { return nil }

func (e *eventSink) count(outcome biz.Outcome) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, ev := range e.events {
		if ev.Phase == biz.PhaseMediaVerify && ev.Outcome == outcome {
			n++
		}
	}
	return n
}

type fetchHarness struct {
	f      *FlatcarFetcher
	fr     *fakeRelease
	srv    *httptest.Server
	store  *fcStore
	events *eventSink
}

func newFetchHarness(t *testing.T) *fetchHarness {
	t.Helper()
	signer := newTestSigner(t, "flatcar-test")
	fr := newFakeRelease(t, signer)
	srv := httptest.NewTLSServer(fr)
	t.Cleanup(srv.Close)
	h := &fetchHarness{fr: fr, srv: srv, store: &fcStore{}, events: &eventSink{}}
	log := testLog()
	f, err := NewFlatcarFetcher(h.store, NewVerifier(openpgp.EntityList{signer.entity}),
		biz.NewEventRecorder(h.events, h.events, log), FlatcarFetchConfig{
			BaseURL: srv.URL + "/{channel}/amd64-usr", TempDir: t.TempDir(), Client: srv.Client(),
		}, log)
	if err != nil {
		t.Fatal(err)
	}
	h.f = f
	return h
}

func TestFlatcarResolveVersion(t *testing.T) {
	h := newFetchHarness(t)
	ctx := context.Background()
	v, err := h.f.ResolveVersion(ctx, "stable", "")
	if err != nil || v != fakeVersion {
		t.Fatalf("current = %q, %v", v, err)
	}
	// A redirect to another HTTPS host is followed.
	other := httptest.NewTLSServer(h.fr)
	t.Cleanup(other.Close)
	h.fr.redirect = other.URL + "/stable/amd64-usr/" + fakeVersion + "/version.txt"
	if v, err := h.f.ResolveVersion(ctx, "stable", ""); err != nil || v != fakeVersion {
		t.Fatalf("redirected = %q, %v", v, err)
	}
	if _, err := h.f.ResolveVersion(ctx, "stable", "1.2.3"); !errors.Is(err, biz.ErrUpstreamUnavailable) {
		t.Errorf("missing pinned version: %v", err)
	}
	if _, err := h.f.ResolveVersion(ctx, "edge", ""); err == nil {
		t.Error("bad channel accepted")
	}
	if _, err := h.f.ResolveVersion(ctx, "stable", "../../x"); err == nil {
		t.Error("bad version accepted")
	}
}

func TestFlatcarRedirectLimitAndScheme(t *testing.T) {
	h := newFetchHarness(t)
	h.fr.redirect = "http://127.0.0.1:1/plain"
	if _, err := h.f.ResolveVersion(context.Background(), "stable", ""); !errors.Is(err, biz.ErrUpstreamUnavailable) {
		t.Errorf("redirect to http followed: %v", err)
	}
	h.fr.redirect = h.srv.URL + "/stable/amd64-usr/current/version.txt" // loops
	if _, err := h.f.ResolveVersion(context.Background(), "stable", ""); err == nil {
		t.Error("redirect loop not bounded")
	}
}

func TestFlatcarEnsureStoresVerifiedSet(t *testing.T) {
	h := newFetchHarness(t)
	ctx := context.Background()
	v, state, err := h.f.Ensure(ctx, "stable", "", "operator-1")
	if err != nil || v != fakeVersion || state != StateFetched {
		t.Fatalf("ensure = %q %q %v", v, state, err)
	}
	kinds := map[biz.ArtifactKind]bool{}
	for _, a := range h.store.saved {
		kinds[a.Kind] = true
		if a.OSFamily != biz.OSFlatcar || a.Release != "stable" || a.Version != fakeVersion || a.UploadedBy != "operator-1" {
			t.Errorf("artifact meta = %+v", a)
		}
		if a.Filename != biz.FlatcarStoredName(fakeVersion, biz.FlatcarUpstreamName(a.Kind)) {
			t.Errorf("filename = %s", a.Filename)
		}
	}
	if len(h.store.saved) != 4 || len(kinds) != 4 {
		t.Fatalf("saved %d artifacts (%v), want kernel, initrd, image, signature", len(h.store.saved), kinds)
	}
	for _, p := range h.fr.paths {
		if !strings.Contains(p, "/amd64-usr/") {
			t.Errorf("non-amd64 path requested: %s", p)
		}
	}
	if n := h.events.count(biz.OutcomeOK); n != 3 {
		t.Errorf("media_verify ok events = %d, want 3", n)
	}
	for _, ev := range h.events.events {
		if ev.Detail["triggered_by"] != "operator-1" {
			t.Errorf("event without triggered_by: %+v", ev)
		}
	}
	_, state, err = h.f.Ensure(ctx, "stable", fakeVersion, "startup")
	if err != nil || state != StateAlreadyPresent {
		t.Errorf("second ensure = %q %v", state, err)
	}
}

func TestFlatcarEnsureBadSignatureStoresNothing(t *testing.T) {
	h := newFetchHarness(t)
	h.fr.files[fakeVersion+"/flatcar_production_pxe_image.cpio.gz"] = []byte("tampered")
	_, _, err := h.f.Ensure(context.Background(), "stable", fakeVersion, "operator-1")
	if !errors.Is(err, biz.ErrSignatureInvalid) {
		t.Fatalf("err = %v", err)
	}
	if h.store.count() != 0 {
		t.Errorf("stored %d artifacts after a bad signature", h.store.count())
	}
	if h.events.count(biz.OutcomeError) != 1 {
		t.Errorf("media_verify error events = %d", h.events.count(biz.OutcomeError))
	}
}

func TestFlatcarEnsureDeduplicates(t *testing.T) {
	h := newFetchHarness(t)
	h.fr.gate = make(chan struct{})
	ctx := context.Background()
	done := make(chan error, 1)
	go func() { _, _, err := h.f.Ensure(ctx, "stable", fakeVersion, "a"); done <- err }()
	deadline := time.Now().Add(5 * time.Second)
	for !h.f.inFlight(fakeVersion) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	_, state, err := h.f.Ensure(ctx, "stable", fakeVersion, "b")
	if err != nil || state != StateInProgress {
		t.Errorf("concurrent ensure = %q %v", state, err)
	}
	if v, state, err := h.f.Start(ctx, "stable", fakeVersion, "c"); err != nil || state != StateInProgress || v != fakeVersion {
		t.Errorf("concurrent start = %q %q %v", v, state, err)
	}
	close(h.fr.gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if h.store.count() != 4 {
		t.Errorf("saved %d", h.store.count())
	}
}

func TestFlatcarStartRunsInBackground(t *testing.T) {
	h := newFetchHarness(t)
	v, state, err := h.f.Start(context.Background(), "stable", "", "operator-1")
	if err != nil || state != StateAccepted || v != fakeVersion {
		t.Fatalf("start = %q %q %v", v, state, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok, _ := h.store.FlatcarVersionComplete(context.Background(), fakeVersion); ok {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("background fetch did not complete")
}

func TestNewFlatcarFetcherRejectsNonAmd64OrPlainHTTP(t *testing.T) {
	for _, base := range []string{"https://x/{channel}/arm64-usr", "http://x/{channel}/amd64-usr"} {
		if _, err := NewFlatcarFetcher(&fcStore{}, nil, nil, FlatcarFetchConfig{BaseURL: base}, testLog()); err == nil {
			t.Errorf("%s accepted", base)
		}
	}
}
