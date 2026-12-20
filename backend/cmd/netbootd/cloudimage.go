package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/conf"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/internal/netboot/bootfiles"
)

// wireCloudImages sets up the mirror of Ubuntu's cloud images (004) and cleans
// up what an earlier run left unfinished.
func wireCloudImages(ctx context.Context, cfg *conf.Config, d *data.Data, store *data.ArtifactStore,
	artifacts *biz.ArtifactUsecase, profiles *biz.ProfileUsecase, events *biz.EventRecorder, log *slog.Logger,
) (*data.CloudImageRepo, *bootfiles.CloudImageFetcher, error) {
	tmp := filepath.Join(cfg.Artifacts.Root, ".cloudimage-tmp")
	if err := os.RemoveAll(tmp); err != nil {
		return nil, nil, fmt.Errorf("clean cloud image temp dir: %w", err)
	}
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return nil, nil, fmt.Errorf("cloud image temp dir: %w", err)
	}
	repo := data.NewCloudImageRepo(d)
	if n, err := repo.FailInterrupted(ctx); err != nil {
		return nil, nil, err
	} else if n > 0 {
		log.Warn("cloud images were interrupted by a restart", "count", n)
	}
	// As for Flatcar, a bad key file is fatal.
	c := cfg.BootFiles.CloudImage
	imageKeys, err := bootfiles.LoadCloudImageKeyring(c.SigningKeyFile)
	if err != nil {
		return nil, nil, fmt.Errorf("cloud image signing key: %w", err)
	}
	archiveKeys, err := bootfiles.LoadArchiveKeyring(c.ArchiveKeyFile)
	if err != nil {
		return nil, nil, fmt.Errorf("ubuntu archive key: %w", err)
	}
	mirror, err := bootfiles.NewAptMirror(store, archiveKeys, events,
		bootfiles.AptMirrorConfig{BaseURL: c.ArchiveURL, TempDir: tmp}, log)
	if err != nil {
		return nil, nil, fmt.Errorf("support package mirror: %w", err)
	}
	fetcher, err := bootfiles.NewCloudImageFetcher(store, repo, bootfiles.NewVerifier(imageKeys), mirror, events,
		bootfiles.CloudImageConfig{BaseURL: c.BaseURL, TempDir: tmp}, log)
	if err != nil {
		return nil, nil, fmt.Errorf("cloud image fetcher: %w", err)
	}
	artifacts.EnableCloudImages(fetcher, repo)
	profiles.WithCloudImages(repo)
	return repo, fetcher, nil
}

// ensureCloudImage fetches what installing cloud images needs: the stable
// Flatcar live system, the newest image and its support packages. Errors are
// logged; the daemon keeps running.
func (a *app) ensureCloudImage(ctx context.Context) {
	v, state, err := a.flatcar.Ensure(ctx, "stable", "", "startup")
	if err != nil {
		a.log.Error("live system for cloud images", "err", err)
	} else {
		a.log.Info("live system for cloud images", "version", v, "state", state)
	}
	if v, state, err = a.cloudImage.Ensure(ctx, "", "startup"); err != nil {
		a.log.Error("cloud image auto-fetch failed", "version", v, "err", err)
		return
	}
	a.log.Info("cloud image auto-fetch", "version", v, "state", state)
}

// cloudImageSource adapts the image-state repo and the artifact store into the
// single bootsrv.CloudImageSource the boot server consumes (004).
type cloudImageSource struct {
	images *data.CloudImageRepo
	store  *data.ArtifactStore
}

func (c cloudImageSource) ReadyCloudImages(ctx context.Context, release string) ([]string, error) {
	return c.images.ReadyCloudImages(ctx, release)
}

func (c cloudImageSource) GetCloudImage(ctx context.Context, release, version string) (*biz.CloudImage, error) {
	return c.images.GetCloudImage(ctx, release, version)
}

func (c cloudImageSource) NewestSupportSet(ctx context.Context) (*biz.Artifact, error) {
	return c.store.NewestSupportSet(ctx)
}
