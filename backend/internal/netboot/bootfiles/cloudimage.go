package bootfiles

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
)

// Mirror of the Ubuntu minimal cloud image (004, research R2 and R3).
const (
	defaultCloudImageBase = "https://cloud-images.ubuntu.com/minimal/releases"
	cloudImageRelease     = string(biz.ReleaseNoble)
	cloudImageFile        = "ubuntu-24.04-minimal-cloudimg-amd64.img"
	cloudManifestFile     = "ubuntu-24.04-minimal-cloudimg-amd64.manifest"
	maxCloudImage         = 4 << 30
	maxCloudListing       = 4 << 20
	stateWriteTimeout     = 10 * time.Second
)

var cloudVersionLinkRe = regexp.MustCompile(`href="release-([0-9]{8}(?:\.[0-9]+)?)/?"`)

// CloudImageStates stores the state of each version.
type CloudImageStates interface {
	GetCloudImage(ctx context.Context, release, version string) (*biz.CloudImage, error)
	SaveCloudImage(ctx context.Context, img biz.CloudImage) error
}

// SupportRefresher stores the packages that fit an image (AptMirror).
type SupportRefresher interface {
	Refresh(ctx context.Context, image map[string]string, by string) (string, error)
}

// CloudImageConfig configures the fetcher.
type CloudImageConfig struct {
	// BaseURL holds <release>/release-<version>/. It must be https, because
	// the signed file does not name the version.
	BaseURL string
	TempDir string
	Client  *http.Client
}

// CloudImageFetcher downloads, verifies and converts Ubuntu cloud images, one
// at a time, and keeps their support packages up to date.
type CloudImageFetcher struct {
	httpFetch
	store    SupportStore
	states   CloudImageStates
	verifier SignatureVerifier
	support  SupportRefresher
	events   *biz.EventRecorder
	base     string
	tmp      string
	log      *slog.Logger
	slot     chan struct{} // held while working

	mu       sync.Mutex
	inflight map[string]bool
}

// NewCloudImageFetcher validates cfg and returns a fetcher.
func NewCloudImageFetcher(store SupportStore, states CloudImageStates, verifier SignatureVerifier,
	support SupportRefresher, events *biz.EventRecorder, cfg CloudImageConfig, log *slog.Logger,
) (*CloudImageFetcher, error) {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = defaultCloudImageBase
	}
	if !strings.HasPrefix(base, "https://") {
		return nil, fmt.Errorf("cloud image base_url must be https: %q", base)
	}
	if store == nil || states == nil || verifier == nil || support == nil {
		return nil, errors.New("cloud image fetcher is incomplete")
	}
	return &CloudImageFetcher{httpFetch: newHTTPFetch(cfg.Client), store: store, states: states, verifier: verifier,
		support: support, events: events, base: base + "/" + cloudImageRelease + "/", tmp: cfg.TempDir, log: log,
		slot: make(chan struct{}, 1), inflight: map[string]bool{}}, nil
}

// cloudJob is a claimed version with its verified checksums.
type cloudJob struct {
	img  biz.CloudImage
	sums []byte
	// stored means that only the support packages need a refresh.
	stored bool
}

// Ensure mirrors version ("" = newest) and the support packages; it blocks.
func (f *CloudImageFetcher) Ensure(ctx context.Context, version, by string) (string, string, error) {
	job, state, err := f.prepare(ctx, version, by)
	if err != nil || job == nil {
		return version, state, err
	}
	if err := f.run(ctx, job); err != nil {
		return job.img.Version, "", err
	}
	if job.stored {
		return job.img.Version, StateAlreadyPresent, nil
	}
	return job.img.Version, StateFetched, nil
}

// Start checks the version and its signature now, and does the rest in the
// background.
func (f *CloudImageFetcher) Start(ctx context.Context, version, by string) (string, string, error) {
	job, state, err := f.prepare(ctx, version, by)
	if err != nil {
		return version, "", err
	}
	if job == nil {
		return version, state, nil
	}
	resolved := job.img.Version
	f.background(ctx, resolved, func(bg context.Context) error { return f.run(bg, job) })
	if job.stored {
		return resolved, StateAlreadyPresent, nil
	}
	return resolved, StateAccepted, nil
}

func (f *CloudImageFetcher) background(ctx context.Context, version string, work func(context.Context) error) {
	go func() {
		if err := work(context.WithoutCancel(ctx)); err != nil {
			f.log.Error("cloud image", "version", version, "err", err)
		}
	}()
}

// prepare resolves and claims a version and checks its signature. A nil job
// without an error means that the version is already being worked on.
func (f *CloudImageFetcher) prepare(ctx context.Context, version, by string) (*cloudJob, string, error) {
	if version == "" {
		var err error
		if version, err = f.newest(ctx); err != nil {
			return nil, "", err
		}
	}
	if !biz.ValidCloudImageVersion(version) {
		return nil, "", fmt.Errorf("invalid cloud image version %q", version)
	}
	if !f.claim(version) {
		return nil, StateInProgress, nil
	}
	job, err := f.inspect(ctx, version, by)
	if err != nil {
		f.release(version)
		return nil, "", err
	}
	return job, "", nil
}

func (f *CloudImageFetcher) inspect(ctx context.Context, version, by string) (*cloudJob, error) {
	job := &cloudJob{img: biz.CloudImage{Release: cloudImageRelease, Version: version, Source: biz.PinFetched,
		State: biz.CloudImageDownloading, TriggeredBy: by}}
	known, stored, err := f.known(ctx, version)
	if err != nil {
		return nil, err
	}
	job.stored = stored
	if job.sums, err = f.signedSums(ctx, version); err != nil {
		if stored {
			return nil, err
		}
		return nil, f.fail(ctx, job.img, biz.PhaseMediaVerify, err)
	}
	if stored {
		return job, nil
	}
	if job.img.SourceSHA256, err = checkPublished(job.sums, known); err != nil {
		job.img.SourceSHA256 = known
		return nil, f.fail(ctx, job.img, biz.PhaseMediaVerify, err)
	}
	return job, f.states.SaveCloudImage(ctx, job.img)
}

// known returns the recorded hash of version, and whether the image is ready
// and its file exists.
func (f *CloudImageFetcher) known(ctx context.Context, version string) (string, bool, error) {
	img, err := f.states.GetCloudImage(ctx, cloudImageRelease, version)
	if errors.Is(err, biz.ErrEntityNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	_, err = f.store.GetByFilename(ctx, biz.CloudImageStoredName(version))
	if err != nil && !errors.Is(err, biz.ErrEntityNotFound) {
		return "", false, err
	}
	return img.SourceSHA256, err == nil && img.State == biz.CloudImageReady, nil
}

// checkPublished returns the listed hash of the image. It must equal the hash
// recorded earlier, if there is one.
func checkPublished(sums []byte, known string) (string, error) {
	want, err := lookupSHA256(sums, cloudImageFile)
	if err != nil {
		return "", err
	}
	if known != "" && known != want {
		return "", fmt.Errorf("SHA256SUMS differs from the hash recorded for this version: %w", biz.ErrPinMismatch)
	}
	return want, nil
}

// newest returns the highest version that Ubuntu lists.
func (f *CloudImageFetcher) newest(ctx context.Context) (string, error) {
	page, err := f.get(ctx, f.base, maxCloudListing)
	if err != nil {
		return "", err
	}
	best := ""
	for _, m := range cloudVersionLinkRe.FindAllSubmatch(page, -1) {
		if v := string(m[1]); best == "" || biz.CompareCloudImageVersions(v, best) > 0 {
			best = v
		}
	}
	if best == "" {
		return "", fmt.Errorf("%w: no cloud image is listed", biz.ErrUpstreamUnavailable)
	}
	return best, nil
}

func (f *CloudImageFetcher) dir(version string) string { return f.base + "release-" + version + "/" }

func (f *CloudImageFetcher) signedSums(ctx context.Context, version string) ([]byte, error) {
	sums, err := f.get(ctx, f.dir(version)+"SHA256SUMS", maxSumsFile)
	if err != nil {
		return nil, err
	}
	sig, err := f.get(ctx, f.dir(version)+"SHA256SUMS.gpg", maxSignature)
	if err != nil {
		return nil, err
	}
	return sums, f.verifySums(sums, sig)
}

func (f *CloudImageFetcher) verifySums(sums, sig []byte) error {
	if err := f.verifier.Verify(bytes.NewReader(sums), bytes.NewReader(sig)); err != nil {
		return fmt.Errorf("SHA256SUMS: %w: %v", biz.ErrSignatureInvalid, err)
	}
	return nil
}

// run does the slow part of a claimed job.
func (f *CloudImageFetcher) run(ctx context.Context, job *cloudJob) error {
	defer f.release(job.img.Version)
	return f.exclusive(ctx, func(ctx context.Context) error {
		if !job.stored {
			if err := f.download(ctx, job.img); err != nil {
				return err
			}
		}
		manifest, err := f.manifest(ctx, job)
		if err != nil {
			return fmt.Errorf("image manifest: %w", err)
		}
		if _, err := f.support.Refresh(ctx, manifest, job.img.TriggeredBy); err != nil {
			return fmt.Errorf("support packages: %w", err)
		}
		return nil
	})
}

// exclusive waits for other work to finish, then runs work with a time limit.
func (f *CloudImageFetcher) exclusive(ctx context.Context, work func(context.Context) error) error {
	select {
	case f.slot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-f.slot }()
	ctx, cancel := context.WithTimeout(ctx, backgroundTimeout)
	defer cancel()
	return work(ctx)
}

func (f *CloudImageFetcher) download(ctx context.Context, img biz.CloudImage) error {
	dir, err := os.MkdirTemp(f.tmp, "image-")
	if err != nil {
		return f.fail(ctx, img, biz.PhaseMediaVerify, fmt.Errorf("temp dir: %w", err))
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, cloudImageFile)
	got, err := f.downloadHashed(ctx, f.dir(img.Version)+cloudImageFile, file, maxCloudImage)
	if err != nil {
		return f.fail(ctx, img, biz.PhaseMediaVerify, err)
	}
	return f.finish(ctx, img, file, got)
}

// finish compares the hash of a complete file, converts and stores it.
func (f *CloudImageFetcher) finish(ctx context.Context, img biz.CloudImage, file, got string) error {
	if got != img.SourceSHA256 {
		return f.fail(ctx, img, biz.PhaseMediaVerify,
			fmt.Errorf("%s: %w (does not match SHA256SUMS)", cloudImageFile, biz.ErrPinMismatch))
	}
	img.State = biz.CloudImagePreparing
	if err := f.states.SaveCloudImage(ctx, img); err != nil {
		return f.fail(ctx, img, biz.PhaseMediaPrepare, err)
	}
	f.record(ctx, img, biz.PhaseMediaVerify, nil)
	disk, err := f.convert(ctx, img, file)
	if err != nil {
		return f.fail(ctx, img, biz.PhaseMediaPrepare, err)
	}
	img.State, img.DiskBytes = biz.CloudImageReady, disk
	if err := f.states.SaveCloudImage(ctx, img); err != nil {
		return f.fail(ctx, img, biz.PhaseMediaPrepare, err)
	}
	f.record(ctx, img, biz.PhaseMediaPrepare, nil)
	f.log.Info("cloud image ready", "version", img.Version, "by", img.TriggeredBy)
	return nil
}

// convert streams the converted disk into the store and returns its size.
func (f *CloudImageFetcher) convert(ctx context.Context, img biz.CloudImage, file string) (int64, error) {
	src, err := os.Open(file) // #nosec G304 -- our temp file
	if err != nil {
		return 0, err
	}
	defer func() { _ = src.Close() }()
	info, err := src.Stat()
	if err != nil {
		return 0, err
	}
	r, w := io.Pipe()
	var disk int64
	done := make(chan struct{})
	go func() {
		defer close(done)
		n, err := ConvertQcow2(ctx, src, info.Size(), w)
		disk = n
		_ = w.CloseWithError(err)
	}()
	_, err = f.store.Save(ctx, &biz.Artifact{Kind: biz.ArtifactCloudImage, OSFamily: biz.OSUbuntuCloud,
		Release: img.Release, Version: img.Version, Filename: biz.CloudImageStoredName(img.Version),
		UploadedBy: img.TriggeredBy}, r)
	_ = r.Close() // stops the conversion if Save gave up early
	<-done
	if err != nil {
		return 0, fmt.Errorf("prepare image: %w", err)
	}
	return disk, nil
}

// Upload verifies an image supplied by an operator and prepares it in the
// background. It returns the state, as Start does.
func (f *CloudImageFetcher) Upload(ctx context.Context, in biz.CloudImageUpload) (string, error) {
	if !f.claim(in.Version) {
		return StateInProgress, nil
	}
	img := biz.CloudImage{Release: cloudImageRelease, Version: in.Version, Source: biz.PinUploaded,
		State: biz.CloudImageVerifying, TriggeredBy: in.UploadedBy}
	dir, file, err := f.receive(ctx, in, &img)
	if err != nil || dir == "" {
		f.release(in.Version)
		if err != nil {
			f.record(ctx, img, biz.PhaseMediaVerify, err)
			return "", err
		}
		return StateAlreadyPresent, nil
	}
	f.background(ctx, in.Version, func(bg context.Context) error {
		defer f.release(in.Version)
		defer func() { _ = os.RemoveAll(dir) }()
		return f.exclusive(bg, func(ctx context.Context) error { return f.finish(ctx, img, file, img.SourceSHA256) })
	})
	return StateAccepted, nil
}

// receive checks an upload and copies it, since the request's own file is
// gone once the request ends. An empty dir means that the image is stored.
func (f *CloudImageFetcher) receive(ctx context.Context, in biz.CloudImageUpload, img *biz.CloudImage) (dir, file string, err error) {
	if err := f.verifySums(in.Sums, in.Signature); err != nil {
		return "", "", err
	}
	known, stored, err := f.known(ctx, in.Version)
	if err != nil {
		return "", "", err
	}
	if img.SourceSHA256, err = checkPublished(in.Sums, known); err != nil || stored {
		return "", "", err
	}
	if dir, err = os.MkdirTemp(f.tmp, "upload-"); err != nil {
		return "", "", fmt.Errorf("temp dir: %w", err)
	}
	file = filepath.Join(dir, cloudImageFile)
	got, err := copyHashed(ctx, file, in.Image)
	if err == nil && got != img.SourceSHA256 {
		err = fmt.Errorf("the file does not match SHA256SUMS: %w", biz.ErrPinMismatch)
	}
	if err == nil {
		err = f.states.SaveCloudImage(ctx, *img)
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", "", err
	}
	return dir, file, nil
}

func copyHashed(ctx context.Context, path string, r io.Reader) (string, error) {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- our temp dir
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(ctxReader{ctx, r}, maxCloudImage+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxCloudImage {
		err = errors.New("image is too large")
	}
	return hex.EncodeToString(h.Sum(nil)), err
}

// manifest returns the packages of an image, name to version.
func (f *CloudImageFetcher) manifest(ctx context.Context, job *cloudJob) (map[string]string, error) {
	want, err := lookupSHA256(job.sums, cloudManifestFile)
	if err != nil {
		return nil, err
	}
	raw, err := f.get(ctx, f.dir(job.img.Version)+cloudManifestFile, maxCloudListing)
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != want {
		return nil, biz.ErrPinMismatch
	}
	pkgs := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			name, _, _ := strings.Cut(fields[0], ":")
			pkgs[name] = fields[1]
		}
	}
	return pkgs, nil
}

// fail records why img could not be mirrored and returns err. An unreachable
// server before anything is known about a version leaves no entry behind.
func (f *CloudImageFetcher) fail(ctx context.Context, img biz.CloudImage, phase biz.Phase, err error) error {
	if img.SourceSHA256 == "" && errors.Is(err, biz.ErrUpstreamUnavailable) {
		return err
	}
	img.State, img.Error = biz.CloudImageFailed, err.Error()
	// The reason must be stored even if ctx has ended.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stateWriteTimeout)
	defer cancel()
	if serr := f.states.SaveCloudImage(sctx, img); serr != nil {
		f.log.Error("record cloud image failure", "version", img.Version, "err", serr)
	}
	f.record(sctx, img, phase, err)
	return err
}

func (f *CloudImageFetcher) record(ctx context.Context, img biz.CloudImage, phase biz.Phase, err error) {
	if f.events == nil {
		return
	}
	detail := map[string]any{"kind": string(biz.ArtifactCloudImage), "os_family": string(biz.OSUbuntuCloud),
		"version": img.Version, "file": cloudImageFile, "triggered_by": img.TriggeredBy}
	outcome := biz.OutcomeOK
	if err != nil {
		outcome, detail["error"] = biz.OutcomeError, err.Error()
	}
	f.events.Record(ctx, biz.Event{Phase: phase, Outcome: outcome, Detail: detail})
}

func (f *CloudImageFetcher) claim(version string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.inflight[version] {
		return false
	}
	f.inflight[version] = true
	return true
}

func (f *CloudImageFetcher) release(version string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.inflight, version)
}
