package biz

import (
	"context"
	"fmt"
	"io"
	"time"
)

// CloudImageState is the progress of one image version (004 data-model.md).
type CloudImageState string

const (
	CloudImageDownloading CloudImageState = "downloading"
	CloudImageVerifying   CloudImageState = "verifying"
	CloudImagePreparing   CloudImageState = "preparing"
	CloudImageReady       CloudImageState = "ready"
	CloudImageFailed      CloudImageState = "failed"
)

// CloudImage is what is known about one version of the Ubuntu cloud image.
type CloudImage struct {
	Release string
	Version string
	State   CloudImageState
	Error   string
	Source  PinSource
	// SourceSHA256 is the published hash of the qcow2 file. It is kept once
	// known: a version never changes its content.
	SourceSHA256 string
	DiskBytes    int64 // size of the unpacked disk
	SizeBytes    int64 // size of the stored file, 0 if there is none
	InUse        bool
	TriggeredBy  string
	UpdatedAt    time.Time
}

// CloudImageRepo stores the state of each image version.
type CloudImageRepo interface {
	CloudImageCatalog
	// GetCloudImage returns ErrEntityNotFound for an unknown version.
	GetCloudImage(ctx context.Context, release, version string) (*CloudImage, error)
	// SaveCloudImage creates or replaces the row; an empty SourceSHA256
	// keeps the recorded one.
	SaveCloudImage(ctx context.Context, img CloudImage) error
	// ListCloudImages returns every version, newest first, except images
	// whose file was deleted.
	ListCloudImages(ctx context.Context) ([]*CloudImage, error)
}

// CloudImageUpload is an image supplied by an operator.
type CloudImageUpload struct {
	Version    string
	Image      io.Reader // the qcow2 file
	Sums       []byte    // SHA256SUMS
	Signature  []byte    // SHA256SUMS.gpg
	UploadedBy string
}

// CloudImageFetcher mirrors images (bootfiles.CloudImageFetcher). Both calls
// check what they can at once and prepare the image in the background.
type CloudImageFetcher interface {
	Start(ctx context.Context, version, triggeredBy string) (resolved, state string, err error)
	Upload(ctx context.Context, in CloudImageUpload) (state string, err error)
}

// CloudImageStoredName is the stored name of an image.
func CloudImageStoredName(version string) string {
	return "ubuntu-noble-minimal-" + version + ".raw.zst"
}

// SupportSetName is the stored name of a support package set.
func SupportSetName(id string) string { return "ubuntu-noble-support-" + id + ".tar" }

// EnableCloudImages turns on mirroring of the Ubuntu cloud image.
func (u *ArtifactUsecase) EnableCloudImages(f CloudImageFetcher, repo CloudImageRepo) {
	u.cloudFetcher, u.cloudImages = f, repo
}

func cloudVersionError() error {
	return &ValidationError{Fields: map[string]string{"version": "must look like 20261211"}}
}

// FetchCloudImage starts mirroring an image; "" is the newest one.
func (u *ArtifactUsecase) FetchCloudImage(ctx context.Context, version, operator string) (string, string, error) {
	if version != "" && !ValidCloudImageVersion(version) {
		return "", "", cloudVersionError()
	}
	if u.cloudFetcher == nil {
		return "", "", fmt.Errorf("%w: cloud images are not configured", ErrUpstreamUnavailable)
	}
	if operator == "" {
		operator = "api"
	}
	return u.cloudFetcher.Start(ctx, version, operator)
}

// UploadCloudImage checks and stores an image supplied by an operator.
func (u *ArtifactUsecase) UploadCloudImage(ctx context.Context, in CloudImageUpload) (string, error) {
	if !ValidCloudImageVersion(in.Version) {
		return "", cloudVersionError()
	}
	if len(in.Sums) == 0 || len(in.Signature) == 0 {
		return "", fmt.Errorf("%w: SHA256SUMS and its signature are required", ErrSignatureInvalid)
	}
	if u.cloudFetcher == nil {
		return "", fmt.Errorf("%w: signature verification is not configured", ErrSignatureInvalid)
	}
	return u.cloudFetcher.Upload(ctx, in)
}

// ListCloudImages returns the known images, newest first.
func (u *ArtifactUsecase) ListCloudImages(ctx context.Context) ([]*CloudImage, error) {
	if u.cloudImages == nil {
		return nil, nil
	}
	images, err := u.cloudImages.ListCloudImages(ctx)
	if err != nil {
		return nil, err
	}
	for _, img := range images {
		if img.State != CloudImageReady {
			continue
		}
		key := ArtifactKey{OSFamily: OSUbuntuCloud, Release: img.Release, Version: img.Version}
		if img.InUse, err = u.repo.ReferencedBy(ctx, key, ArtifactCloudImage); err != nil {
			return nil, fmt.Errorf("check image references: %w", err)
		}
	}
	return images, nil
}
