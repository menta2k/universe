package integration

import (
	"context"
	"io"
	"log/slog"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/data"
)

// testLog returns a silent logger for integration tests.
func testLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// cloudSource adapts the image-state repo and artifact store into the boot
// server's CloudImageSource (004).
type cloudSource struct {
	images *data.CloudImageRepo
	store  *data.ArtifactStore
}

func (c cloudSource) ReadyCloudImages(ctx context.Context, release string) ([]string, error) {
	return c.images.ReadyCloudImages(ctx, release)
}

func (c cloudSource) GetCloudImage(ctx context.Context, release, version string) (*biz.CloudImage, error) {
	return c.images.GetCloudImage(ctx, release, version)
}

func (c cloudSource) NewestSupportSet(ctx context.Context) (*biz.Artifact, error) {
	return c.store.NewestSupportSet(ctx)
}
