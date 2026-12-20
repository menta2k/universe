package data

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/menta2k/universe/backend/internal/biz"
)

var artifactNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// ArtifactStore keeps file bytes on disk under root and metadata in the DB.
type ArtifactStore struct {
	data *Data
	root string
	max  int64
	// locks serializes writers of one filename (upload vs Flatcar fetch).
	locks sync.Map // filename -> *sync.Mutex
}

func NewArtifactStore(d *Data, root string, maxBytes int64) (*ArtifactStore, error) {
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, fmt.Errorf("create artifact root: %w", err)
	}
	return &ArtifactStore{data: d, root: root, max: maxBytes}, nil
}

const artifactCols = `id, kind, coalesce(os_family::text,''), coalesce(release,''), version,
	filename, path, size_bytes, sha256, coalesce(uploaded_by::text,''), created_at, updated_at`

func scanArtifact(row pgx.Row) (*biz.Artifact, error) {
	var a biz.Artifact
	err := row.Scan(&a.ID, &a.Kind, &a.OSFamily, &a.Release, &a.Version, &a.Filename, &a.Path,
		&a.SizeBytes, &a.SHA256, &a.UploadedBy, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan artifact: %w", err)
	}
	if a.OSFamily == biz.OSUbuntu {
		a.UbuntuRelease = biz.UbuntuRelease(a.Release)
	}
	return &a, nil
}

// Save streams content to disk (size-capped), hashes it, and records metadata.
func (s *ArtifactStore) Save(ctx context.Context, meta *biz.Artifact, content io.Reader) (*biz.Artifact, error) {
	if !artifactNameRe.MatchString(meta.Filename) {
		return nil, &biz.ValidationError{Fields: map[string]string{
			"filename": "letters, digits, dot, dash and underscore only"}}
	}
	path := filepath.Join(s.root, meta.Filename)
	mu, _ := s.locks.LoadOrStore(meta.Filename, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()

	// Write beside the target and rename into place once recorded: a file
	// being served is never truncated, and a failed save keeps the old one.
	tmp, n, sum, err := s.writeTemp(content)
	if tmp != "" {
		defer func() { _ = os.Remove(tmp) }() // no-op after the rename
	}
	if err != nil {
		return nil, err
	}
	// An expected hash (a media pin or a declared upload hash) is checked
	// before anything is recorded or installed.
	if meta.SHA256 != "" && meta.SHA256 != sum {
		return nil, biz.ErrPinMismatch
	}

	saved, err := scanArtifact(s.data.Pool.QueryRow(ctx,
		`INSERT INTO boot_artifacts (kind, os_family, release, version, filename, path, size_bytes, sha256, uploaded_by)
		 VALUES ($1::artifact_kind, NULLIF($2,'')::os_family, NULLIF($3,''), $4, $5, $6, $7, $8, NULLIF($9,'')::uuid)
		 ON CONFLICT (filename) DO UPDATE
		   SET kind = EXCLUDED.kind, os_family = EXCLUDED.os_family,
		       release = EXCLUDED.release, version = EXCLUDED.version,
		       path = EXCLUDED.path, size_bytes = EXCLUDED.size_bytes,
		       sha256 = EXCLUDED.sha256, uploaded_by = EXCLUDED.uploaded_by,
		       updated_at = now()
		 RETURNING `+artifactCols,
		string(meta.Kind), string(family(meta)), releaseOf(meta), meta.Version, meta.Filename, path,
		n, sum, operatorID(meta.UploadedBy)))
	if err != nil {
		return nil, fmt.Errorf("record artifact: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, fmt.Errorf("install artifact: %w", err)
	}
	return saved, nil
}

// uuidRe matches an operator id; fetches triggered by "startup" or "api"
// record no uploader rather than failing the uuid cast.
var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func operatorID(by string) string {
	if uuidRe.MatchString(by) {
		return by
	}
	return ""
}

// writeTemp streams content (size-capped) into a temp file in the root and
// returns its path, size and SHA-256. The caller removes the path.
func (s *ArtifactStore) writeTemp(content io.Reader) (string, int64, string, error) {
	f, err := os.CreateTemp(s.root, ".upload-*")
	if err != nil {
		return "", 0, "", fmt.Errorf("create artifact file: %w", err)
	}
	tmp := f.Name()
	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(content, s.max+1))
	closeErr := f.Close()
	switch {
	case err != nil:
		return tmp, 0, "", fmt.Errorf("write artifact: %w", err)
	case closeErr != nil:
		return tmp, 0, "", fmt.Errorf("close artifact: %w", closeErr)
	case n > s.max:
		return tmp, 0, "", &biz.ValidationError{Fields: map[string]string{
			"file": fmt.Sprintf("exceeds maximum size of %d bytes", s.max)}}
	case n == 0:
		return tmp, 0, "", &biz.ValidationError{Fields: map[string]string{"file": "empty upload"}}
	}
	if err := os.Chmod(tmp, 0o640); err != nil {
		return tmp, 0, "", fmt.Errorf("chmod artifact: %w", err)
	}
	return tmp, n, hex.EncodeToString(hasher.Sum(nil)), nil
}

// family infers the OS family of an artifact being saved: explicit, or
// Ubuntu when it carries an Ubuntu release (legacy callers).
func family(a *biz.Artifact) biz.OSFamily {
	if a.OSFamily != "" {
		return a.OSFamily
	}
	if a.UbuntuRelease != "" {
		return biz.OSUbuntu
	}
	return ""
}

func releaseOf(a *biz.Artifact) string {
	if a.Release != "" {
		return a.Release
	}
	return string(a.UbuntuRelease)
}

func (s *ArtifactStore) GetByReleaseKind(ctx context.Context, release biz.UbuntuRelease, kind biz.ArtifactKind) (*biz.Artifact, error) {
	return s.GetByKey(ctx, biz.ArtifactKey{OSFamily: biz.OSUbuntu, Release: string(release)}, kind)
}

// GetByKey finds the newest artifact of kind for an Ubuntu release, or for a
// Flatcar version regardless of the channel it was fetched under.
func (s *ArtifactStore) GetByKey(ctx context.Context, key biz.ArtifactKey, kind biz.ArtifactKind) (*biz.Artifact, error) {
	switch key.OSFamily {
	case biz.OSUbuntu, "":
	case biz.OSFlatcar:
		return scanArtifact(s.data.Pool.QueryRow(ctx,
			`SELECT `+artifactCols+` FROM boot_artifacts
			 WHERE os_family = 'flatcar' AND version = $1 AND kind = $2::artifact_kind
			 ORDER BY updated_at DESC LIMIT 1`, key.Version, string(kind)))
	case biz.OSUbuntuCloud:
		return scanArtifact(s.data.Pool.QueryRow(ctx,
			`SELECT `+artifactCols+` FROM boot_artifacts
			 WHERE os_family = 'ubuntu_cloud' AND release = $1 AND version = $2 AND kind = $3::artifact_kind
			 ORDER BY updated_at DESC LIMIT 1`, key.Release, key.Version, string(kind)))
	default:
		return nil, biz.ErrEntityNotFound
	}
	return scanArtifact(s.data.Pool.QueryRow(ctx,
		`SELECT `+artifactCols+` FROM boot_artifacts
		 WHERE os_family = 'ubuntu' AND release = $1 AND kind = $2::artifact_kind
		 ORDER BY updated_at DESC LIMIT 1`, key.Release, string(kind)))
}

// completeFlatcar is the HAVING clause for a full Flatcar set (kernel,
// initrd, install image, image signature).
const completeFlatcar = `HAVING count(DISTINCT kind) FILTER (
	WHERE kind IN ('kernel','initrd','flatcar_image','signature')) = 4`

// ListFlatcarVersions returns complete versions fetched for channel, newest first.
func (s *ArtifactStore) ListFlatcarVersions(ctx context.Context, channel string) ([]string, error) {
	rows, err := s.data.Pool.Query(ctx,
		`SELECT version FROM boot_artifacts WHERE os_family = 'flatcar' AND release = $1
		 GROUP BY version `+completeFlatcar, channel)
	if err != nil {
		return nil, fmt.Errorf("list flatcar versions: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("scan flatcar version: %w", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return biz.CompareFlatcarVersions(out[i], out[j]) > 0 })
	return out, nil
}

// FlatcarVersionComplete reports whether version has a full set stored.
func (s *ArtifactStore) FlatcarVersionComplete(ctx context.Context, version string) (bool, error) {
	var ok bool
	err := s.data.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM boot_artifacts WHERE os_family = 'flatcar' AND version = $1
		 GROUP BY version `+completeFlatcar+`)`, version).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check flatcar version: %w", err)
	}
	return ok, nil
}

func (s *ArtifactStore) GetByFilename(ctx context.Context, filename string) (*biz.Artifact, error) {
	return scanArtifact(s.data.Pool.QueryRow(ctx,
		`SELECT `+artifactCols+` FROM boot_artifacts WHERE filename = $1`, filename))
}

func (s *ArtifactStore) GetByID(ctx context.Context, id string) (*biz.Artifact, error) {
	return scanArtifact(s.data.Pool.QueryRow(ctx,
		`SELECT `+artifactCols+` FROM boot_artifacts WHERE id = $1::uuid`, id))
}

// Delete removes the metadata row then the backing file. A missing file is
// logged and tolerated (the record is already gone, which is the goal).
func (s *ArtifactStore) Delete(ctx context.Context, id string) error {
	a, err := s.GetByID(ctx, id)
	if err != nil {
		return err
	}
	tag, err := s.data.Pool.Exec(ctx, `DELETE FROM boot_artifacts WHERE id = $1::uuid`, id)
	if err != nil {
		return fmt.Errorf("delete artifact row: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return biz.ErrEntityNotFound
	}
	if err := os.Remove(a.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("artifact file removal failed", "path", a.Path, "err", err)
	}
	return nil
}

// ReferencedBy reports whether a profile needs the artifact's set, which
// blocks deleting it (FR-019). Ubuntu: any profile on the release. Flatcar:
// a profile pinning the version, or an unpinned profile whose channel's
// newest complete version is this one, or cloud images being installed with
// it. Cloud images: see cloudFileReferenced.
func (s *ArtifactStore) ReferencedBy(ctx context.Context, key biz.ArtifactKey, kind biz.ArtifactKind) (bool, error) {
	var exists bool
	var err error
	switch key.OSFamily {
	case biz.OSUbuntuCloud:
		return s.cloudFileReferenced(ctx, key, kind)
	case biz.OSFlatcar:
		if used, err := s.liveSystemReferenced(ctx, key.Version); err != nil || used {
			return used, err
		}
	case biz.OSUbuntu, "":
		err = s.data.Pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM profiles WHERE os_family = 'ubuntu' AND release = $1)`,
			key.Release).Scan(&exists)
		if err != nil {
			return false, fmt.Errorf("check profile references: %w", err)
		}
		return exists, nil
	default:
		return false, fmt.Errorf("check profile references: unknown os family %q", key.OSFamily)
	}
	if err = s.data.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM profiles WHERE os_family = 'flatcar' AND flatcar_version = $1)`,
		key.Version).Scan(&exists); err != nil {
		return false, fmt.Errorf("check profile pins: %w", err)
	}
	if exists || key.Release == "" {
		return exists, nil
	}
	return s.newestForUnpinnedChannel(ctx, key)
}

func (s *ArtifactStore) newestForUnpinnedChannel(ctx context.Context, key biz.ArtifactKey) (bool, error) {
	var used bool
	if err := s.data.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM profiles WHERE os_family = 'flatcar'
		 AND flatcar_version = '' AND release = $1)`, key.Release).Scan(&used); err != nil {
		return false, fmt.Errorf("check channel references: %w", err)
	}
	if !used {
		return false, nil
	}
	versions, err := s.ListFlatcarVersions(ctx, key.Release)
	if err != nil {
		return false, err
	}
	return len(versions) > 0 && versions[0] == key.Version, nil
}

func (s *ArtifactStore) Open(_ context.Context, a *biz.Artifact) (io.ReadCloser, error) {
	f, err := os.Open(a.Path) // #nosec G304 -- path was produced by Save from a validated name
	if err != nil {
		return nil, fmt.Errorf("open artifact %s: %w", a.Filename, err)
	}
	return f, nil
}

func (s *ArtifactStore) List(ctx context.Context, page, pageSize int) ([]*biz.Artifact, int64, error) {
	var total int64
	if err := s.data.Pool.QueryRow(ctx, `SELECT count(*) FROM boot_artifacts`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count artifacts: %w", err)
	}
	p, size := normalizePage(page, pageSize)
	rows, err := s.data.Pool.Query(ctx,
		`SELECT `+artifactCols+` FROM boot_artifacts ORDER BY filename LIMIT $1 OFFSET $2`,
		size, (p-1)*size)
	if err != nil {
		return nil, 0, fmt.Errorf("list artifacts: %w", err)
	}
	defer rows.Close()
	var out []*biz.Artifact
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// ListByKind returns every stored artifact of kind, oldest version first.
func (s *ArtifactStore) ListByKind(ctx context.Context, kind biz.ArtifactKind) ([]*biz.Artifact, error) {
	rows, err := s.data.Pool.Query(ctx,
		`SELECT `+artifactCols+` FROM boot_artifacts WHERE kind = $1::artifact_kind ORDER BY version, filename`,
		string(kind))
	if err != nil {
		return nil, fmt.Errorf("list %s artifacts: %w", kind, err)
	}
	defer rows.Close()
	var out []*biz.Artifact
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetByKindVersion returns the newest artifact of kind for version: the
// update payload (flatcar_update) or a Compose sysext (compose_sysext).
func (s *ArtifactStore) GetByKindVersion(ctx context.Context, kind biz.ArtifactKind, version string) (*biz.Artifact, error) {
	return scanArtifact(s.data.Pool.QueryRow(ctx,
		`SELECT `+artifactCols+` FROM boot_artifacts
		 WHERE kind = $1::artifact_kind AND version = $2
		 ORDER BY updated_at DESC LIMIT 1`, string(kind), version))
}

// ComposeReferenced reports whether any profile uses Compose version.
func (s *ArtifactStore) ComposeReferenced(ctx context.Context, version string) (bool, error) {
	var used bool
	if err := s.data.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM profiles WHERE compose_version = $1)`, version).Scan(&used); err != nil {
		return false, fmt.Errorf("check compose references: %w", err)
	}
	return used, nil
}
