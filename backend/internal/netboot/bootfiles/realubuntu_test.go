package bootfiles

import (
	"context"
	"os"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

// Mirrors from Ubuntu's real servers with the embedded keys (about 290 MB).
// Opt in with UBUNTU_LIVE=1.
func TestRealUbuntuMirror(t *testing.T) {
	if os.Getenv("UBUNTU_LIVE") == "" {
		t.Skip("set UBUNTU_LIVE=1 to use Ubuntu's servers")
	}
	imageKeys, err := LoadCloudImageKeyring("")
	if err != nil {
		t.Fatal(err)
	}
	archiveKeys, err := LoadArchiveKeyring("")
	if err != nil {
		t.Fatal(err)
	}
	store := newCloudStore()
	mirror, err := NewAptMirror(store, archiveKeys, nil, AptMirrorConfig{TempDir: t.TempDir()}, testLog())
	if err != nil {
		t.Fatal(err)
	}
	f, err := NewCloudImageFetcher(store, store, NewVerifier(imageKeys), mirror, nil,
		CloudImageConfig{TempDir: t.TempDir()}, testLog())
	if err != nil {
		t.Fatal(err)
	}
	v, state, err := f.Ensure(context.Background(), "", "test")
	if err != nil || state != StateFetched {
		t.Fatalf("%s %s %v", v, state, err)
	}
	t.Logf("image %s: disk %d bytes, stored %d bytes", v, store.image(v).DiskBytes, len(store.files[biz.CloudImageStoredName(v)]))
	for name, b := range store.files {
		if name != biz.CloudImageStoredName(v) {
			t.Logf("%s: %d bytes, %d packages", name, len(b), len(tarContent(t, b)))
		}
	}
	if out := os.Getenv("UBUNTU_LIVE_OUT"); out != "" {
		for name, b := range store.files {
			if err := os.WriteFile(out+"/"+name, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}
