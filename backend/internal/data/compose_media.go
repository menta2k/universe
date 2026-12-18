package data

import (
	"context"
	"io"

	"github.com/menta2k/universe/backend/internal/biz"
)

// ComposeMedia joins the artifact store and the media pins for Compose: the
// profile catalog (pinned and stored versions), the boot server's sysext
// route and render pin lookup, and the preview.
type ComposeMedia struct {
	store *ArtifactStore
	pins  *MediaPinRepo
}

// NewComposeMedia returns the Compose media view.
func NewComposeMedia(store *ArtifactStore, pins *MediaPinRepo) *ComposeMedia {
	return &ComposeMedia{store: store, pins: pins}
}

// PinnedVersions lists Compose versions with a stored image matching its pin.
func (c *ComposeMedia) PinnedVersions(ctx context.Context) ([]string, error) {
	return c.pins.Versions(ctx, biz.ArtifactComposeSysext)
}

// ComposePin returns the pinned SHA-256 (hex) of version.
func (c *ComposeMedia) ComposePin(ctx context.Context, version string) (string, error) {
	p, err := c.pins.Get(ctx, biz.ArtifactComposeSysext, version)
	if err != nil {
		return "", err
	}
	return p.SHA256, nil
}

// ComposeImage returns the stored image of version.
func (c *ComposeMedia) ComposeImage(ctx context.Context, version string) (*biz.Artifact, error) {
	return c.store.GetByKindVersion(ctx, biz.ArtifactComposeSysext, version)
}

// Open opens a stored image.
func (c *ComposeMedia) Open(ctx context.Context, a *biz.Artifact) (io.ReadCloser, error) {
	return c.store.Open(ctx, a)
}
