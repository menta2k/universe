package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/conf"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/internal/netboot/bootfiles"
	"github.com/menta2k/universe/backend/internal/netboot/bootsrv"
)

// updatePayloads returns the update payload mirror config, or nil when
// boot_files.flatcar.fetch_update_payloads is off (003, research R5).
func updatePayloads(cfg *conf.Config, store *data.ArtifactStore, pins *data.MediaPinRepo) *bootfiles.UpdatePayloadConfig {
	if !cfg.BootFiles.Flatcar.UpdatePayloadsEnabled() {
		return nil
	}
	return &bootfiles.UpdatePayloadConfig{PackageDir: cfg.BootFiles.Flatcar.PackageDir, Store: store, Pins: pins}
}

// wireLifecycle sets up the 003 media: Compose fetcher, pinned uploads,
// Nebraska package publishing, and the profile checks that depend on them.
func wireLifecycle(cfg *conf.Config, store *data.ArtifactStore, pins *data.MediaPinRepo,
	artifacts *biz.ArtifactUsecase, profiles *biz.ProfileUsecase, events *biz.EventRecorder, log *slog.Logger,
) (*data.ComposeMedia, *bootfiles.ComposeFetcher, error) {
	tmp := filepath.Join(cfg.Artifacts.Root, ".compose-tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return nil, nil, fmt.Errorf("compose temp dir: %w", err)
	}
	fetcher, err := bootfiles.NewComposeFetcher(store, pins, events,
		bootfiles.ComposeFetchConfig{BaseURL: cfg.BootFiles.Compose.BaseURL, TempDir: tmp}, log)
	if err != nil {
		return nil, nil, fmt.Errorf("compose fetcher: %w", err)
	}
	media := data.NewComposeMedia(store, pins)
	fc := cfg.BootFiles.Flatcar
	lm := biz.LifecycleMedia{Pins: pins, Store: store, Compose: fetcher, PackagesURL: nebraskaPackagesURL(fc.UpdateServerURL)}
	if dir := fc.PackageDir; dir != "" {
		lm.PublishUpdate = func(a *biz.Artifact) error {
			_, err := bootfiles.PublishPackage(dir, a.Path, a.Version)
			return err
		}
	}
	artifacts.EnableLifecycle(lm)
	profiles.WithInternalUpdateServer(fc.UpdateServerURL != "").WithComposeCatalog(media)
	return media, fetcher, nil
}

// nebraskaPackagesURL derives Nebraska's package base (served from
// -flatcar-packages-path at /flatcar/) from its Omaha URL.
func nebraskaPackagesURL(updateURL string) string {
	base, ok := strings.CutSuffix(updateURL, "/v1/update/")
	if !ok {
		return ""
	}
	return base + "/flatcar/"
}

// ensureCompose fetches each configured Compose version. Errors are logged;
// the daemon keeps running.
func (a *app) ensureCompose(ctx context.Context) {
	for _, v := range a.cfg.BootFiles.Compose.Versions {
		sum, state, err := a.compose.Ensure(ctx, v, "startup")
		if err != nil {
			a.log.Error("compose auto-fetch failed", "version", v, "err", err)
			continue
		}
		a.log.Info("compose auto-fetch", "version", v, "state", state, "sha256", sum)
	}
}

// bootOptions maps the config onto the boot server's options.
func bootOptions(cfg *conf.Config, nfsExportRoot string, compose bootsrv.ComposeSource) bootsrv.BootOptions {
	return bootsrv.BootOptions{
		ServeISO:      cfg.BootFiles.ServeISO,
		NFSRoot:       cfg.BootFiles.NFSRoot,
		NFSServerIP:   hostIP(cfg.Server.ExternalBootURL),
		NFSExportRoot: nfsExportRoot,
		Debug:         cfg.Boot.Debug,
		VerifyURL:     cfg.Boot.VerifyURL,
		VerifyTimeout: cfg.Boot.VerifyTimeout.Duration(),

		FlatcarInstallTimeout: cfg.Boot.FlatcarInstallTimeout.Duration(),
		UpdateServerURL:       cfg.BootFiles.Flatcar.UpdateServerURL,
		Compose:               compose,
	}
}

// startMediaAutoFetch runs the best-effort Flatcar (002) and Compose (003)
// startup fetches.
func (a *app) startMediaAutoFetch(ctx context.Context, g *errgroup.Group) {
	if a.cfg.BootFiles.Flatcar.AutoFetch {
		g.Go(func() error {
			a.ensureFlatcar(ctx)
			return nil
		})
	}
	if a.cfg.BootFiles.Compose.AutoFetch {
		g.Go(func() error {
			a.ensureCompose(ctx)
			return nil
		})
	}
}
