package biz

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
)

// hashingRepo stores content and enforces a declared hash, like the store.
type hashingRepo struct {
	*fakeArtifactRepo
	content map[string][]byte
}

func newHashingRepo() *hashingRepo {
	return &hashingRepo{fakeArtifactRepo: newFakeArtifactRepo(), content: map[string][]byte{}}
}

func (h *hashingRepo) Save(_ context.Context, meta *Artifact, r io.Reader) (*Artifact, error) {
	b, _ := io.ReadAll(r)
	sum := hexSum(b)
	if meta.SHA256 != "" && meta.SHA256 != sum {
		return nil, ErrPinMismatch
	}
	out := *meta
	out.ID, out.SHA256, out.SizeBytes = "id-"+meta.Filename, sum, int64(len(b))
	h.byID[out.ID], h.content[out.ID] = &out, b
	return &out, nil
}

func (h *hashingRepo) Open(_ context.Context, a *Artifact) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(h.content[a.ID])), nil
}

func (h *hashingRepo) GetByKindVersion(_ context.Context, k ArtifactKind, v string) (*Artifact, error) {
	for _, a := range h.byID {
		if a.Kind == k && a.Version == v {
			return a, nil
		}
	}
	return nil, ErrEntityNotFound
}

func (h *hashingRepo) ComposeReferenced(_ context.Context, v string) (bool, error) {
	return h.referenced && v == "5.8.1", h.refErr
}

func hexSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

type memPinRepo struct {
	pins    map[string]MediaPin
	pinErr  error
	deleted []string
}

func (m *memPinRepo) Get(_ context.Context, k ArtifactKind, v string) (*MediaPin, error) {
	if p, ok := m.pins[string(k)+v]; ok {
		return &p, nil
	}
	return nil, ErrEntityNotFound
}

func (m *memPinRepo) Pin(_ context.Context, p MediaPin) (*MediaPin, error) {
	if m.pinErr != nil {
		return nil, m.pinErr
	}
	if old, ok := m.pins[string(p.Kind)+p.Version]; ok && old.SHA256 != p.SHA256 {
		return nil, ErrPinMismatch
	}
	m.pins[string(p.Kind)+p.Version] = p
	return &p, nil
}

func (m *memPinRepo) Delete(_ context.Context, k ArtifactKind, v string) error {
	m.deleted = append(m.deleted, string(k)+"/"+v)
	delete(m.pins, string(k)+v)
	return nil
}

func (m *memPinRepo) Versions(context.Context, ArtifactKind) ([]string, error) { return nil, nil }

type stubComposeStarter struct{ by string }

func (s *stubComposeStarter) Start(_ context.Context, _, by string) (string, string, error) {
	s.by = by
	return strings.Repeat("a", 64), "accepted", nil
}

func lifecycleArtifactUC() (*ArtifactUsecase, *hashingRepo, *memPinRepo, *[]*Artifact) {
	repo := newHashingRepo()
	pins := &memPinRepo{pins: map[string]MediaPin{}}
	var published []*Artifact
	uc := NewArtifactUsecase(repo, nil, testLogger())
	uc.EnableLifecycle(LifecycleMedia{Pins: pins, Store: repo, Compose: &stubComposeStarter{},
		PackagesURL:   "http://nebraska:8000/flatcar/",
		PublishUpdate: func(a *Artifact) error { published = append(published, a); return nil },
		IsPublished: func(v string) bool {
			for _, a := range published {
				if a.Version == v {
					return true
				}
			}
			return false
		}})
	return uc, repo, pins, &published
}

// published reports the package files, not merely that publishing is set up.
func TestUpdatePackagePublishedReflectsFiles(t *testing.T) {
	uc, _, _, published := lifecycleArtifactUC()
	ctx := context.Background()
	body := []byte("payload")
	if _, err := uc.UploadPinned(ctx, PinnedUploadInput{Kind: ArtifactFlatcarUpdate, Release: "stable",
		Version: "4459.2.4", SHA256: hexSum(body), UploadedBy: "op"}, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	*published = nil // the files were removed from package_dir
	if pkg, err := uc.GetUpdatePackage(ctx, "4459.2.4"); err != nil || pkg.Published {
		t.Errorf("package = %+v %v, want unpublished", pkg, err)
	}
}

func TestUploadPinnedCreatesPinAndPublishes(t *testing.T) {
	uc, _, pins, published := lifecycleArtifactUC()
	ctx := context.Background()
	body := []byte("payload")
	a, err := uc.UploadPinned(ctx, PinnedUploadInput{Kind: ArtifactFlatcarUpdate, Release: "stable",
		Version: "4459.2.4", SHA256: hexSum(body), UploadedBy: "op"}, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if a.Filename != "flatcar-4459.2.4-flatcar_production_update.gz" || a.OSFamily != OSFlatcar || a.Release != "stable" {
		t.Errorf("artifact = %+v", a)
	}
	if p := pins.pins[string(ArtifactFlatcarUpdate)+"4459.2.4"]; p.Source != PinUploaded || p.SHA256 != hexSum(body) {
		t.Errorf("pin = %+v", p)
	}
	if len(*published) != 1 {
		t.Error("uploaded payload not published")
	}
	pkg, err := uc.GetUpdatePackage(ctx, "4459.2.4")
	if err != nil || pkg.Size != 7 || pkg.Filename != "flatcar-amd64-4459.2.4.gz" ||
		pkg.URL != "http://nebraska:8000/flatcar/" || !pkg.Published || pkg.Channel != "stable" {
		t.Errorf("package = %+v %v", pkg, err)
	}
}

func TestUploadPinnedRejects(t *testing.T) {
	ctx := context.Background()
	body := []byte("image")
	cases := []struct {
		name string
		in   PinnedUploadInput
		pin  string
		want error
	}{
		{"wrong declared hash", PinnedUploadInput{Kind: ArtifactComposeSysext, Version: "5.8.1", SHA256: strings.Repeat("0", 64)}, "", ErrPinMismatch},
		{"differs from pin", PinnedUploadInput{Kind: ArtifactComposeSysext, Version: "5.8.1", SHA256: hexSum(body)}, strings.Repeat("1", 64), ErrPinMismatch},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			uc, repo, pins, _ := lifecycleArtifactUC()
			if c.pin != "" {
				pins.pins[string(c.in.Kind)+c.in.Version] = MediaPin{SHA256: c.pin}
			}
			if _, err := uc.UploadPinned(ctx, c.in, bytes.NewReader(body)); !errors.Is(err, c.want) {
				t.Fatalf("err = %v", err)
			}
			if len(repo.byID) != 0 {
				t.Error("stored despite the mismatch")
			}
		})
	}
	uc, repo, pins, _ := lifecycleArtifactUC()
	pins.pinErr = ErrPinMismatch // a concurrent upload pinned another hash
	if _, err := uc.UploadPinned(ctx, PinnedUploadInput{Kind: ArtifactComposeSysext, Version: "5.8.1",
		SHA256: hexSum(body)}, bytes.NewReader(body)); !errors.Is(err, ErrPinMismatch) || len(repo.byID) != 0 {
		t.Errorf("race: err=%v stored=%d", err, len(repo.byID))
	}
	var ve *ValidationError
	for _, in := range []PinnedUploadInput{
		{Kind: ArtifactKernel, Version: "5.8.1", SHA256: hexSum(body)},
		{Kind: ArtifactComposeSysext, Version: "5.8", SHA256: hexSum(body)},
		{Kind: ArtifactComposeSysext, Version: "5.8.1", SHA256: "ABC"},
		{Kind: ArtifactFlatcarUpdate, Release: "edge", Version: "4459.2.4", SHA256: hexSum(body)},
	} {
		if _, err := uc.UploadPinned(ctx, in, bytes.NewReader(body)); !errors.As(err, &ve) {
			t.Errorf("%+v: err = %v", in, err)
		}
	}
}

func TestComposePinAndDeleteGuards(t *testing.T) {
	uc, repo, pins, _ := lifecycleArtifactUC()
	ctx := context.Background()
	body := []byte("image")
	a, err := uc.UploadPinned(ctx, PinnedUploadInput{Kind: ArtifactComposeSysext, Version: "5.8.1",
		SHA256: hexSum(body)}, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	repo.referenced = true
	if err := uc.DeleteComposePin(ctx, "5.8.1"); !errors.Is(err, ErrArtifactInUse) {
		t.Errorf("pin delete while referenced = %v", err)
	}
	if err := uc.Delete(ctx, a.ID); !errors.Is(err, ErrArtifactInUse) {
		t.Errorf("artifact delete while referenced = %v", err)
	}
	repo.referenced = false
	if err := uc.DeleteComposePin(ctx, "5.8.1"); err != nil || len(pins.deleted) != 1 {
		t.Errorf("pin delete = %v", err)
	}
	if err := uc.Delete(ctx, a.ID); err != nil {
		t.Errorf("artifact delete = %v", err)
	}
	var ve *ValidationError
	if err := uc.DeleteComposePin(ctx, "x"); !errors.As(err, &ve) {
		t.Errorf("bad version = %v", err)
	}
}

func TestFetchComposeAndUnconfigured(t *testing.T) {
	uc, _, _, _ := lifecycleArtifactUC()
	ctx := context.Background()
	if _, state, err := uc.FetchCompose(ctx, "5.8.1", ""); err != nil || state != "accepted" {
		t.Errorf("fetch = %q %v", state, err)
	}
	if uc.lifecycle.Compose.(*stubComposeStarter).by != "api" {
		t.Error("default trigger not api")
	}
	var ve *ValidationError
	if _, _, err := uc.FetchCompose(ctx, "latest", "op"); !errors.As(err, &ve) {
		t.Errorf("bad version = %v", err)
	}
	bare := NewArtifactUsecase(newFakeArtifactRepo(), nil, testLogger())
	for name, err := range map[string]error{
		"fetch": func() error { _, _, e := bare.FetchCompose(ctx, "5.8.1", ""); return e }(),
		"unpin": bare.DeleteComposePin(ctx, "5.8.1"),
		"upload": func() error {
			_, e := bare.UploadPinned(ctx, PinnedUploadInput{Kind: ArtifactComposeSysext, Version: "5.8.1", SHA256: strings.Repeat("a", 64)}, nil)
			return e
		}(),
		"package": func() error { _, e := bare.GetUpdatePackage(ctx, "4459.2.4"); return e }(),
	} {
		if !errors.Is(err, ErrUpstreamUnavailable) {
			t.Errorf("%s unconfigured = %v", name, err)
		}
	}
	if _, err := uc.GetUpdatePackage(ctx, "4459.2.4"); !errors.Is(err, ErrEntityNotFound) {
		t.Errorf("missing package = %v", err)
	}
}
