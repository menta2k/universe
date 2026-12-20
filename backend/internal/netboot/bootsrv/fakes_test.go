package bootsrv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
)

func testLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeArtifacts implements ArtifactSource over an in-memory set of files.
type fakeArtifacts struct {
	byName map[string]*biz.Artifact
}

func (f fakeArtifacts) GetByKey(_ context.Context, key biz.ArtifactKey, kind biz.ArtifactKind) (*biz.Artifact, error) {
	for _, a := range f.byName {
		if a.Kind != kind || a.OSFamily != key.OSFamily {
			continue
		}
		if key.OSFamily == biz.OSFlatcar && a.Version == key.Version ||
			key.OSFamily == biz.OSUbuntu && a.Release == key.Release ||
			key.OSFamily == biz.OSUbuntuCloud && a.Version == key.Version {
			return a, nil
		}
	}
	return nil, biz.ErrEntityNotFound
}

func (f fakeArtifacts) GetByFilename(_ context.Context, name string) (*biz.Artifact, error) {
	if a, ok := f.byName[name]; ok {
		return a, nil
	}
	return nil, biz.ErrEntityNotFound
}

func (f fakeArtifacts) Open(_ context.Context, a *biz.Artifact) (io.ReadCloser, error) {
	return os.Open(a.Path)
}

func (f fakeArtifacts) FlatcarVersionComplete(ctx context.Context, version string) (bool, error) {
	for _, k := range biz.FlatcarArtifactKinds {
		if _, err := f.GetByKey(ctx, biz.ArtifactKey{OSFamily: biz.OSFlatcar, Version: version}, k); err != nil {
			return false, nil
		}
	}
	return true, nil
}

func (f fakeArtifacts) ListFlatcarVersions(ctx context.Context, channel string) ([]string, error) {
	seen := map[string]bool{}
	for _, a := range f.byName {
		if a.OSFamily == biz.OSFlatcar && a.Release == channel {
			if ok, _ := f.FlatcarVersionComplete(ctx, a.Version); ok {
				seen[a.Version] = true
			}
		}
	}
	var out []string
	for v := range seen {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return biz.CompareFlatcarVersions(out[i], out[j]) > 0 })
	return out, nil
}

// addFlatcarSet stores a complete fake Flatcar set for version/channel.
func (f fakeArtifacts) addFlatcarSet(t *testing.T, channel, version string) {
	t.Helper()
	dir := t.TempDir()
	for _, k := range biz.FlatcarArtifactKinds {
		name := biz.FlatcarStoredName(version, biz.FlatcarUpstreamName(k))
		path := filepath.Join(dir, name)
		body := []byte("content of " + name)
		if err := os.WriteFile(path, body, fs.FileMode(0o600)); err != nil {
			t.Fatal(err)
		}
		f.byName[name] = &biz.Artifact{
			ID: name, Kind: k, OSFamily: biz.OSFlatcar, Release: channel, Version: version,
			Filename: name, Path: path, SizeBytes: int64(len(body)), UpdatedAt: time.Unix(1700000000, 0),
		}
	}
}

// fakeTokens is an in-memory Tokens with observable TTLs.
type fakeTokens struct {
	mu sync.Mutex
	m  map[string]*fakeTok
	n  int
}

type fakeTok struct {
	p   SeedPayload
	ttl time.Duration
}

func newFakeTokens() *fakeTokens { return &fakeTokens{m: map[string]*fakeTok{}} }

func (f *fakeTokens) Issue(ctx context.Context, p SeedPayload) (string, error) {
	return f.IssueTTL(ctx, p, 30*time.Minute)
}

func (f *fakeTokens) IssueTTL(_ context.Context, p SeedPayload, ttl time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	tok := fmt.Sprintf("tok%029d", f.n)
	f.m[tok] = &fakeTok{p: p, ttl: ttl}
	return tok, nil
}

func (f *fakeTokens) Resolve(_ context.Context, tok string) (*SeedPayload, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.m[tok]
	if !ok {
		return nil, errors.New("not found")
	}
	cp := t.p
	return &cp, nil
}

func (f *fakeTokens) Extend(_ context.Context, tok string, ttl time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.m[tok]; ok {
		t.ttl = ttl
	}
	return nil
}

func (f *fakeTokens) Update(_ context.Context, tok string, p SeedPayload) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.m[tok]; ok {
		t.p = p
	}
	return nil
}

func (f *fakeTokens) Invalidate(_ context.Context, tok string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.m, tok)
	return nil
}

func (f *fakeTokens) get(tok string) *fakeTok {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.m[tok]
}

// fakeBoot implements BootUsecase (plus the session resolver).
type fakeBoot struct {
	dec         *biz.BootDecision
	marks       int
	reports     []string
	verifyCalls []verifyCall
	verifyErr   error
	lastReport  biz.InstallReport
	cloudBoot   []string
}

type verifyCall struct {
	session string
	checks  []biz.VerifyCheck
	probe   biz.ProbeResult
}

func (f *fakeBoot) BootInfo(_ context.Context, mac string) (*biz.BootDecision, error) {
	if f.dec == nil || f.dec.Machine.MAC != mac || f.dec.Session.State != biz.SessionActive {
		return nil, biz.ErrNoActiveSession
	}
	return f.dec, nil
}

func (f *fakeBoot) BootInfoBySession(_ context.Context, id string) (*biz.BootDecision, error) {
	if f.dec == nil || f.dec.Session.ID != id {
		return nil, biz.ErrEntityNotFound
	}
	return f.dec, nil
}

func (f *fakeBoot) ReportInstall(_ context.Context, id string, rep biz.InstallReport) error {
	status := rep.Status
	f.lastReport = rep
	f.reports = append(f.reports, id+":"+status)
	return nil
}

func (f *fakeBoot) MarkInstallStarted(context.Context, string) error {
	f.marks++
	return nil
}

func (f *fakeBoot) RecordCloudBootFiles(_ context.Context, id, image, support, live string) error {
	f.cloudBoot = append(f.cloudBoot, strings.Join([]string{id, image, support, live}, ":"))
	return nil
}

// fakeCloud resolves Ubuntu cloud-image boot files (004).
type fakeCloud struct {
	ready   map[string][]string      // release -> ready versions, newest first
	images  map[string]*biz.CloudImage
	support *biz.Artifact
	err     error
}

func (c *fakeCloud) ReadyCloudImages(_ context.Context, release string) ([]string, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.ready[release], nil
}

func (c *fakeCloud) GetCloudImage(_ context.Context, _, version string) (*biz.CloudImage, error) {
	if img, ok := c.images[version]; ok {
		return img, nil
	}
	return nil, biz.ErrEntityNotFound
}

func (c *fakeCloud) NewestSupportSet(_ context.Context) (*biz.Artifact, error) {
	if c.support == nil {
		return nil, biz.ErrEntityNotFound
	}
	return c.support, nil
}

func (f *fakeBoot) ReportVerify(_ context.Context, id string, checks []biz.VerifyCheck, probe biz.ProbeResult) error {
	f.verifyCalls = append(f.verifyCalls, verifyCall{id, checks, probe})
	return f.verifyErr
}

// eventLog captures recorded events.
type eventLog struct {
	mu     sync.Mutex
	events []biz.Event
}

func (e *eventLog) Store(_ context.Context, ev biz.Event) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, ev)
	return nil
}

func (e *eventLog) Publish(context.Context, biz.Event) error { return nil }

func (e *eventLog) find(phase biz.Phase, outcome biz.Outcome) *biz.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range e.events {
		if e.events[i].Phase == phase && e.events[i].Outcome == outcome {
			return &e.events[i]
		}
	}
	return nil
}

// fakeProber records probe targets.
type fakeProber struct {
	targets []string
	ok      bool
}

func (p *fakeProber) Probe(_ context.Context, addr string) biz.ProbeResult {
	p.targets = append(p.targets, addr)
	if !p.ok {
		return biz.ProbeResult{Target: addr, Error: "refused"}
	}
	return biz.ProbeResult{Target: addr, OK: true}
}
