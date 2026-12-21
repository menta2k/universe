package bootsrv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/cloudimage"
	"github.com/menta2k/universe/backend/internal/netboot/ignition"
)

// cloudBoot is the set of files an Ubuntu cloud-image session boots with. All
// three must be present, or the machine has nothing to boot (contracts §1).
type cloudBoot struct {
	imageVersion string
	imageSHA     string
	diskBytes    int64
	supportID    string
	supportSHA   string
	liveVersion  string
}

// resolveCloudBoot chooses the image, support set and live system for a
// profile: the profile's pinned image if it is ready, else the newest ready
// one; the newest support set; and the newest complete Flatcar stable set.
func (s *Server) resolveCloudBoot(ctx context.Context, p *biz.Profile) (cloudBoot, string, error) {
	var cb cloudBoot
	version := p.CloudImageVersion
	ready, err := s.cloud.ReadyCloudImages(ctx, p.Release)
	if err != nil {
		return cb, "cloud_image", err
	}
	if version == "" {
		if len(ready) == 0 {
			return cb, "cloud_image", errors.New("no ready cloud image")
		}
		version = ready[0]
	} else if !containsStr(ready, version) {
		return cb, "cloud_image", fmt.Errorf("pinned image %s not ready", version)
	}
	img, err := s.artifacts.GetByKey(ctx, biz.ArtifactKey{
		OSFamily: biz.OSUbuntuCloud, Release: p.Release, Version: version}, biz.ArtifactCloudImage)
	if err != nil {
		return cb, "cloud_image", err
	}
	meta, err := s.cloud.GetCloudImage(ctx, p.Release, version)
	if err != nil {
		return cb, "cloud_image", err
	}
	cb.imageVersion, cb.imageSHA, cb.diskBytes = version, img.SHA256, meta.DiskBytes

	support, err := s.cloud.NewestSupportSet(ctx)
	if err != nil {
		return cb, "support_packages", err
	}
	cb.supportID, cb.supportSHA = support.Version, support.SHA256

	live, err := biz.ResolveFlatcarVersion(ctx, s.artifacts, &biz.Profile{Release: string(biz.ChannelStable)})
	if err != nil {
		return cb, "live_system", err
	}
	cb.liveVersion = live
	return cb, "", nil
}

func containsStr(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// handleCloudImageIPXE serves the boot script for an Ubuntu cloud-image
// session (contracts §1): it boots the mirrored Flatcar live system with the
// same kernel arguments as a Flatcar install, and pins the image, support set
// and live versions in the token and on the session.
func (s *Server) handleCloudImageIPXE(w http.ResponseWriter, r *http.Request, dec *biz.BootDecision, mac string) {
	ctx := r.Context()
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	cb, missing, err := s.resolveCloudBoot(ctx, dec.Profile)
	if err != nil {
		s.record(ctx, biz.PhaseIPXEScript, biz.OutcomeError, dec.Session.ID, mac, map[string]any{
			"reason": "missing_boot_files", "os_family": string(biz.OSUbuntuCloud),
			"missing": missing, "error": err.Error(),
		})
		_, _ = fmt.Fprintf(w, "#!ipxe\necho netbootd: missing boot files (%s)\nsleep 30\nexit\n", missing) //nolint:gosec // G705: not HTML
		return
	}

	token, err := s.tokens.Issue(ctx, SeedPayload{
		SessionID: dec.Session.ID, MachineID: dec.Machine.ID,
		OSFamily: string(biz.OSUbuntuCloud), Purpose: PurposeInstall, DataWipe: dec.Session.DataWipeRequested,
		ImageVersion: cb.imageVersion, SupportID: cb.supportID, LiveVersion: cb.liveVersion,
	})
	if err != nil {
		s.fail(w, r, "ipxe", dec.Session.ID, mac, http.StatusInternalServerError, err)
		return
	}
	if err := s.boot.RecordCloudBootFiles(ctx, dec.Session.ID, cb.imageVersion, cb.supportID, cb.liveVersion); err != nil {
		s.log.Warn("record cloud boot files", "err", err)
	}
	cmdline, err := ignition.Cmdline(ignition.Input{
		Machine: dec.Machine, Profile: dec.Profile, BootURL: s.externalURL, Token: token, Debug: s.opts.Debug,
	})
	if err != nil {
		s.fail(w, r, "ipxe", dec.Session.ID, mac, http.StatusInternalServerError, err)
		return
	}
	key := biz.ArtifactKey{OSFamily: biz.OSFlatcar, Version: cb.liveVersion}.BootPath()
	_, _ = fmt.Fprintf(w, "#!ipxe\nkernel %s/boot/file/%s/kernel initrd=initrd %s\ninitrd %s/boot/file/%s/initrd\nboot\n",
		s.externalURL, key, cmdline, s.externalURL, key)
	s.record(ctx, biz.PhaseIPXEScript, biz.OutcomeOK, dec.Session.ID, mac,
		map[string]any{"os_family": string(biz.OSUbuntuCloud), "image_version": cb.imageVersion})
}

// supportIDRe matches a support-set id (12-hex from the package set, longer
// hex tolerated for uploads).
var supportIDRe = regexp.MustCompile(`^[a-f0-9]{8,64}$`)

// renderCloudImageIgnition renders the install document from the versions
// pinned in the token (so a newer image arriving mid-install changes nothing).
func (s *Server) renderCloudImageIgnition(ctx context.Context, token string, p *SeedPayload, dec *biz.BootDecision) (string, error) {
	img, err := s.artifacts.GetByKey(ctx, biz.ArtifactKey{
		OSFamily: biz.OSUbuntuCloud, Release: dec.Profile.Release, Version: p.ImageVersion}, biz.ArtifactCloudImage)
	if err != nil {
		return "", fmt.Errorf("image artifact: %w", err)
	}
	meta, err := s.cloud.GetCloudImage(ctx, dec.Profile.Release, p.ImageVersion)
	if err != nil {
		return "", fmt.Errorf("image metadata: %w", err)
	}
	support, err := s.artifacts.GetByFilename(ctx, biz.SupportSetName(p.SupportID))
	if err != nil {
		return "", fmt.Errorf("support set: %w", err)
	}
	// Mint the first-boot verify token and the long-lived script token once, on
	// the first Ignition fetch, and persist them in the payload so Ignition
	// retries reuse the same tokens (one host, one script token).
	dirty := false
	if p.VerifyToken == "" {
		vt, err := s.tokens.IssueTTL(ctx, SeedPayload{
			SessionID: p.SessionID, MachineID: p.MachineID, OSFamily: string(biz.OSUbuntuCloud), Purpose: PurposeVerify,
		}, s.opts.FlatcarInstallTimeout+s.opts.VerifyTimeout)
		if err != nil {
			return "", err
		}
		p.VerifyToken = vt
		dirty = true
	}
	if s.scripts != nil && p.ScriptToken == "" {
		st, err := s.tokens.IssueTTL(ctx, SeedPayload{
			MachineID: p.MachineID, OSFamily: string(biz.OSUbuntuCloud), Purpose: PurposeScript,
		}, s.scriptTokenTTL)
		if err != nil {
			return "", err
		}
		p.ScriptToken = st
		dirty = true
	}
	if dirty {
		if err := s.tokens.Update(ctx, token, *p); err != nil {
			return "", err
		}
	}
	in := cloudimage.InstallInput{
		Seed:          cloudimage.Input{SessionID: dec.Session.ID, Machine: dec.Machine, Profile: dec.Profile},
		BootURL:       s.externalURL,
		VerifyURL:     s.opts.VerifyURL,
		Token:         token,
		VerifyToken:   p.VerifyToken,
		ImageVersion:  p.ImageVersion,
		ImageSHA256:   img.SHA256,
		DiskBytes:     meta.DiskBytes,
		SupportID:     p.SupportID,
		SupportSHA256: support.SHA256,
		DataWipe:      p.DataWipe,
	}
	// Stage the script runner on the installed host (005): it polls the boot
	// server (production-reachable base, as verification uses) with its token.
	if p.ScriptToken != "" {
		in.ScriptToken = p.ScriptToken
		in.ScriptInterval = s.scriptInterval
	}
	return cloudimage.RenderInstall(in)
}

// cloudMirror serves a cloud-image file with HTTP range support.
func (s *Server) cloudMirror(w http.ResponseWriter, r *http.Request, art *biz.Artifact, name string, detail map[string]any) {
	rc, err := s.artifacts.Open(r.Context(), art)
	if err != nil {
		http.Error(w, "file unavailable", http.StatusInternalServerError)
		return
	}
	defer func() { _ = rc.Close() }()
	rs, ok := rc.(io.ReadSeeker)
	if !ok {
		http.Error(w, "file not seekable", http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, name, art.UpdatedAt, rs)
	if !strings.EqualFold(r.Method, http.MethodHead) {
		s.record(r.Context(), biz.PhaseFileServed, biz.OutcomeOK, "", "", detail)
	}
}

// handleCloudImageDisk serves disk.raw.zst for a stored, ready image version.
func (s *Server) handleCloudImageDisk(w http.ResponseWriter, r *http.Request) {
	version := r.PathValue("version")
	if r.PathValue("file") != "disk.raw.zst" || !biz.ValidCloudImageVersion(version) {
		http.NotFound(w, r)
		return
	}
	art, err := s.artifacts.GetByKey(r.Context(), biz.ArtifactKey{
		OSFamily: biz.OSUbuntuCloud, Release: string(biz.ReleaseNoble), Version: version}, biz.ArtifactCloudImage)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.cloudMirror(w, r, art, "disk.raw.zst", map[string]any{"file": "disk.raw.zst", "image_version": version})
}

// handleCloudImageSupport serves the support package tar for a stored set id.
func (s *Server) handleCloudImageSupport(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	id, ok := strings.CutSuffix(file, ".tar")
	if !ok || !supportIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	art, err := s.artifacts.GetByFilename(r.Context(), biz.SupportSetName(id))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.cloudMirror(w, r, art, id+".tar", map[string]any{"file": "support", "support_id": id})
}
