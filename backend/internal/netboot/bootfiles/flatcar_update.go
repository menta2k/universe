package bootfiles

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/menta2k/universe/backend/internal/biz"
)

// Update payloads (003, research R5): the Omaha payload Nebraska serves to
// installed hosts. Upstream publishes only a .sha256 beside it; the hash is
// pinned on first fetch and later fetches must match it.
const (
	defaultUpdateBase = "https://update.release.flatcar-linux.net/amd64-usr"
	updatePayloadName = biz.FlatcarUpdatePayloadName
	maxUpdatePayload  = 2 << 30
	maxSumsFile       = 1 << 20
)

// UpdateStore is the artifact store view the update mirror needs.
type UpdateStore interface {
	Save(ctx context.Context, meta *biz.Artifact, content io.Reader) (*biz.Artifact, error)
	GetByKindVersion(ctx context.Context, kind biz.ArtifactKind, version string) (*biz.Artifact, error)
}

// PinStore is the media-pin view the fetchers need.
type PinStore interface {
	Get(ctx context.Context, kind biz.ArtifactKind, version string) (*biz.MediaPin, error)
	Pin(ctx context.Context, p biz.MediaPin) (*biz.MediaPin, error)
}

// UpdatePayloadConfig enables mirroring of update payloads with each
// Flatcar version (conf boot_files.flatcar.fetch_update_payloads).
type UpdatePayloadConfig struct {
	// BaseURL is the update payload tree (HTTPS, amd64-usr).
	BaseURL string
	// PackageDir, when set, receives flatcar-amd64-<v>.gz and .json for a
	// Nebraska started with -host-flatcar-packages.
	PackageDir string
	Store      UpdateStore
	Pins       PinStore
}

func (c *UpdatePayloadConfig) validate() error {
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.BaseURL == "" {
		c.BaseURL = defaultUpdateBase
	}
	if !strings.HasPrefix(c.BaseURL, "https://") || !strings.HasSuffix(c.BaseURL, "/amd64-usr") {
		return fmt.Errorf("flatcar update_base_url must be an https amd64-usr tree: %q", c.BaseURL)
	}
	if c.Store == nil || c.Pins == nil {
		return errors.New("flatcar update payloads need a store and a pin repo")
	}
	if c.PackageDir != "" && !filepath.IsAbs(c.PackageDir) {
		return fmt.Errorf("flatcar package_dir must be absolute: %q", c.PackageDir)
	}
	return nil
}

// updateMissing reports whether version still needs its update payload.
func (f *FlatcarFetcher) updateMissing(ctx context.Context, version string) bool {
	if f.updates == nil {
		return false
	}
	_, err := f.updates.Store.GetByKindVersion(ctx, biz.ArtifactFlatcarUpdate, version)
	return err != nil
}

// fetchUpdatePayload mirrors version's update payload and records the
// outcome as a media_verify event with kind=flatcar_update.
func (f *FlatcarFetcher) fetchUpdatePayload(ctx context.Context, dir, channel, version, by string) error {
	err := f.updatePayload(ctx, dir, channel, version, by)
	if f.events != nil {
		detail := map[string]any{"os_family": string(biz.OSFlatcar), "kind": string(biz.ArtifactFlatcarUpdate),
			"channel": channel, "version": version, "file": updatePayloadName, "triggered_by": by}
		outcome := biz.OutcomeOK
		if err != nil {
			outcome, detail["error"] = biz.OutcomeError, err.Error()
		}
		f.events.Record(ctx, biz.Event{Phase: biz.PhaseMediaVerify, Outcome: outcome, Detail: detail})
	}
	return err
}

func (f *FlatcarFetcher) updatePayload(ctx context.Context, dir, channel, version, by string) error {
	u := f.updates
	url := u.BaseURL + "/" + version + "/" + updatePayloadName
	sums, err := f.get(ctx, url+".sha256", maxSumsFile)
	if err != nil {
		return err
	}
	want, err := lookupSHA256(sums, updatePayloadName)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, updatePayloadName)
	got, err := f.downloadHashed(ctx, url, path, maxUpdatePayload)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s: %w (does not match .sha256)", updatePayloadName, biz.ErrPinMismatch)
	}
	if _, err := u.Pins.Pin(ctx, biz.MediaPin{Kind: biz.ArtifactFlatcarUpdate, Version: version,
		SHA256: got, Source: biz.PinFetched, PinnedBy: by}); err != nil {
		return fmt.Errorf("%s %s: %w", updatePayloadName, version, err)
	}
	art, err := storeFile(ctx, u.Store, path, &biz.Artifact{Kind: biz.ArtifactFlatcarUpdate,
		OSFamily: biz.OSFlatcar, Release: channel, Version: version, UploadedBy: by, SHA256: got,
		Filename: biz.FlatcarStoredName(version, updatePayloadName)})
	if err != nil {
		return err
	}
	if u.PackageDir != "" {
		if _, err := PublishPackage(u.PackageDir, art.Path, version); err != nil {
			return fmt.Errorf("publish update package: %w", err)
		}
	}
	f.log.Info("flatcar update payload stored", "channel", channel, "version", version)
	return nil
}

func storeFile(ctx context.Context, store UpdateStore, path string, meta *biz.Artifact) (*biz.Artifact, error) {
	file, err := os.Open(path) // #nosec G304 -- our temp file
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	art, err := store.Save(ctx, meta, file)
	if err != nil {
		return nil, fmt.Errorf("store %s: %w", meta.Filename, err)
	}
	return art, nil
}

// downloadHashed downloads url to a new file at path (capped) and returns
// its SHA-256 (hex).
func (f httpFetch) downloadHashed(ctx context.Context, url, path string, limit int64) (string, error) {
	body, err := f.open(ctx, url)
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- our temp dir
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(body, limit+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("%w: download %s: %v", biz.ErrUpstreamUnavailable, url, err)
	}
	if n > limit {
		return "", fmt.Errorf("upstream file too large (over %d bytes): %s", limit, url)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// lookupSHA256 finds name's hash in a sha256sum-style listing ("<hex>
// [*]<name>"). A bare hash counts only when it is the whole listing (a
// single-file .sha256), so it can never shadow another file's entry.
func lookupSHA256(sums []byte, name string) (string, error) {
	var lines [][]string
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		if fields := strings.Fields(sc.Text()); len(fields) > 0 {
			lines = append(lines, fields)
		}
	}
	for _, fields := range lines {
		if !validHex256(fields[0]) {
			continue
		}
		bare := len(fields) == 1 && len(lines) == 1
		if bare || (len(fields) > 1 && strings.TrimPrefix(fields[1], "*") == name) {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("%w: no SHA-256 listed for %s", biz.ErrUpstreamUnavailable, name)
}

func validHex256(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// UpdatePackage is what Nebraska's "Add Package" form needs (research R5).
type UpdatePackage = biz.UpdatePackage

// PackageName is the file name a version's payload is published under.
func PackageName(version string) string { return biz.UpdatePackageName(version) }

// DescribePackage computes the Nebraska package values of a payload file.
func DescribePackage(path, version string) (UpdatePackage, error) {
	f, err := os.Open(path) // #nosec G304 -- a stored artifact path
	if err != nil {
		return UpdatePackage{}, err
	}
	defer func() { _ = f.Close() }()
	return biz.DescribeUpdatePackage(f, version)
}

// PublishPackage places the payload in dir as flatcar-amd64-<v>.gz (a hard
// link, or a copy across filesystems) with a .json of its package values.
// Both are written under temporary names and renamed into place, so a
// planted symlink at the destination is replaced, never followed.
func PublishPackage(dir, src, version string) (UpdatePackage, error) {
	if !biz.ValidFlatcarVersion(version) {
		return UpdatePackage{}, fmt.Errorf("invalid flatcar version %q", version)
	}
	name := PackageName(version)
	if err := placeFile(dir, name, func(tmp string) error { return linkOrCopy(src, tmp) }); err != nil {
		return UpdatePackage{}, err
	}
	pkg, err := DescribePackage(filepath.Join(dir, name), version)
	if err != nil {
		return UpdatePackage{}, err
	}
	doc, err := json.MarshalIndent(pkg, "", "  ")
	if err != nil {
		return UpdatePackage{}, err
	}
	jsonName := strings.TrimSuffix(name, ".gz") + ".json"
	err = placeFile(dir, jsonName, func(tmp string) error { return writeExcl(tmp, bytes.NewReader(append(doc, '\n'))) })
	return pkg, err
}

// UpdateLister lists the stored artifacts of a kind.
type UpdateLister interface {
	ListByKind(ctx context.Context, kind biz.ArtifactKind) ([]*biz.Artifact, error)
}

// PackagePublished reports whether version's payload and its .json are in dir.
func PackagePublished(dir, version string) bool {
	name := PackageName(version)
	for _, f := range []string{name, strings.TrimSuffix(name, ".gz") + ".json"} {
		if st, err := os.Lstat(filepath.Join(dir, f)); err != nil || !st.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// PublishMissing publishes every stored update payload that dir lacks:
// versions mirrored before package_dir was set, or whose files were removed.
// It returns how many it published; it stops at the first failure.
func PublishMissing(ctx context.Context, store UpdateLister, dir string) (int, error) {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return 0, fmt.Errorf("package_dir %s: not a directory", dir)
	}
	arts, err := store.ListByKind(ctx, biz.ArtifactFlatcarUpdate)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range arts {
		if PackagePublished(dir, a.Version) {
			continue
		}
		if _, err := PublishPackage(dir, a.Path, a.Version); err != nil {
			return n, fmt.Errorf("publish %s: %w", a.Version, err)
		}
		n++
	}
	return n, nil
}

// placeFile creates a file at a fresh temporary name in dir via create,
// makes it world-readable (Nebraska runs as another user) and renames it
// to name.
func placeFile(dir, name string, create func(tmp string) error) error {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+name+"."+hex.EncodeToString(rnd[:])+".tmp")
	if err := create(tmp); err != nil {
		return err
	}
	if err := chmodNoFollow(tmp, 0o644); err != nil { // public upstream content
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// chmodNoFollow changes path's mode through a descriptor opened with
// O_NOFOLLOW, so a temp name swapped for a symlink is refused, not followed.
func chmodNoFollow(path string, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- our temp name
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Chmod(mode)
}

func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src) // #nosec G304 -- a stored artifact path
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	return writeExcl(dst, in)
}

func writeExcl(path string, r io.Reader) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- fresh temp name
	if err != nil {
		return err
	}
	_, err = io.Copy(out, r)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
