package biz

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// ArtifactKind mirrors the artifact_kind SQL enum.
type ArtifactKind string

const (
	ArtifactKernel  ArtifactKind = "kernel"
	ArtifactInitrd  ArtifactKind = "initrd"
	ArtifactIPXEBin ArtifactKind = "ipxe_bin"
	ArtifactOther   ArtifactKind = "other"
	// ArtifactFlatcarImage is flatcar_production_image.bin.bz2 (002-flatcar).
	ArtifactFlatcarImage ArtifactKind = "flatcar_image"
	// ArtifactSignature is the detached OpenPGP signature of the install image,
	// served next to it for flatcar-install's own check.
	ArtifactSignature ArtifactKind = "signature"
	// ArtifactFlatcarUpdate is the Omaha update payload served by Nebraska
	// (flatcar_production_update.gz), pinned by SHA-256 (003).
	ArtifactFlatcarUpdate ArtifactKind = "flatcar_update"
	// ArtifactComposeSysext is a docker-compose systemd-sysext image, pinned
	// by SHA-256 (003).
	ArtifactComposeSysext ArtifactKind = "compose_sysext"
	// ArtifactCloudImage is the disk of an Ubuntu cloud image, compressed
	// with zstd (004).
	ArtifactCloudImage ArtifactKind = "cloud_image"
	// ArtifactSupportPackages is a tar of the packages added to a cloud
	// image: firewall and guest agent (004).
	ArtifactSupportPackages ArtifactKind = "support_packages"
)

// PinSource records how a media pin was first established.
type PinSource string

const (
	PinFetched  PinSource = "fetched"
	PinUploaded PinSource = "uploaded"
)

// MediaPin is the trust-on-first-use hash of an unsigned upstream file.
type MediaPin struct {
	Kind     ArtifactKind
	Version  string
	SHA256   string
	Source   PinSource
	PinnedBy string
	PinnedAt time.Time
}

// ComposeImageName is the upstream (and stored) name of a Compose sysext.
func ComposeImageName(version string) string { return "docker-compose-" + version + "-x86-64.raw" }

// ErrPinMismatch means content differs from the hash pinned for its version.
var ErrPinMismatch = errors.New("hash mismatch")

// MediaPinRepo stores media pins. Pin is insert-only: pinning a version that
// already has a different hash returns ErrPinMismatch.
type MediaPinRepo interface {
	Get(ctx context.Context, kind ArtifactKind, version string) (*MediaPin, error)
	Pin(ctx context.Context, p MediaPin) (*MediaPin, error)
	Delete(ctx context.Context, kind ArtifactKind, version string) error
	Versions(ctx context.Context, kind ArtifactKind) ([]string, error)
}

// FlatcarArtifactKinds is the complete per-version Flatcar set.
var FlatcarArtifactKinds = []ArtifactKind{ArtifactKernel, ArtifactInitrd, ArtifactFlatcarImage, ArtifactSignature}

// ArtifactKey identifies the boot-file set a profile needs: an Ubuntu release,
// or a Flatcar version (matched by version alone, whatever channel fetched it).
type ArtifactKey struct {
	OSFamily OSFamily
	Release  string // ubuntu codename, or the flatcar channel it was fetched for
	Version  string // flatcar version; empty for ubuntu
}

// BootPath is the {key} segment of /boot/file/{key}/{kind}.
func (k ArtifactKey) BootPath() string {
	switch k.OSFamily {
	case OSFlatcar:
		return "flatcar-" + k.Version
	case OSUbuntu, "":
		return k.Release
	}
	return "" // no kernel and initrd of its own
}

// ParseBootKey parses a BootPath segment back into a key.
func ParseBootKey(s string) (ArtifactKey, error) {
	if v, ok := strings.CutPrefix(s, "flatcar-"); ok {
		if !ValidFlatcarVersion(v) {
			return ArtifactKey{}, fmt.Errorf("invalid flatcar version %q", v)
		}
		return ArtifactKey{OSFamily: OSFlatcar, Version: v}, nil
	}
	if err := ValidateRelease(OSUbuntu, s); err != nil {
		return ArtifactKey{}, fmt.Errorf("invalid boot key %q", s)
	}
	return ArtifactKey{OSFamily: OSUbuntu, Release: s}, nil
}

// key returns the artifact's boot-file key, and false for unscoped files.
// Rows without an explicit family but with an Ubuntu release are Ubuntu.
func (a *Artifact) key() (ArtifactKey, bool) {
	switch {
	case a.OSFamily == OSFlatcar:
		return ArtifactKey{OSFamily: OSFlatcar, Release: a.Release, Version: a.Version}, true
	case a.OSFamily == OSUbuntuCloud:
		return ArtifactKey{OSFamily: OSUbuntuCloud, Release: a.Release, Version: a.Version}, true
	case a.OSFamily == OSUbuntu || a.UbuntuRelease != "":
		rel := a.Release
		if rel == "" {
			rel = string(a.UbuntuRelease)
		}
		return ArtifactKey{OSFamily: OSUbuntu, Release: rel}, true
	}
	return ArtifactKey{}, false
}

// FlatcarStoredName is the stored filename of an upstream Flatcar file; the
// version prefix keeps filenames unique across versions.
func FlatcarStoredName(version, upstream string) string {
	return "flatcar-" + version + "-" + upstream
}

// Artifact is a served boot file with integrity metadata.
type Artifact struct {
	ID            string
	Kind          ArtifactKind
	UbuntuRelease UbuntuRelease // set for ubuntu rows (mirrors Release)
	OSFamily      OSFamily      // empty for unscoped files (ipxe_bin/other)
	Release       string
	Version       string
	Filename      string
	Path          string
	SizeBytes     int64
	SHA256        string
	UploadedBy    string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// ErrArtifactInUse blocks deletion while a profile still needs the artifact's
// release/kind (FR-017). The service maps it to HTTP 409.
var ErrArtifactInUse = errors.New("artifact is referenced by a profile release set")

// ErrUpstreamUnavailable means a release server could not be reached, refused the request or lacks the requested version (HTTP 502).
var ErrUpstreamUnavailable = errors.New("release server unavailable")

// ErrSignatureInvalid rejects a Flatcar file whose detached OpenPGP signature
// is missing or does not verify against the trusted keyring (C3).
var ErrSignatureInvalid = errors.New("signature missing or invalid")

// SignatureVerifier checks a detached signature over data. Implemented by
// netboot/bootfiles so biz does not depend on the OpenPGP library.
type SignatureVerifier interface {
	Verify(data io.ReadSeeker, sig io.Reader) error
}

// flatcarUpstreamNames are the upstream file names of a Flatcar release, by
// kind; the mirror serves them under /boot/flatcar/{version}/{name}.
var flatcarUpstreamNames = map[ArtifactKind]string{
	ArtifactKernel:       "flatcar_production_pxe.vmlinuz",
	ArtifactInitrd:       "flatcar_production_pxe_image.cpio.gz",
	ArtifactFlatcarImage: "flatcar_production_image.bin.bz2",
	ArtifactSignature:    "flatcar_production_image.bin.bz2.sig",
}

// FlatcarUpstreamName returns the upstream file name for kind ("" if none).
func FlatcarUpstreamName(kind ArtifactKind) string { return flatcarUpstreamNames[kind] }

// FlatcarKindForUpstream maps an upstream file name back to its kind.
func FlatcarKindForUpstream(name string) (ArtifactKind, bool) {
	for k, n := range flatcarUpstreamNames {
		if n == name {
			return k, true
		}
	}
	return "", false
}

// ArtifactRepo persists artifact metadata and file content.
// US1 subset (Save/GetByReleaseKind/GetByFilename/Open/List) plus the US4
// full-lifecycle additions (GetByID/Delete/ReferencedByRelease).
type ArtifactRepo interface {
	Save(ctx context.Context, meta *Artifact, content io.Reader) (*Artifact, error)
	GetByReleaseKind(ctx context.Context, release UbuntuRelease, kind ArtifactKind) (*Artifact, error)
	// GetByKey finds the newest artifact of kind for an Ubuntu release or a
	// Flatcar version (version-only match).
	GetByKey(ctx context.Context, key ArtifactKey, kind ArtifactKind) (*Artifact, error)
	// ListFlatcarVersions returns versions with a complete set fetched for the
	// channel, highest first.
	ListFlatcarVersions(ctx context.Context, channel string) ([]string, error)
	// FlatcarVersionComplete reports whether a version has a complete set.
	FlatcarVersionComplete(ctx context.Context, version string) (bool, error)
	GetByFilename(ctx context.Context, filename string) (*Artifact, error)
	Open(ctx context.Context, a *Artifact) (io.ReadCloser, error)
	List(ctx context.Context, page, pageSize int) ([]*Artifact, int64, error)

	// GetByID fetches a single artifact, returning ErrEntityNotFound if absent.
	GetByID(ctx context.Context, id string) (*Artifact, error)
	// Delete removes the DB row and the backing file (file-missing is tolerated).
	Delete(ctx context.Context, id string) error
	// ReferencedBy reports whether any profile requires the artifact's set:
	// ubuntu by release; flatcar when a profile pins its version, or it is the
	// newest complete version of a channel an unpinned profile uses.
	ReferencedBy(ctx context.Context, key ArtifactKey, kind ArtifactKind) (bool, error)
}

// Transfer is one unified file-serving record (TFTP or HTTP) for FR-011.
type Transfer struct {
	Time      time.Time
	ClientIP  string
	Filename  string
	BytesSent int64
	Success   bool
	Error     string
	Protocol  string // tftp | http
}

// TransferReader lists unified transfer activity, newest first, optionally
// filtered by filename. Implemented by the data layer over the TFTP transfer
// log unioned with file_served provisioning events.
type TransferReader interface {
	ListTransfers(ctx context.Context, filename string, page, pageSize int) ([]Transfer, int64, error)
}
