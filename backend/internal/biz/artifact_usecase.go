package biz

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"regexp"
)

// artifactNameRe mirrors the store-side filename charset guard so the usecase
// can fail fast with a field-scoped error before touching disk (FR-017).
var artifactNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// ArtifactUsecase implements the full artifact lifecycle: validated upload,
// listing, reference-guarded deletion, and unified transfer history.
type ArtifactUsecase struct {
	repo      ArtifactRepo
	transfers TransferReader
	log       *slog.Logger
	// verifier and events are set by EnableFlatcarUploads; without a verifier
	// every Flatcar upload is refused.
	verifier  SignatureVerifier
	events    *EventRecorder
	fetcher   FlatcarFetchStarter
	lifecycle *LifecycleMedia
	// cloudFetcher and cloudImages are set by EnableCloudImages (004).
	cloudFetcher CloudImageFetcher
	cloudImages  CloudImageRepo
}

// EnableFlatcarUploads wires the signature verifier (and event recorder for
// media_verify evidence) that gate operator uploads of Flatcar files.
func (u *ArtifactUsecase) EnableFlatcarUploads(v SignatureVerifier, events *EventRecorder) {
	u.verifier = v
	u.events = events
}

// NewArtifactUsecase wires the repo and (optional) transfer reader. The
// transfer reader may be nil in unit tests that never call ListTransfers.
func NewArtifactUsecase(repo ArtifactRepo, transfers TransferReader, log *slog.Logger) *ArtifactUsecase {
	return &ArtifactUsecase{repo: repo, transfers: transfers, log: log}
}

// UploadInput is the validated metadata for an artifact upload/replace.
type UploadInput struct {
	Kind          ArtifactKind
	UbuntuRelease UbuntuRelease
	Filename      string
	UploadedBy    string
}

func (in UploadInput) validate() error {
	fields := map[string]string{}
	switch in.Kind {
	case ArtifactKernel, ArtifactInitrd, ArtifactIPXEBin, ArtifactOther:
	default:
		fields["kind"] = "must be kernel, initrd, ipxe_bin or other"
	}
	if in.Kind == ArtifactKernel || in.Kind == ArtifactInitrd {
		switch in.UbuntuRelease {
		case ReleaseJammy, ReleaseNoble:
		default:
			fields["ubuntu_release"] = "kernel and initrd require a valid ubuntu_release"
		}
	}
	if in.UbuntuRelease != "" {
		switch in.UbuntuRelease {
		case ReleaseJammy, ReleaseNoble:
		default:
			fields["ubuntu_release"] = "must be jammy or noble"
		}
	}
	if in.Filename == "" {
		fields["filename"] = "filename is required"
	} else if !artifactNameRe.MatchString(in.Filename) {
		fields["filename"] = "letters, digits, dot, dash and underscore only"
	}
	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

// Upload validates metadata then streams content through the repo, which caps
// size and computes the sha256. Returns the persisted artifact.
func (u *ArtifactUsecase) Upload(ctx context.Context, in UploadInput, content io.Reader) (*Artifact, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	meta := &Artifact{
		Kind:          in.Kind,
		UbuntuRelease: in.UbuntuRelease,
		Release:       string(in.UbuntuRelease),
		Filename:      in.Filename,
		UploadedBy:    in.UploadedBy,
	}
	if in.UbuntuRelease != "" {
		meta.OSFamily = OSUbuntu
	}
	saved, err := u.repo.Save(ctx, meta, content)
	if err != nil {
		return nil, fmt.Errorf("save artifact: %w", err)
	}
	return saved, nil
}

// Delete removes an artifact, refusing to delete a kernel/initrd still needed
// by a profile's release set (returns ErrArtifactInUse).
func (u *ArtifactUsecase) Delete(ctx context.Context, id string) error {
	a, err := u.repo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if handled, err := u.guardLifecycleDelete(ctx, a); err != nil {
		return err
	} else if handled {
		return u.deleteArtifact(ctx, id)
	}
	if key, scoped := a.key(); scoped && a.Kind != ArtifactIPXEBin && a.Kind != ArtifactOther {
		used, err := u.repo.ReferencedBy(ctx, key, a.Kind)
		if err != nil {
			return fmt.Errorf("check artifact references: %w", err)
		}
		if used {
			return ErrArtifactInUse
		}
	}
	return u.deleteArtifact(ctx, id)
}

func (u *ArtifactUsecase) deleteArtifact(ctx context.Context, id string) error {
	if err := u.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("delete artifact: %w", err)
	}
	return nil
}

// Get fetches one artifact by ID.
func (u *ArtifactUsecase) Get(ctx context.Context, id string) (*Artifact, error) {
	return u.repo.GetByID(ctx, id)
}

// List returns a page of artifacts ordered by filename.
func (u *ArtifactUsecase) List(ctx context.Context, page, pageSize int) ([]*Artifact, int64, error) {
	return u.repo.List(ctx, page, pageSize)
}

// ListTransfers returns unified TFTP/HTTP transfer history, newest first.
func (u *ArtifactUsecase) ListTransfers(ctx context.Context, filename string, page, pageSize int) ([]Transfer, int64, error) {
	return u.transfers.ListTransfers(ctx, filename, page, pageSize)
}

// FlatcarUploadInput is the metadata of an operator upload of a Flatcar file.
type FlatcarUploadInput struct {
	Kind       ArtifactKind // kernel | initrd | flatcar_image
	Release    string       // channel the file belongs to
	Version    string
	UploadedBy string
}

func (in FlatcarUploadInput) validate() error {
	fields := map[string]string{}
	switch in.Kind {
	case ArtifactKernel, ArtifactInitrd, ArtifactFlatcarImage:
	default:
		fields["kind"] = "flatcar uploads must be kernel, initrd or flatcar_image"
	}
	if err := ValidateRelease(OSFlatcar, in.Release); err != nil {
		fields["release"] = "must be stable, beta or alpha"
	}
	if !ValidFlatcarVersion(in.Version) {
		fields["version"] = "must look like 4081.2.0"
	}
	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

// UploadFlatcar verifies content against its detached signature before
// storing anything (C3). The file is stored under its canonical name
// (flatcar-<version>-<upstream name>); for the install image the signature is
// stored too, since flatcar-install fetches it from the mirror.
func (u *ArtifactUsecase) UploadFlatcar(ctx context.Context, in FlatcarUploadInput, content io.ReadSeeker, sig []byte) (*Artifact, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	upstream := FlatcarUpstreamName(in.Kind)
	detail := map[string]any{
		"channel": in.Release, "version": in.Version, "file": upstream,
		"triggered_by": "upload:" + in.UploadedBy,
	}
	if err := u.verifyUpload(content, sig); err != nil {
		detail["error"] = err.Error()
		u.record(ctx, OutcomeError, detail)
		return nil, err
	}
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("rewind upload: %w", err)
	}
	meta := &Artifact{
		Kind: in.Kind, OSFamily: OSFlatcar, Release: in.Release, Version: in.Version,
		Filename: FlatcarStoredName(in.Version, upstream), UploadedBy: in.UploadedBy,
	}
	saved, err := u.repo.Save(ctx, meta, content)
	if err != nil {
		return nil, fmt.Errorf("save artifact: %w", err)
	}
	if in.Kind == ArtifactFlatcarImage {
		sigMeta := &Artifact{
			Kind: ArtifactSignature, OSFamily: OSFlatcar, Release: in.Release, Version: in.Version,
			Filename:   FlatcarStoredName(in.Version, FlatcarUpstreamName(ArtifactSignature)),
			UploadedBy: in.UploadedBy,
		}
		if _, err := u.repo.Save(ctx, sigMeta, bytes.NewReader(sig)); err != nil {
			if derr := u.repo.Delete(ctx, saved.ID); derr != nil {
				u.log.Error("rollback flatcar image after signature save failure", "err", derr)
			}
			return nil, fmt.Errorf("save signature: %w", err)
		}
	}
	u.record(ctx, OutcomeOK, detail)
	return saved, nil
}

func (u *ArtifactUsecase) verifyUpload(content io.ReadSeeker, sig []byte) error {
	if u.verifier == nil {
		return fmt.Errorf("%w: signature verification is not configured", ErrSignatureInvalid)
	}
	if len(sig) == 0 {
		return fmt.Errorf("%w: a detached signature part is required", ErrSignatureInvalid)
	}
	if err := u.verifier.Verify(content, bytes.NewReader(sig)); err != nil {
		return fmt.Errorf("%w: %v", ErrSignatureInvalid, err)
	}
	return nil
}

func (u *ArtifactUsecase) record(ctx context.Context, outcome Outcome, detail map[string]any) {
	if u.events == nil {
		return
	}
	u.events.Record(ctx, Event{Phase: PhaseMediaVerify, Outcome: outcome, Detail: detail})
}

// FlatcarFetchStarter resolves a Flatcar version and fetches its set in the
// background (bootfiles.FlatcarFetcher).
type FlatcarFetchStarter interface {
	Start(ctx context.Context, channel, version, triggeredBy string) (resolved, state string, err error)
}

// EnableFlatcarFetch turns on operator-requested Flatcar fetches.
func (u *ArtifactUsecase) EnableFlatcarFetch(f FlatcarFetchStarter) { u.fetcher = f }

// FetchFlatcar validates the request, resolves the version synchronously and
// starts the download (contracts/admin-api.md). It returns the resolved
// version and the fetch state.
func (u *ArtifactUsecase) FetchFlatcar(ctx context.Context, channel, version, operator string) (string, string, error) {
	fields := map[string]string{}
	if !ValidFlatcarChannel(channel) {
		fields["channel"] = "must be stable, beta or alpha"
	}
	if version != "" && !ValidFlatcarVersion(version) {
		fields["version"] = "must look like 4459.2.4"
	}
	if len(fields) > 0 {
		return "", "", &ValidationError{Fields: fields}
	}
	if u.fetcher == nil {
		return "", "", fmt.Errorf("%w: flatcar fetching is not configured", ErrUpstreamUnavailable)
	}
	if operator == "" {
		operator = "api"
	}
	return u.fetcher.Start(ctx, channel, version, operator)
}
