package bootfiles

import (
	"context"
	"crypto/sha1" // #nosec G505 -- expected Nebraska values
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"

	"github.com/menta2k/universe/backend/internal/biz"
)

const fakeUpdateBody = "omaha update payload bytes"

// diskStore saves artifacts as real files so publishing can link them.
type diskStore struct {
	fcStore
	dir string
}

func (d *diskStore) Save(_ context.Context, a *biz.Artifact, r io.Reader) (*biz.Artifact, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	if a.SHA256 != "" && a.SHA256 != hex.EncodeToString(sum[:]) {
		return nil, biz.ErrPinMismatch
	}
	cp := *a
	cp.Path = filepath.Join(d.dir, a.Filename)
	if err := os.WriteFile(cp.Path, b, 0o600); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.saved = append(d.saved, &cp)
	return &cp, nil
}

func (d *diskStore) FlatcarVersionComplete(_ context.Context, v string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, a := range d.saved {
		if a.Version == v && a.Kind != biz.ArtifactFlatcarUpdate {
			n++
		}
	}
	return n == 4, nil
}

func (d *diskStore) GetByKindVersion(_ context.Context, k biz.ArtifactKind, v string) (*biz.Artifact, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, a := range d.saved {
		if a.Kind == k && a.Version == v {
			return a, nil
		}
	}
	return nil, biz.ErrEntityNotFound
}

// memPins is an insert-only in-memory pin repo.
type memPins struct {
	mu   sync.Mutex
	pins map[string]biz.MediaPin
}

func (m *memPins) Get(_ context.Context, k biz.ArtifactKind, v string) (*biz.MediaPin, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.pins[string(k)+"/"+v]; ok {
		return &p, nil
	}
	return nil, biz.ErrEntityNotFound
}

func (m *memPins) Pin(_ context.Context, p biz.MediaPin) (*biz.MediaPin, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pins == nil {
		m.pins = map[string]biz.MediaPin{}
	}
	key := string(p.Kind) + "/" + p.Version
	if old, ok := m.pins[key]; ok {
		if old.SHA256 != p.SHA256 {
			return nil, biz.ErrPinMismatch
		}
		return &old, nil
	}
	m.pins[key] = p
	return &p, nil
}

// updateServer serves /stable/amd64-usr/... (the release) and
// /update/amd64-usr/<v>/flatcar_production_update.gz(.sha256).
type updateServer struct {
	release *fakeRelease
	mu      sync.Mutex
	body    string
	sum     string
}

func (u *updateServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rel, ok := strings.CutPrefix(r.URL.Path, "/update/amd64-usr/"+fakeVersion+"/")
	if !ok {
		u.release.ServeHTTP(w, r)
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	switch rel {
	case updatePayloadName:
		_, _ = io.WriteString(w, u.body)
	case updatePayloadName + ".sha256":
		_, _ = io.WriteString(w, u.sum+"  "+updatePayloadName+"\n")
	default:
		http.NotFound(w, r)
	}
}

func (u *updateServer) set(body string, listed string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.body, u.sum = body, listed
}

type updateHarness struct {
	f      *FlatcarFetcher
	us     *updateServer
	store  *diskStore
	pins   *memPins
	events *eventSink
	pkgDir string
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func newUpdateHarness(t *testing.T, pkgDir string) *updateHarness {
	t.Helper()
	signer := newTestSigner(t, "flatcar-test")
	us := &updateServer{release: newFakeRelease(t, signer)}
	us.set(fakeUpdateBody, sha256Hex(fakeUpdateBody))
	srv := httptest.NewTLSServer(us)
	t.Cleanup(srv.Close)
	h := &updateHarness{us: us, store: &diskStore{dir: t.TempDir()}, pins: &memPins{}, events: &eventSink{}, pkgDir: pkgDir}
	log := testLog()
	f, err := NewFlatcarFetcher(h.store, NewVerifier(openpgp.EntityList{signer.entity}),
		biz.NewEventRecorder(h.events, h.events, log), FlatcarFetchConfig{
			BaseURL: srv.URL + "/{channel}/amd64-usr", TempDir: t.TempDir(), Client: srv.Client(),
			Updates: &UpdatePayloadConfig{BaseURL: srv.URL + "/update/amd64-usr", PackageDir: pkgDir,
				Store: h.store, Pins: h.pins},
		}, log)
	if err != nil {
		t.Fatal(err)
	}
	h.f = f
	return h
}

func (h *updateHarness) updateEvents(outcome biz.Outcome) []biz.Event {
	h.events.mu.Lock()
	defer h.events.mu.Unlock()
	var out []biz.Event
	for _, ev := range h.events.events {
		if ev.Detail["kind"] == string(biz.ArtifactFlatcarUpdate) && ev.Outcome == outcome {
			out = append(out, ev)
		}
	}
	return out
}

func TestUpdatePayloadFetchedPinnedPublished(t *testing.T) {
	pkg := t.TempDir()
	h := newUpdateHarness(t, pkg)
	if _, state, err := h.f.Ensure(context.Background(), "stable", fakeVersion, "operator-1"); err != nil || state != StateFetched {
		t.Fatalf("ensure = %q %v", state, err)
	}
	art, err := h.store.GetByKindVersion(context.Background(), biz.ArtifactFlatcarUpdate, fakeVersion)
	if err != nil || art.Filename != biz.FlatcarStoredName(fakeVersion, updatePayloadName) || art.Release != "stable" {
		t.Fatalf("update artifact = %+v, %v", art, err)
	}
	pin, err := h.pins.Get(context.Background(), biz.ArtifactFlatcarUpdate, fakeVersion)
	if err != nil || pin.SHA256 != sha256Hex(fakeUpdateBody) || pin.Source != biz.PinFetched || pin.PinnedBy != "operator-1" {
		t.Fatalf("pin = %+v, %v", pin, err)
	}
	// Published: a hard link with the same content, plus the .json.
	gz := filepath.Join(pkg, "flatcar-amd64-"+fakeVersion+".gz")
	if b, err := os.ReadFile(gz); err != nil || string(b) != fakeUpdateBody {
		t.Fatalf("published payload = %q, %v", b, err)
	}
	src, _ := os.Stat(art.Path)
	dst, _ := os.Stat(gz)
	if !os.SameFile(src, dst) {
		t.Error("payload was copied, not hard-linked, on one filesystem")
	}
	var got UpdatePackage
	raw, err := os.ReadFile(filepath.Join(pkg, "flatcar-amd64-"+fakeVersion+".json"))
	if err != nil || json.Unmarshal(raw, &got) != nil {
		t.Fatalf("package json: %v %s", err, raw)
	}
	s1 := sha1.Sum([]byte(fakeUpdateBody)) // #nosec G401 -- expected value
	s256 := sha256.Sum256([]byte(fakeUpdateBody))
	want := UpdatePackage{Version: fakeVersion, Filename: "flatcar-amd64-" + fakeVersion + ".gz",
		Size: int64(len(fakeUpdateBody)), Hash: base64.StdEncoding.EncodeToString(s1[:]),
		SHA256: base64.StdEncoding.EncodeToString(s256[:])}
	if got != want {
		t.Errorf("package = %+v, want %+v", got, want)
	}
	if ev := h.updateEvents(biz.OutcomeOK); len(ev) != 1 || ev[0].Detail["triggered_by"] != "operator-1" {
		t.Errorf("update events = %+v", ev)
	}
	if _, state, _ := h.f.Ensure(context.Background(), "stable", fakeVersion, "x"); state != StateAlreadyPresent {
		t.Errorf("second ensure = %q", state)
	}
}

func TestUpdatePayloadHashChecks(t *testing.T) {
	h := newUpdateHarness(t, "")
	ctx := context.Background()
	// Body does not match the listed .sha256: nothing stored.
	h.us.set("tampered", sha256Hex(fakeUpdateBody))
	if _, _, err := h.f.Ensure(ctx, "stable", fakeVersion, "a"); !errors.Is(err, biz.ErrPinMismatch) {
		t.Fatalf("tampered err = %v", err)
	}
	if _, err := h.store.GetByKindVersion(ctx, biz.ArtifactFlatcarUpdate, fakeVersion); err == nil {
		t.Fatal("tampered payload stored")
	}
	if len(h.updateEvents(biz.OutcomeError)) != 1 {
		t.Error("no error event")
	}
	// The install set was stored; a retry fetches only the payload.
	h.us.set(fakeUpdateBody, sha256Hex(fakeUpdateBody))
	if _, state, err := h.f.Ensure(ctx, "stable", fakeVersion, "b"); err != nil || state != StateFetched {
		t.Fatalf("retry = %q %v", state, err)
	}
}

func TestUpdatePayloadPinMismatch(t *testing.T) {
	h := newUpdateHarness(t, "")
	ctx := context.Background()
	if _, err := h.pins.Pin(ctx, biz.MediaPin{Kind: biz.ArtifactFlatcarUpdate, Version: fakeVersion,
		SHA256: strings.Repeat("a", 64), Source: biz.PinUploaded}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.f.Ensure(ctx, "stable", fakeVersion, "a"); !errors.Is(err, biz.ErrPinMismatch) {
		t.Fatalf("err = %v", err)
	}
	if _, err := h.store.GetByKindVersion(ctx, biz.ArtifactFlatcarUpdate, fakeVersion); err == nil {
		t.Fatal("payload stored despite a pin mismatch")
	}
}

func TestUpdatePayloadMissingSum(t *testing.T) {
	h := newUpdateHarness(t, "")
	h.us.set(fakeUpdateBody, "not-a-hash")
	if _, _, err := h.f.Ensure(context.Background(), "stable", fakeVersion, "a"); !errors.Is(err, biz.ErrUpstreamUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestUpdatePayloadsDisabled(t *testing.T) {
	h := newFetchHarness(t) // no Updates config
	if _, _, err := h.f.Ensure(context.Background(), "stable", fakeVersion, "a"); err != nil {
		t.Fatal(err)
	}
	for _, a := range h.store.saved {
		if a.Kind == biz.ArtifactFlatcarUpdate {
			t.Fatal("update payload fetched while disabled")
		}
	}
	for _, p := range h.fr.paths {
		if strings.Contains(p, updatePayloadName) {
			t.Errorf("requested %s while disabled", p)
		}
	}
}

func TestPublishPackageReplacesSymlink(t *testing.T) {
	dir, src := t.TempDir(), filepath.Join(t.TempDir(), "payload")
	if err := os.WriteFile(src, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, PackageName(fakeVersion))
	if err := os.Symlink(victim, name); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishPackage(dir, src, fakeVersion); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Error("publish wrote through a symlink")
	}
	if fi, _ := os.Lstat(name); fi.Mode()&os.ModeSymlink != 0 {
		t.Error("symlink not replaced")
	}
	if _, err := PublishPackage(dir, src, "../x"); err == nil {
		t.Error("bad version accepted")
	}
}

func TestUpdateConfigValidation(t *testing.T) {
	for _, c := range []UpdatePayloadConfig{
		{BaseURL: "http://x/amd64-usr", Store: &diskStore{}, Pins: &memPins{}},
		{BaseURL: "https://x/arm64-usr", Store: &diskStore{}, Pins: &memPins{}},
		{Store: &diskStore{}, Pins: &memPins{}, PackageDir: "rel/dir"},
		{},
	} {
		if err := c.validate(); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
	c := UpdatePayloadConfig{Store: &diskStore{}, Pins: &memPins{}}
	if err := c.validate(); err != nil || c.BaseURL != defaultUpdateBase {
		t.Errorf("default = %q %v", c.BaseURL, err)
	}
}

func TestLookupSHA256(t *testing.T) {
	h := strings.Repeat("ab", 32)
	for in, ok := range map[string]bool{
		h + "  " + updatePayloadName: true, h + " *" + updatePayloadName: true, h: true,
		h + "  other.gz": false, "zz  " + updatePayloadName: false,
		// L5: a bare hash only counts when it is the whole listing.
		strings.Repeat("cd", 32) + "\n" + h + "  " + updatePayloadName: true,
		h + "\n" + strings.Repeat("cd", 32) + "  other.gz":             false,
	} {
		got, err := lookupSHA256([]byte(in), updatePayloadName)
		if (err == nil) != ok || (ok && got != h) {
			t.Errorf("%q = %q %v", in, got, err)
		}
	}
}

func TestPublishHelpersFailCleanly(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := linkOrCopy(filepath.Join(dir, "missing"), filepath.Join(dir, "dst")); err == nil {
		t.Error("missing source accepted")
	}
	if err := linkOrCopy(src, src); err == nil { // link and O_EXCL copy both refuse
		t.Error("existing destination overwritten")
	}
	if err := placeFile(filepath.Join(dir, "no-such-dir"), "f", func(tmp string) error { return writeExcl(tmp, strings.NewReader("x")) }); err == nil {
		t.Error("placeFile into a missing dir succeeded")
	}
	link := filepath.Join(dir, "swapped")
	if err := os.Symlink(src, link); err != nil {
		t.Fatal(err)
	}
	if err := chmodNoFollow(link, 0o644); err == nil {
		t.Error("chmod followed a symlink")
	}
	if st, _ := os.Stat(src); st.Mode().Perm() != 0o600 {
		t.Errorf("symlink target mode changed to %v", st.Mode().Perm())
	}
	if _, err := PublishPackage(filepath.Join(dir, "no-such-dir"), src, fakeVersion); err == nil {
		t.Error("publish into a missing dir succeeded")
	}
}

func (d *diskStore) ListByKind(_ context.Context, kind biz.ArtifactKind) ([]*biz.Artifact, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []*biz.Artifact
	for _, a := range d.saved {
		if a.Kind == kind {
			out = append(out, a)
		}
	}
	return out, nil
}

// Versions mirrored before package_dir was configured (or whose published
// files were removed) are published at startup; complete ones are left alone.
func TestPublishMissing(t *testing.T) {
	ctx := context.Background()
	store := &diskStore{dir: t.TempDir()}
	pkgDir := t.TempDir()
	for _, v := range []string{"4459.2.4", "4593.0.0"} {
		if _, err := store.Save(ctx, &biz.Artifact{Kind: biz.ArtifactFlatcarUpdate, Version: v,
			Filename: "flatcar-" + v + "-update.gz"}, strings.NewReader("payload-"+v)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Save(ctx, &biz.Artifact{Kind: biz.ArtifactFlatcarImage, Version: "4459.2.4",
		Filename: "kernel"}, strings.NewReader("k")); err != nil {
		t.Fatal(err)
	}
	src, _ := store.ListByKind(ctx, biz.ArtifactFlatcarUpdate)
	if _, err := PublishPackage(pkgDir, src[0].Path, "4459.2.4"); err != nil {
		t.Fatal(err)
	}
	n, err := PublishMissing(ctx, store, pkgDir)
	if err != nil || n != 1 {
		t.Fatalf("PublishMissing = %d, %v; want 1", n, err)
	}
	if !PackagePublished(pkgDir, "4593.0.0") || !PackagePublished(pkgDir, "4459.2.4") {
		t.Error("a version is not published")
	}
	if n, err := PublishMissing(ctx, store, pkgDir); err != nil || n != 0 {
		t.Errorf("second run = %d, %v; want 0", n, err)
	}
	// A lost .json is republished too.
	if err := os.Remove(filepath.Join(pkgDir, "flatcar-amd64-4593.0.0.json")); err != nil {
		t.Fatal(err)
	}
	if PackagePublished(pkgDir, "4593.0.0") {
		t.Error("published without its .json")
	}
	if n, _ := PublishMissing(ctx, store, pkgDir); n != 1 {
		t.Errorf("republish after a lost .json = %d", n)
	}
	if n, err := PublishMissing(ctx, store, filepath.Join(pkgDir, "absent")); err == nil || n != 0 {
		t.Errorf("missing package_dir = %d, %v", n, err)
	}
}
