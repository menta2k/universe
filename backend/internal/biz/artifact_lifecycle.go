package biz

import (
	"context"
	"crypto/sha1" // #nosec G505 -- Nebraska's package "hash" field is SHA-1; integrity rests on SHA-256
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
)

// FlatcarUpdatePayloadName is the upstream name of a version's update payload.
const FlatcarUpdatePayloadName = "flatcar_production_update.gz"

var sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ComposeFetchStarter checks a Compose version upstream and downloads it in
// the background (bootfiles.ComposeFetcher).
type ComposeFetchStarter interface {
	Start(ctx context.Context, version, triggeredBy string) (sha256, state string, err error)
}

// LifecycleArtifacts is the store view the 003 media need.
type LifecycleArtifacts interface {
	GetByKindVersion(ctx context.Context, kind ArtifactKind, version string) (*Artifact, error)
	ComposeReferenced(ctx context.Context, version string) (bool, error)
}

// LifecycleMedia wires the 003 media into the artifact use case.
type LifecycleMedia struct {
	Pins    MediaPinRepo
	Store   LifecycleArtifacts
	Compose ComposeFetchStarter // nil: Compose fetching is not configured
	// PublishUpdate places an uploaded update payload in the Nebraska
	// package directory (nil: not configured).
	PublishUpdate func(a *Artifact) error
	// IsPublished reports whether a version's package files are in the
	// Nebraska package directory (nil: not configured).
	IsPublished func(version string) bool
	// PackagesURL is the Nebraska package base URL shown to operators.
	PackagesURL string
}

// EnableLifecycle turns on update payload and Compose media (003).
func (u *ArtifactUsecase) EnableLifecycle(m LifecycleMedia) { u.lifecycle = &m }

func (u *ArtifactUsecase) lifecycleOrErr() (*LifecycleMedia, error) {
	if u.lifecycle == nil || u.lifecycle.Pins == nil || u.lifecycle.Store == nil {
		return nil, fmt.Errorf("%w: lifecycle media are not configured", ErrUpstreamUnavailable)
	}
	return u.lifecycle, nil
}

// FetchCompose validates version and starts its download.
func (u *ArtifactUsecase) FetchCompose(ctx context.Context, version, operator string) (string, string, error) {
	if !ValidComposeVersion(version) {
		return "", "", &ValidationError{Fields: map[string]string{"version": "must be x.y.z"}}
	}
	if u.lifecycle == nil || u.lifecycle.Compose == nil {
		return "", "", fmt.Errorf("%w: compose fetching is not configured", ErrUpstreamUnavailable)
	}
	if operator == "" {
		operator = "api"
	}
	return u.lifecycle.Compose.Start(ctx, version, operator)
}

// DeleteComposePin forgets a Compose version's pin; refused (ErrArtifactInUse)
// while a profile references the version.
func (u *ArtifactUsecase) DeleteComposePin(ctx context.Context, version string) error {
	m, err := u.lifecycleOrErr()
	if err != nil {
		return err
	}
	if !ValidComposeVersion(version) {
		return &ValidationError{Fields: map[string]string{"version": "must be x.y.z"}}
	}
	used, err := m.Store.ComposeReferenced(ctx, version)
	if err != nil {
		return fmt.Errorf("check compose references: %w", err)
	}
	if used {
		return ErrArtifactInUse
	}
	return m.Pins.Delete(ctx, ArtifactComposeSysext, version)
}

// PinnedUploadInput is an operator upload of an unsigned, pinned medium.
type PinnedUploadInput struct {
	Kind       ArtifactKind // flatcar_update | compose_sysext
	Release    string       // channel, for flatcar_update
	Version    string
	SHA256     string // declared hash (hex), required
	UploadedBy string
}

func (in PinnedUploadInput) validate() error {
	fields := map[string]string{}
	switch in.Kind {
	case ArtifactFlatcarUpdate:
		if !ValidFlatcarChannel(in.Release) {
			fields["release"] = "must be stable, beta or alpha"
		}
		if !ValidFlatcarVersion(in.Version) {
			fields["version"] = "must look like 4081.2.0"
		}
	case ArtifactComposeSysext:
		if !ValidComposeVersion(in.Version) {
			fields["version"] = "must be x.y.z"
		}
	default:
		fields["kind"] = "must be flatcar_update or compose_sysext"
	}
	if !sha256HexRe.MatchString(in.SHA256) {
		fields["sha256"] = "required: 64 lowercase hex characters"
	}
	if len(fields) > 0 {
		return &ValidationError{Fields: fields}
	}
	return nil
}

func (in PinnedUploadInput) meta() *Artifact {
	a := &Artifact{Kind: in.Kind, Version: in.Version, SHA256: in.SHA256, UploadedBy: in.UploadedBy}
	if in.Kind == ArtifactFlatcarUpdate {
		a.OSFamily, a.Release = OSFlatcar, in.Release
		a.Filename = FlatcarStoredName(in.Version, FlatcarUpdatePayloadName)
	} else {
		a.Filename = ComposeImageName(in.Version)
	}
	return a
}

// UploadPinned stores an operator-supplied update payload or Compose image.
// The content must match the declared hash and, when the version is already
// pinned, the pin; with no pin yet the upload creates it (source=uploaded).
func (u *ArtifactUsecase) UploadPinned(ctx context.Context, in PinnedUploadInput, content io.Reader) (*Artifact, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	m, err := u.lifecycleOrErr()
	if err != nil {
		return nil, err
	}
	detail := map[string]any{"kind": string(in.Kind), "version": in.Version,
		"triggered_by": "upload:" + in.UploadedBy}
	saved, err := u.savePinned(ctx, m, in, content)
	if err != nil {
		detail["error"] = err.Error()
		u.record(ctx, OutcomeError, detail)
		return nil, err
	}
	if in.Kind == ArtifactFlatcarUpdate && m.PublishUpdate != nil {
		if err := m.PublishUpdate(saved); err != nil {
			u.log.Error("publish uploaded update payload", "version", in.Version, "err", err)
		}
	}
	detail["sha256"] = saved.SHA256
	u.record(ctx, OutcomeOK, detail)
	return saved, nil
}

func (u *ArtifactUsecase) savePinned(ctx context.Context, m *LifecycleMedia, in PinnedUploadInput, content io.Reader) (*Artifact, error) {
	pin, err := m.Pins.Get(ctx, in.Kind, in.Version)
	switch {
	case err == nil && pin.SHA256 != in.SHA256:
		return nil, ErrPinMismatch
	case err != nil && !errors.Is(err, ErrEntityNotFound):
		return nil, err
	}
	saved, err := u.repo.Save(ctx, in.meta(), content) // the store rejects a differing hash
	if err != nil {
		return nil, fmt.Errorf("save artifact: %w", err)
	}
	if _, err := m.Pins.Pin(ctx, MediaPin{Kind: in.Kind, Version: in.Version, SHA256: saved.SHA256,
		Source: PinUploaded, PinnedBy: in.UploadedBy}); err != nil {
		// A concurrent upload pinned another hash first: keep the store
		// consistent with the pin.
		if derr := u.repo.Delete(ctx, saved.ID); derr != nil {
			u.log.Error("roll back unpinned upload", "err", derr)
		}
		return nil, err
	}
	return saved, nil
}

// guardLifecycleDelete refuses to delete a Compose image a profile uses.
// Update payloads are never needed by an install and may always go.
func (u *ArtifactUsecase) guardLifecycleDelete(ctx context.Context, a *Artifact) (handled bool, err error) {
	switch a.Kind {
	case ArtifactFlatcarUpdate:
		return true, nil
	case ArtifactComposeSysext:
		if u.lifecycle == nil || u.lifecycle.Store == nil {
			return true, nil
		}
		used, err := u.lifecycle.Store.ComposeReferenced(ctx, a.Version)
		if err != nil {
			return true, fmt.Errorf("check compose references: %w", err)
		}
		if used {
			return true, ErrArtifactInUse
		}
		return true, nil
	}
	return false, nil
}

// UpdatePackage holds the values Nebraska's "Add Package" form needs.
type UpdatePackage struct {
	Version   string `json:"version"`
	Channel   string `json:"channel,omitempty"`
	URL       string `json:"url,omitempty"`
	Filename  string `json:"filename"`
	Size      int64  `json:"size"`
	Hash      string `json:"hash"`   // base64 SHA-1
	SHA256    string `json:"sha256"` // base64 SHA-256
	Published bool   `json:"-"`
}

// UpdatePackageName is the name a payload is published under for Nebraska.
func UpdatePackageName(version string) string { return "flatcar-amd64-" + version + ".gz" }

// DescribeUpdatePackage hashes a payload into its Nebraska package values.
func DescribeUpdatePackage(r io.Reader, version string) (UpdatePackage, error) {
	s1, s256 := sha1.New(), sha256.New() // #nosec G401 -- see import note
	n, err := io.Copy(io.MultiWriter(s1, s256), r)
	if err != nil {
		return UpdatePackage{}, err
	}
	return UpdatePackage{Version: version, Filename: UpdatePackageName(version), Size: n,
		Hash:   base64.StdEncoding.EncodeToString(s1.Sum(nil)),
		SHA256: base64.StdEncoding.EncodeToString(s256.Sum(nil))}, nil
}

// GetUpdatePackage returns a mirrored payload's Nebraska package values.
func (u *ArtifactUsecase) GetUpdatePackage(ctx context.Context, version string) (*UpdatePackage, error) {
	if !ValidFlatcarVersion(version) {
		return nil, &ValidationError{Fields: map[string]string{"version": "must look like 4081.2.0"}}
	}
	m, err := u.lifecycleOrErr()
	if err != nil {
		return nil, err
	}
	a, err := m.Store.GetByKindVersion(ctx, ArtifactFlatcarUpdate, version)
	if err != nil {
		return nil, err
	}
	rc, err := u.repo.Open(ctx, a)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	pkg, err := DescribeUpdatePackage(rc, version)
	if err != nil {
		return nil, err
	}
	if sum, _ := hex.DecodeString(a.SHA256); base64.StdEncoding.EncodeToString(sum) != pkg.SHA256 {
		return nil, fmt.Errorf("stored update payload %s changed on disk: %w", version, ErrPinMismatch)
	}
	pkg.Channel, pkg.URL = a.Release, m.PackagesURL
	pkg.Published = m.IsPublished != nil && m.IsPublished(version)
	return &pkg, nil
}
