package bootfiles

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/klauspost/compress/zstd"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/tests/fakeubuntu"
)

// cloudStore keeps artifacts and image states in memory.
type cloudStore struct {
	mu     sync.Mutex
	files  map[string][]byte
	images map[string]biz.CloudImage
	seen   []biz.CloudImageState
}

func newCloudStore() *cloudStore {
	return &cloudStore{files: map[string][]byte{}, images: map[string]biz.CloudImage{}}
}

func (c *cloudStore) Save(_ context.Context, a *biz.Artifact, r io.Reader) (*biz.Artifact, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files[a.Filename] = b
	return a, nil
}

func (c *cloudStore) GetByFilename(_ context.Context, name string) (*biz.Artifact, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.files[name]; !ok {
		return nil, biz.ErrEntityNotFound
	}
	return &biz.Artifact{Filename: name}, nil
}

func (c *cloudStore) GetCloudImage(_ context.Context, _, v string) (*biz.CloudImage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	img, ok := c.images[v]
	if !ok {
		return nil, biz.ErrEntityNotFound
	}
	return &img, nil
}

func (c *cloudStore) SaveCloudImage(ctx context.Context, img biz.CloudImage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if img.SourceSHA256 == "" {
		img.SourceSHA256 = c.images[img.Version].SourceSHA256
	}
	c.images[img.Version] = img
	c.seen = append(c.seen, img.State)
	return nil
}

func (c *cloudStore) image(v string) biz.CloudImage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.images[v]
}

func (c *cloudStore) disk(t *testing.T, v string) []byte {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	r, err := zstd.NewReader(bytes.NewReader(c.files[biz.CloudImageStoredName(v)]))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type fakeSupport struct {
	mu    sync.Mutex
	calls []map[string]string
}

func (s *fakeSupport) Refresh(_ context.Context, image map[string]string, _ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, image)
	return "id", nil
}

type cloudHarness struct {
	f       *CloudImageFetcher
	up      *fakeubuntu.Server
	store   *cloudStore
	support *fakeSupport
	events  *eventSink
}

const vOld, vNew = "20260101", "20261211.1"

func newCloudHarness(t *testing.T) *cloudHarness {
	t.Helper()
	h := &cloudHarness{up: fakeubuntu.New(t, vNew, vOld, "20261211"), store: newCloudStore(),
		support: &fakeSupport{}, events: &eventSink{}}
	f, err := NewCloudImageFetcher(h.store, h.store, NewVerifier(openpgp.EntityList{h.up.ImageKey}), h.support,
		biz.NewEventRecorder(h.events, h.events, testLog()),
		CloudImageConfig{BaseURL: h.up.ImageBase(), TempDir: t.TempDir(), Client: h.up.Client()}, testLog())
	if err != nil {
		t.Fatal(err)
	}
	h.f = f
	return h
}

func (h *cloudHarness) wait(t *testing.T, v string, want biz.CloudImageState) biz.CloudImage {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		h.f.mu.Lock()
		busy := h.f.inflight[v]
		h.f.mu.Unlock()
		if img := h.store.image(v); img.State == want && !busy {
			return img
		}
	}
	t.Fatalf("%s is %+v, want %s", v, h.store.image(v), want)
	return biz.CloudImage{}
}

func TestCloudImageEnsureNewest(t *testing.T) {
	h := newCloudHarness(t)
	v, state, err := h.f.Ensure(context.Background(), "", "startup")
	if err != nil || v != vNew || state != StateFetched {
		t.Fatalf("%s %s %v", v, state, err)
	}
	img := h.store.image(vNew)
	if img.State != biz.CloudImageReady || img.DiskBytes != int64(len(h.up.Raw)) || img.Source != biz.PinFetched ||
		img.SourceSHA256 != fakeubuntu.Hash(h.up.Get(fakeubuntu.ImagePath(vNew, fakeubuntu.ImageName))) {
		t.Errorf("image = %+v", img)
	}
	if !bytes.Equal(h.store.disk(t, vNew), h.up.Raw) {
		t.Error("the stored disk differs from the published one")
	}
	if len(h.support.calls) != 1 || h.support.calls[0]["libc6"] != "2.39-0ubuntu8.6" {
		t.Errorf("support packages refreshed with %v", h.support.calls)
	}
	// Again: nothing is downloaded, but the packages are refreshed.
	if _, state, err = h.f.Ensure(context.Background(), vNew, "startup"); err != nil || state != StateAlreadyPresent {
		t.Errorf("second = %s %v", state, err)
	}
	if n := h.up.Hits(fakeubuntu.ImageName); n != 1 || len(h.support.calls) != 2 {
		t.Errorf("downloads = %d, refreshes = %d", n, len(h.support.calls))
	}
}

func TestCloudImageStartPinned(t *testing.T) {
	h := newCloudHarness(t)
	release := h.up.Hold(fakeubuntu.ImagePath(vOld, fakeubuntu.ImageName))
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	v, state, err := h.f.Start(ctx, vOld, "op")
	if err != nil || v != vOld || state != StateAccepted {
		t.Fatalf("%s %s %v", v, state, err)
	}
	cancel() // the request is over; the work goes on
	if got := h.store.image(vOld).State; got != biz.CloudImageDownloading {
		t.Errorf("state = %s", got)
	}
	if _, state, err = h.f.Start(context.Background(), vOld, "op"); err != nil || state != StateInProgress {
		t.Errorf("again = %s %v", state, err)
	}
	release()
	h.wait(t, vOld, biz.CloudImageReady)
}

func TestCloudImageOneAtATime(t *testing.T) {
	h := newCloudHarness(t)
	release := h.up.Hold(fakeubuntu.ImagePath(vOld, fakeubuntu.ImageName))
	defer release()
	for _, v := range []string{vOld, vNew} {
		if _, state, err := h.f.Start(context.Background(), v, "op"); err != nil || state != StateAccepted {
			t.Fatalf("%s: %s %v", v, state, err)
		}
		if v == vOld { // make sure it is the one holding the slot
			for h.up.Hits(fakeubuntu.ImagePath(vOld, fakeubuntu.ImageName)) == 0 {
				time.Sleep(time.Millisecond)
			}
		}
	}
	time.Sleep(50 * time.Millisecond)
	if n := h.up.Hits(fakeubuntu.ImagePath(vNew, fakeubuntu.ImageName)); n != 0 {
		t.Error("two images were worked on at once")
	}
	release()
	h.wait(t, vOld, biz.CloudImageReady)
	h.wait(t, vNew, biz.CloudImageReady)
}

func TestCloudImageFailures(t *testing.T) {
	image := fakeubuntu.ImagePath(vNew, fakeubuntu.ImageName)
	for name, c := range map[string]struct {
		mut  func(t *testing.T, h *cloudHarness)
		want error
		row  bool // a failed entry with the reason is kept
	}{
		"bad signature": {func(_ *testing.T, h *cloudHarness) {
			h.up.Set(fakeubuntu.ImagePath(vNew, "SHA256SUMS"), []byte("0 x"))
		}, biz.ErrSignatureInvalid, true},
		"another key": {func(t *testing.T, h *cloudHarness) {
			sums := h.up.Get(fakeubuntu.ImagePath(vNew, "SHA256SUMS"))
			h.up.Set(fakeubuntu.ImagePath(vNew, "SHA256SUMS.gpg"), fakeubuntu.Sign(t, h.up.ArchiveKey, sums))
		}, biz.ErrSignatureInvalid, true},
		"bad hash":    {func(_ *testing.T, h *cloudHarness) { h.up.Set(image, []byte("other")) }, biz.ErrPinMismatch, true},
		"not a qcow2": {func(t *testing.T, h *cloudHarness) { h.up.AddImage(t, vNew, []byte(strings.Repeat("x", 200))) }, nil, true},
		"redirect to http": {func(_ *testing.T, h *cloudHarness) {
			h.up.Redirect(image, "http://example.invalid/x")
		}, biz.ErrUpstreamUnavailable, true},
		"missing version": {func(_ *testing.T, h *cloudHarness) {
			h.up.Set(fakeubuntu.ImagePath(vNew, "SHA256SUMS"), nil)
		}, biz.ErrUpstreamUnavailable, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := newCloudHarness(t)
			c.mut(t, h)
			_, _, err := h.f.Ensure(context.Background(), vNew, "startup")
			if err == nil || c.want != nil && !errors.Is(err, c.want) {
				t.Fatalf("err = %v", err)
			}
			img := h.store.image(vNew)
			if c.row && (img.State != biz.CloudImageFailed || img.Error == "") || !c.row && img.State != "" {
				t.Errorf("image = %+v", img)
			}
			if len(h.store.files) != 0 {
				t.Error("something was stored")
			}
			if len(h.support.calls) != 0 {
				t.Error("support packages were refreshed for a failed image")
			}
		})
	}
}

func TestCloudImageChangedContent(t *testing.T) {
	h := newCloudHarness(t)
	ctx := context.Background()
	if _, _, err := h.f.Ensure(ctx, vOld, "op"); err != nil {
		t.Fatal(err)
	}
	was := h.store.image(vOld).SourceSHA256
	delete(h.store.files, biz.CloudImageStoredName(vOld)) // an operator deleted it
	h.up.AddImage(t, vOld, fakeubuntu.QCOW2(make([]byte, 4<<16)))
	if _, _, err := h.f.Ensure(ctx, vOld, "op"); !errors.Is(err, biz.ErrPinMismatch) {
		t.Fatalf("err = %v", err)
	}
	if img := h.store.image(vOld); img.SourceSHA256 != was || img.State != biz.CloudImageFailed {
		t.Errorf("image = %+v", img)
	}
}

// A stopped download is marked as failed, and the next one starts again.
func TestCloudImageInterrupted(t *testing.T) {
	h := newCloudHarness(t)
	path := fakeubuntu.ImagePath(vOld, fakeubuntu.ImageName)
	release := h.up.Hold(path)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, _, err := h.f.Ensure(ctx, vOld, "startup"); done <- err }()
	for h.up.Hits(path) == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("no error")
	}
	if img := h.store.image(vOld); img.State != biz.CloudImageFailed {
		t.Errorf("image = %+v", img)
	}
	release()
	if _, state, err := h.f.Ensure(context.Background(), vOld, "startup"); err != nil || state != StateFetched {
		t.Errorf("retry = %s %v", state, err)
	}
}

func TestCloudImageUpload(t *testing.T) {
	h := newCloudHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	image := h.up.Get(fakeubuntu.ImagePath(vOld, fakeubuntu.ImageName))
	in := func() biz.CloudImageUpload {
		return biz.CloudImageUpload{Version: vOld, Image: bytes.NewReader(image), UploadedBy: "op",
			Sums:      h.up.Get(fakeubuntu.ImagePath(vOld, "SHA256SUMS")),
			Signature: h.up.Get(fakeubuntu.ImagePath(vOld, "SHA256SUMS.gpg"))}
	}
	bad := in()
	bad.Sums = append([]byte("x\n"), bad.Sums...)
	if _, err := h.f.Upload(ctx, bad); !errors.Is(err, biz.ErrSignatureInvalid) {
		t.Errorf("changed sums: %v", err)
	}
	bad = in()
	bad.Image = strings.NewReader("other")
	if _, err := h.f.Upload(ctx, bad); !errors.Is(err, biz.ErrPinMismatch) {
		t.Errorf("other file: %v", err)
	}
	if img := h.store.image(vOld); img.State != "" {
		t.Errorf("a refused upload left %+v", img)
	}
	if state, err := h.f.Upload(ctx, in()); err != nil || state != StateAccepted {
		t.Fatalf("upload = %s %v", state, err)
	}
	cancel()
	if img := h.wait(t, vOld, biz.CloudImageReady); img.Source != biz.PinUploaded {
		t.Errorf("image = %+v", img)
	}
	if !bytes.Equal(h.store.disk(t, vOld), h.up.Raw) {
		t.Error("the stored disk differs")
	}
	if state, err := h.f.Upload(context.Background(), in()); err != nil || state != StateAlreadyPresent {
		t.Errorf("again = %s %v", state, err)
	}
	if h.up.Hits("/minimal/") != 0 {
		t.Error("an upload contacted Ubuntu")
	}
}

func TestCloudImageConfig(t *testing.T) {
	s := newCloudStore()
	if _, err := NewCloudImageFetcher(s, s, NewVerifier(nil), &fakeSupport{}, nil,
		CloudImageConfig{BaseURL: "http://example.invalid"}, testLog()); err == nil {
		t.Error("http accepted")
	}
	for name, load := range map[string]func(string) (openpgp.EntityList, error){
		CloudImageKeyFingerprint: LoadCloudImageKeyring, ArchiveKeyFingerprint: LoadArchiveKeyring} {
		if kr, err := load(""); err != nil || PrimaryFingerprint(kr) != name {
			t.Errorf("embedded key %s: %v", name, err)
		}
	}
}
