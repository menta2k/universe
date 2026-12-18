package bootfiles

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/menta2k/universe/backend/internal/biz"
)

// Compose system extension mirror (003, research R6). Upstream publishes a
// SHA256SUMS listing but no signature: the listed hash is checked, pinned on
// first fetch, and every later fetch or upload must match the pin.
const (
	defaultComposeBase = "https://extensions.flatcar.org/extensions/docker-compose/"
	maxComposeImage    = 512 << 20
)

// ComposeImageName is the upstream (and stored) name of a Compose sysext.
func ComposeImageName(version string) string { return biz.ComposeImageName(version) }

// ComposeFetchConfig configures the Compose fetcher.
type ComposeFetchConfig struct {
	// BaseURL holds SHA256SUMS and the images (HTTPS).
	BaseURL string
	// TempDir holds downloads until they are verified.
	TempDir string
	// Client overrides the HTTP client (tests); redirects stay HTTPS-only.
	Client *http.Client
}

// ComposeFetcher downloads, verifies, pins and stores Compose sysext images.
type ComposeFetcher struct {
	httpFetch
	store  UpdateStore
	pins   PinStore
	events *biz.EventRecorder
	base   string
	tmp    string
	log    *slog.Logger

	mu       sync.Mutex
	inflight map[string]bool
}

// NewComposeFetcher validates cfg and returns a fetcher.
func NewComposeFetcher(store UpdateStore, pins PinStore, events *biz.EventRecorder,
	cfg ComposeFetchConfig, log *slog.Logger,
) (*ComposeFetcher, error) {
	base := cfg.BaseURL
	if base == "" {
		base = defaultComposeBase
	}
	if !strings.HasPrefix(base, "https://") {
		return nil, fmt.Errorf("compose base_url must be https: %q", base)
	}
	if store == nil || pins == nil {
		return nil, errors.New("compose fetcher needs a store and a pin repo")
	}
	return &ComposeFetcher{
		httpFetch: newHTTPFetch(cfg.Client), store: store, pins: pins, events: events,
		base: strings.TrimRight(base, "/") + "/", tmp: cfg.TempDir, log: log, inflight: map[string]bool{},
	}, nil
}

// Ensure fetches version unless it is stored or in flight; it blocks. It
// returns the pinned SHA-256 (hex) and the state.
func (c *ComposeFetcher) Ensure(ctx context.Context, version, triggeredBy string) (string, string, error) {
	want, state, err := c.prepare(ctx, version)
	if err != nil || state != "" {
		return want, state, err
	}
	defer c.release(version)
	if err := c.download(ctx, version, want, triggeredBy); err != nil {
		return want, "", err
	}
	return want, StateFetched, nil
}

// Start checks SHA256SUMS now (so an unavailable upstream or a pin
// conflict is reported to the caller) and downloads in the background.
func (c *ComposeFetcher) Start(ctx context.Context, version, triggeredBy string) (string, string, error) {
	want, state, err := c.prepare(ctx, version)
	if err != nil || state != "" {
		return want, state, err
	}
	go func() {
		defer c.release(version)
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), backgroundTimeout)
		defer cancel()
		if err := c.download(bg, version, want, triggeredBy); err != nil {
			c.log.Error("compose fetch failed", "version", version, "err", err)
		}
	}()
	return want, StateAccepted, nil
}

// prepare returns the expected hash and a non-empty state when there is
// nothing to do; otherwise it claims version.
func (c *ComposeFetcher) prepare(ctx context.Context, version string) (string, string, error) {
	if !biz.ValidComposeVersion(version) {
		return "", "", &biz.ValidationError{Fields: map[string]string{"version": "must be x.y.z"}}
	}
	pin, _ := c.pins.Get(ctx, biz.ArtifactComposeSysext, version)
	if art, err := c.store.GetByKindVersion(ctx, biz.ArtifactComposeSysext, version); err == nil &&
		pin != nil && art.SHA256 == pin.SHA256 {
		return pin.SHA256, StateAlreadyPresent, nil
	}
	sums, err := c.get(ctx, c.base+"SHA256SUMS", maxSumsFile)
	if err != nil {
		return "", "", err
	}
	want, err := lookupSHA256(sums, ComposeImageName(version))
	if err != nil {
		return "", "", err
	}
	if pin != nil && pin.SHA256 != want {
		return "", "", fmt.Errorf("compose %s: SHA256SUMS differs from the pinned hash: %w", version, biz.ErrPinMismatch)
	}
	if !c.claim(version) {
		return want, StateInProgress, nil
	}
	return want, "", nil
}

func (c *ComposeFetcher) claim(version string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inflight[version] {
		return false
	}
	c.inflight[version] = true
	return true
}

func (c *ComposeFetcher) release(version string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.inflight, version)
}

func (c *ComposeFetcher) inFlight(version string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inflight[version]
}

// download fetches the image, checks it against want, pins and stores it,
// and records a media_verify event with kind=compose_sysext.
func (c *ComposeFetcher) download(ctx context.Context, version, want, by string) error {
	err := c.fetchImage(ctx, version, want, by)
	if c.events != nil {
		detail := map[string]any{"kind": string(biz.ArtifactComposeSysext), "version": version,
			"file": ComposeImageName(version), "triggered_by": by}
		outcome := biz.OutcomeOK
		if err != nil {
			outcome, detail["error"] = biz.OutcomeError, err.Error()
		} else {
			detail["sha256"] = want
		}
		c.events.Record(ctx, biz.Event{Phase: biz.PhaseMediaVerify, Outcome: outcome, Detail: detail})
	}
	return err
}

func (c *ComposeFetcher) fetchImage(ctx context.Context, version, want, by string) error {
	dir, err := os.MkdirTemp(c.tmp, "compose-"+version+"-")
	if err != nil {
		return fmt.Errorf("compose temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	name := ComposeImageName(version)
	path := filepath.Join(dir, name)
	got, err := c.downloadHashed(ctx, c.base+name, path, maxComposeImage)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s: %w (does not match SHA256SUMS)", name, biz.ErrPinMismatch)
	}
	if _, err := c.pins.Pin(ctx, biz.MediaPin{Kind: biz.ArtifactComposeSysext, Version: version,
		SHA256: got, Source: biz.PinFetched, PinnedBy: by}); err != nil {
		return fmt.Errorf("compose %s: %w", version, err)
	}
	if _, err := storeFile(ctx, c.store, path, &biz.Artifact{Kind: biz.ArtifactComposeSysext,
		Version: version, Filename: name, SHA256: got, UploadedBy: by}); err != nil {
		return err
	}
	c.log.Info("compose sysext stored", "version", version, "sha256", got)
	return nil
}
