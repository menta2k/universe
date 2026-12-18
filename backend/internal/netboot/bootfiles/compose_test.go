package bootfiles

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
)

const composeV = "5.8.1"

// composeUpstream serves SHA256SUMS and redirects image downloads to a
// second (asset) host, like extensions.flatcar.org -> GitHub.
type composeUpstream struct {
	mu       sync.Mutex
	sums     string
	image    string
	assetURL string // redirect target base; "" serves the image directly
	gate     chan struct{}
}

func (u *composeUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	sums, image, asset, gate := u.sums, u.image, u.assetURL, u.gate
	u.mu.Unlock()
	switch {
	case r.URL.Path == "/compose/SHA256SUMS":
		_, _ = io.WriteString(w, sums)
	case r.URL.Path == "/compose/"+ComposeImageName(composeV) && asset != "":
		http.Redirect(w, r, asset+"/asset/"+ComposeImageName(composeV), http.StatusFound)
	case strings.HasSuffix(r.URL.Path, "/"+ComposeImageName(composeV)):
		if gate != nil {
			<-gate
		}
		_, _ = io.WriteString(w, image)
	default:
		http.NotFound(w, r)
	}
}

type composeHarness struct {
	c      *ComposeFetcher
	up     *composeUpstream
	store  *diskStore
	pins   *memPins
	events *eventSink
}

func newComposeHarness(t *testing.T) *composeHarness {
	t.Helper()
	up := &composeUpstream{image: "sysext image"}
	up.sums = sha256Hex("other") + "  docker-compose-2.0.0-x86-64.raw\n" +
		sha256Hex(up.image) + "  " + ComposeImageName(composeV) + "\n"
	main := httptest.NewTLSServer(up)
	assets := httptest.NewTLSServer(up)
	t.Cleanup(main.Close)
	t.Cleanup(assets.Close)
	up.assetURL = assets.URL
	h := &composeHarness{up: up, store: &diskStore{dir: t.TempDir()}, pins: &memPins{}, events: &eventSink{}}
	log := testLog()
	c, err := NewComposeFetcher(h.store, h.pins, biz.NewEventRecorder(h.events, h.events, log),
		ComposeFetchConfig{BaseURL: main.URL + "/compose/", TempDir: t.TempDir(), Client: main.Client()}, log)
	if err != nil {
		t.Fatal(err)
	}
	h.c = c
	return h
}

func (h *composeHarness) stored() *biz.Artifact {
	a, _ := h.store.GetByKindVersion(context.Background(), biz.ArtifactComposeSysext, composeV)
	return a
}

func TestComposeFetchAndPin(t *testing.T) {
	h := newComposeHarness(t)
	ctx := context.Background()
	sum, state, err := h.c.Ensure(ctx, composeV, "operator-1")
	if err != nil || state != StateFetched || sum != sha256Hex("sysext image") {
		t.Fatalf("ensure = %q %q %v", sum, state, err)
	}
	a := h.stored()
	if a == nil || a.Filename != ComposeImageName(composeV) || a.SHA256 != sum {
		t.Fatalf("stored = %+v", a)
	}
	pin, err := h.pins.Get(ctx, biz.ArtifactComposeSysext, composeV)
	if err != nil || pin.SHA256 != sum || pin.Source != biz.PinFetched || pin.PinnedBy != "operator-1" {
		t.Fatalf("pin = %+v %v", pin, err)
	}
	if n := h.events.count(biz.OutcomeOK); n != 1 {
		t.Errorf("ok events = %d", n)
	}
	for _, ev := range h.events.events {
		if ev.Detail["kind"] != "compose_sysext" || ev.Detail["triggered_by"] != "operator-1" {
			t.Errorf("event = %+v", ev.Detail)
		}
	}
	if _, state, err := h.c.Ensure(ctx, composeV, "x"); err != nil || state != StateAlreadyPresent {
		t.Errorf("second = %q %v", state, err)
	}
}

func TestComposeRejectsBadImages(t *testing.T) {
	ctx := context.Background()
	t.Run("not matching SHA256SUMS", func(t *testing.T) {
		h := newComposeHarness(t)
		h.up.image = "tampered"
		if _, _, err := h.c.Ensure(ctx, composeV, "a"); !errors.Is(err, biz.ErrPinMismatch) {
			t.Fatalf("err = %v", err)
		}
		if h.stored() != nil || h.events.count(biz.OutcomeError) != 1 {
			t.Error("tampered image stored or not reported")
		}
	})
	t.Run("not listed", func(t *testing.T) {
		h := newComposeHarness(t)
		h.up.sums = sha256Hex("x") + "  docker-compose-9.9.9-x86-64.raw\n"
		if _, _, err := h.c.Ensure(ctx, composeV, "a"); !errors.Is(err, biz.ErrUpstreamUnavailable) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("pin mismatch on re-fetch", func(t *testing.T) {
		h := newComposeHarness(t)
		if _, err := h.pins.Pin(ctx, biz.MediaPin{Kind: biz.ArtifactComposeSysext, Version: composeV,
			SHA256: strings.Repeat("c", 64), Source: biz.PinUploaded}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := h.c.Start(ctx, composeV, "a"); !errors.Is(err, biz.ErrPinMismatch) {
			t.Fatalf("err = %v", err)
		}
		if h.stored() != nil {
			t.Error("stored despite the pin")
		}
	})
	t.Run("http redirect refused", func(t *testing.T) {
		h := newComposeHarness(t)
		h.up.assetURL = "http://127.0.0.1:1"
		if _, _, err := h.c.Ensure(ctx, composeV, "a"); !errors.Is(err, biz.ErrUpstreamUnavailable) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("bad version", func(t *testing.T) {
		h := newComposeHarness(t)
		var ve *biz.ValidationError
		if _, _, err := h.c.Ensure(ctx, "../5.8", "a"); !errors.As(err, &ve) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestComposeSizeCap(t *testing.T) {
	h := newComposeHarness(t)
	big := strings.Repeat("x", 64)
	h.up.image = big
	h.up.sums = sha256Hex(big) + "  " + ComposeImageName(composeV) + "\n"
	got, err := h.c.downloadHashed(context.Background(), h.c.base+ComposeImageName(composeV), t.TempDir()+"/img", 32)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("cap not enforced: %q %v", got, err)
	}
}

func TestComposeDeduplicatesAndStarts(t *testing.T) {
	h := newComposeHarness(t)
	h.up.gate = make(chan struct{})
	ctx := context.Background()
	if _, state, err := h.c.Start(ctx, composeV, "a"); err != nil || state != StateAccepted {
		t.Fatalf("start = %q %v", state, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !h.c.inFlight(composeV) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if _, state, err := h.c.Ensure(ctx, composeV, "b"); err != nil || state != StateInProgress {
		t.Errorf("concurrent = %q %v", state, err)
	}
	close(h.up.gate)
	for h.stored() == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if h.stored() == nil {
		t.Fatal("background fetch did not complete")
	}
}

func TestNewComposeFetcherValidation(t *testing.T) {
	if _, err := NewComposeFetcher(&diskStore{}, &memPins{}, nil, ComposeFetchConfig{BaseURL: "http://x/"}, testLog()); err == nil {
		t.Error("http base accepted")
	}
	if _, err := NewComposeFetcher(nil, nil, nil, ComposeFetchConfig{}, testLog()); err == nil {
		t.Error("nil store accepted")
	}
	c, err := NewComposeFetcher(&diskStore{}, &memPins{}, nil, ComposeFetchConfig{}, testLog())
	if err != nil || c.base != defaultComposeBase {
		t.Errorf("default base = %v %v", c, err)
	}
}
