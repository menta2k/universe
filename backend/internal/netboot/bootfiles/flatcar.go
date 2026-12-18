package bootfiles

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
)

// Fetch states reported to callers (contracts/admin-api.md).
const (
	StateAccepted       = "accepted"
	StateAlreadyPresent = "already_present"
	StateInProgress     = "in_progress"
	StateFetched        = "fetched"
)

const (
	defaultFlatcarBase = "https://{channel}.release.flatcar-linux.net/amd64-usr"
	maxRedirects       = 5
	maxVersionTxt      = 64 << 10
	maxSignature       = 1 << 20
	maxPayload         = 4 << 30
	backgroundTimeout  = 30 * time.Minute
)

// flatcarPayloads are the verified upstream files, in download order.
var flatcarPayloads = []biz.ArtifactKind{biz.ArtifactKernel, biz.ArtifactInitrd, biz.ArtifactFlatcarImage}

// FlatcarStore is the artifact store view the fetcher needs.
type FlatcarStore interface {
	Save(ctx context.Context, meta *biz.Artifact, content io.Reader) (*biz.Artifact, error)
	FlatcarVersionComplete(ctx context.Context, version string) (bool, error)
}

// SignatureVerifier checks a detached OpenPGP signature.
type SignatureVerifier interface {
	Verify(data io.ReadSeeker, sig io.Reader) error
}

// FlatcarFetchConfig configures the fetcher.
type FlatcarFetchConfig struct {
	// BaseURL is the per-channel release base; "{channel}" is substituted.
	// It must be HTTPS and an amd64-usr tree (FR-021).
	BaseURL string
	// TempDir holds downloads until all signatures verify (default: OS temp).
	TempDir string
	// Client overrides the HTTP client (tests); redirects stay HTTPS-only.
	Client *http.Client
	// Updates, when set, also mirrors each version's update payload (003).
	Updates *UpdatePayloadConfig
}

// FlatcarFetcher downloads, verifies and stores a Flatcar release set
// (research R2/R3): kernel, initrd and install image, each checked against
// its detached signature before anything is stored.
type FlatcarFetcher struct {
	httpFetch
	store    FlatcarStore
	verifier SignatureVerifier
	events   *biz.EventRecorder
	base     string
	tmp      string
	log      *slog.Logger
	updates  *UpdatePayloadConfig

	mu       sync.Mutex
	inflight map[string]bool // per-version single flight
}

// NewFlatcarFetcher validates cfg and returns a fetcher.
func NewFlatcarFetcher(store FlatcarStore, verifier SignatureVerifier, events *biz.EventRecorder,
	cfg FlatcarFetchConfig, log *slog.Logger,
) (*FlatcarFetcher, error) {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = defaultFlatcarBase
	}
	if !strings.HasPrefix(base, "https://") {
		return nil, fmt.Errorf("flatcar base_url must be https: %q", base)
	}
	if !strings.HasSuffix(base, "/amd64-usr") {
		return nil, fmt.Errorf("flatcar base_url must point at an amd64-usr tree: %q", base)
	}
	if cfg.Updates != nil {
		u := *cfg.Updates
		if err := u.validate(); err != nil {
			return nil, err
		}
		cfg.Updates = &u
	}
	return &FlatcarFetcher{
		httpFetch: newHTTPFetch(cfg.Client), store: store, verifier: verifier, events: events, base: base,
		tmp: cfg.TempDir, log: log, inflight: map[string]bool{}, updates: cfg.Updates,
	}, nil
}

func httpsOnlyRedirects(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refusing redirect to non-https %s", req.URL.Redacted())
	}
	return nil
}

func (f *FlatcarFetcher) channelBase(channel string) string {
	return strings.ReplaceAll(f.base, "{channel}", channel)
}

// ResolveVersion maps "" to the channel's current version, or confirms a
// pinned version exists upstream.
func (f *FlatcarFetcher) ResolveVersion(ctx context.Context, channel, version string) (string, error) {
	if !biz.ValidFlatcarChannel(channel) {
		return "", fmt.Errorf("invalid flatcar channel %q", channel)
	}
	dir := "current"
	if version != "" {
		if !biz.ValidFlatcarVersion(version) {
			return "", fmt.Errorf("invalid flatcar version %q", version)
		}
		dir = version
	}
	body, err := f.get(ctx, f.channelBase(channel)+"/"+dir+"/version.txt", maxVersionTxt)
	if err != nil {
		return "", err
	}
	got := parseFlatcarVersion(body)
	if !biz.ValidFlatcarVersion(got) || (version != "" && got != version) {
		return "", fmt.Errorf("%w: unexpected version.txt for %s/%s", biz.ErrUpstreamUnavailable, channel, dir)
	}
	return got, nil
}

func parseFlatcarVersion(versionTxt []byte) string {
	sc := bufio.NewScanner(bytes.NewReader(versionTxt))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "FLATCAR_VERSION="); ok {
			return v
		}
	}
	return ""
}

// Ensure fetches the set unless it is stored or being fetched; it blocks.
func (f *FlatcarFetcher) Ensure(ctx context.Context, channel, version, triggeredBy string) (string, string, error) {
	resolved, state, err := f.prepare(ctx, channel, version)
	if err != nil || state != "" {
		return resolved, state, err
	}
	defer f.release(resolved)
	if err := f.download(ctx, channel, resolved, triggeredBy); err != nil {
		return resolved, "", err
	}
	return resolved, StateFetched, nil
}

// Start resolves the version now and fetches in the background (detached
// from ctx, bounded by a 30-minute timeout).
func (f *FlatcarFetcher) Start(ctx context.Context, channel, version, triggeredBy string) (string, string, error) {
	resolved, state, err := f.prepare(ctx, channel, version)
	if err != nil || state != "" {
		return resolved, state, err
	}
	go func() {
		defer f.release(resolved)
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), backgroundTimeout)
		defer cancel()
		if err := f.download(bg, channel, resolved, triggeredBy); err != nil {
			f.log.Error("flatcar fetch failed", "channel", channel, "version", resolved, "err", err)
		}
	}()
	return resolved, StateAccepted, nil
}

// prepare resolves the version and claims it; a non-empty state means there
// is nothing to do (already stored or in flight).
func (f *FlatcarFetcher) prepare(ctx context.Context, channel, version string) (string, string, error) {
	resolved, err := f.ResolveVersion(ctx, channel, version)
	if err != nil {
		return "", "", err
	}
	ok, err := f.store.FlatcarVersionComplete(ctx, resolved)
	if err != nil {
		return "", "", err
	}
	if ok && !f.updateMissing(ctx, resolved) {
		return resolved, StateAlreadyPresent, nil
	}
	if !f.claim(resolved) {
		return resolved, StateInProgress, nil
	}
	return resolved, "", nil
}

func (f *FlatcarFetcher) claim(version string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.inflight[version] {
		return false
	}
	f.inflight[version] = true
	return true
}

func (f *FlatcarFetcher) release(version string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.inflight, version)
}

func (f *FlatcarFetcher) inFlight(version string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.inflight[version]
}

// download fetches and stores whatever version still lacks: the verified
// install set, then (when enabled) the update payload.
func (f *FlatcarFetcher) download(ctx context.Context, channel, version, by string) error {
	dir, err := os.MkdirTemp(f.tmp, "flatcar-"+version+"-")
	if err != nil {
		return fmt.Errorf("flatcar temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	complete, err := f.store.FlatcarVersionComplete(ctx, version)
	if err != nil {
		return err
	}
	if !complete {
		if err := f.downloadSet(ctx, dir, channel, version, by); err != nil {
			return err
		}
	}
	if f.updateMissing(ctx, version) {
		return f.fetchUpdatePayload(ctx, dir, channel, version, by)
	}
	return nil
}

// downloadSet fetches and verifies every payload, then stores the set.
// Nothing is stored unless all signatures verify.
func (f *FlatcarFetcher) downloadSet(ctx context.Context, dir, channel, version, by string) error {
	base := f.channelBase(channel) + "/" + version + "/"
	var imageSig []byte
	for _, kind := range flatcarPayloads {
		name := biz.FlatcarUpstreamName(kind)
		sig, err := f.fetchVerified(ctx, base+name, filepath.Join(dir, name))
		f.recordVerify(ctx, channel, version, name, by, err)
		if err != nil {
			return err
		}
		if kind == biz.ArtifactFlatcarImage {
			imageSig = sig
		}
	}
	return f.storeSet(ctx, dir, channel, version, by, imageSig)
}

// fetchVerified downloads url to path and its .sig, and verifies them.
func (f *FlatcarFetcher) fetchVerified(ctx context.Context, url, path string) ([]byte, error) {
	if err := f.getToFile(ctx, url, path); err != nil {
		return nil, err
	}
	sig, err := f.get(ctx, url+".sig", maxSignature)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	if err := f.verifier.Verify(file, bytes.NewReader(sig)); err != nil {
		return nil, fmt.Errorf("%s: %w: %v", filepath.Base(path), biz.ErrSignatureInvalid, err)
	}
	return sig, nil
}

func (f *FlatcarFetcher) storeSet(ctx context.Context, dir, channel, version, by string, imageSig []byte) error {
	meta := func(kind biz.ArtifactKind) *biz.Artifact {
		return &biz.Artifact{
			Kind: kind, OSFamily: biz.OSFlatcar, Release: channel, Version: version, UploadedBy: by,
			Filename: biz.FlatcarStoredName(version, biz.FlatcarUpstreamName(kind)),
		}
	}
	for _, kind := range flatcarPayloads {
		file, err := os.Open(filepath.Join(dir, biz.FlatcarUpstreamName(kind)))
		if err != nil {
			return err
		}
		_, err = f.store.Save(ctx, meta(kind), file)
		_ = file.Close()
		if err != nil {
			return fmt.Errorf("store flatcar %s: %w", kind, err)
		}
	}
	if _, err := f.store.Save(ctx, meta(biz.ArtifactSignature), bytes.NewReader(imageSig)); err != nil {
		return fmt.Errorf("store flatcar image signature: %w", err)
	}
	f.log.Info("flatcar boot files stored", "channel", channel, "version", version, "by", by)
	return nil
}

func (f *FlatcarFetcher) recordVerify(ctx context.Context, channel, version, file, by string, err error) {
	if f.events == nil {
		return
	}
	detail := map[string]any{"os_family": string(biz.OSFlatcar), "channel": channel,
		"version": version, "file": file, "triggered_by": by}
	outcome := biz.OutcomeOK
	if err != nil {
		outcome, detail["error"] = biz.OutcomeError, err.Error()
	}
	f.events.Record(ctx, biz.Event{Phase: biz.PhaseMediaVerify, Outcome: outcome, Detail: detail})
}

// httpFetch issues capped HTTPS downloads; redirects stay HTTPS-only.
type httpFetch struct{ client *http.Client }

func newHTTPFetch(base *http.Client) httpFetch {
	client := &http.Client{Timeout: backgroundTimeout}
	if base != nil {
		c := *base
		client = &c
	}
	client.CheckRedirect = httpsOnlyRedirects
	return httpFetch{client: client}
}

// open issues a GET; any transport failure or non-200 is upstream-unavailable.
func (f httpFetch) open(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", biz.ErrUpstreamUnavailable, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%w: GET %s: HTTP %d", biz.ErrUpstreamUnavailable, req.URL.Redacted(), resp.StatusCode)
	}
	return resp.Body, nil
}

func (f httpFetch) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	body, err := f.open(ctx, url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	b, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", biz.ErrUpstreamUnavailable, err)
	}
	if int64(len(b)) > limit {
		return nil, errors.New("upstream response too large: " + url)
	}
	return b, nil
}

func (f *FlatcarFetcher) getToFile(ctx context.Context, url, path string) error {
	body, err := f.open(ctx, url)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(body, maxPayload+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%w: download %s: %v", biz.ErrUpstreamUnavailable, url, err)
	}
	if n > maxPayload {
		return errors.New("upstream file too large: " + url)
	}
	return nil
}
