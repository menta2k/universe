package data

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/menta2k/universe/backend/internal/biz"
)

// CloudImageRepo is the pgx implementation of biz.CloudImageRepo (004).
type CloudImageRepo struct{ data *Data }

func NewCloudImageRepo(d *Data) *CloudImageRepo { return &CloudImageRepo{data: d} }

// newestFirst orders versions such as 20250220.1 by number.
const newestFirst = ` ORDER BY string_to_array(c.version, '.')::bigint[] DESC`

const cloudImageSelect = `SELECT c.release, c.version, c.state, c.error, c.source, c.source_sha256,
	c.disk_bytes, coalesce(a.size_bytes, 0), c.triggered_by, c.updated_at
	FROM cloud_images c
	LEFT JOIN boot_artifacts a ON a.kind = 'cloud_image' AND a.release = c.release AND a.version = c.version`

func scanCloudImage(row pgx.Row) (*biz.CloudImage, error) {
	var c biz.CloudImage
	err := row.Scan(&c.Release, &c.Version, &c.State, &c.Error, &c.Source, &c.SourceSHA256,
		&c.DiskBytes, &c.SizeBytes, &c.TriggeredBy, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan cloud image: %w", err)
	}
	return &c, nil
}

// GetCloudImage returns the state of a version, or ErrEntityNotFound.
func (r *CloudImageRepo) GetCloudImage(ctx context.Context, release, version string) (*biz.CloudImage, error) {
	return scanCloudImage(r.data.Pool.QueryRow(ctx,
		cloudImageSelect+` WHERE c.release = $1 AND c.version = $2`, release, version))
}

// SaveCloudImage creates or replaces the state of a version. A recorded hash
// is never cleared.
func (r *CloudImageRepo) SaveCloudImage(ctx context.Context, c biz.CloudImage) error {
	_, err := r.data.Pool.Exec(ctx,
		`INSERT INTO cloud_images (release, version, state, error, source, source_sha256, disk_bytes, triggered_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 ON CONFLICT (release, version) DO UPDATE
		   SET state = EXCLUDED.state, error = EXCLUDED.error, source = EXCLUDED.source,
		       source_sha256 = coalesce(nullif(EXCLUDED.source_sha256, ''), cloud_images.source_sha256),
		       disk_bytes = EXCLUDED.disk_bytes, triggered_by = EXCLUDED.triggered_by, updated_at = now()`,
		c.Release, c.Version, string(c.State), c.Error, string(c.Source), c.SourceSHA256, c.DiskBytes, c.TriggeredBy)
	if err != nil {
		return fmt.Errorf("save cloud image %s: %w", c.Version, err)
	}
	return nil
}

// ListCloudImages returns every version, newest first. A ready image whose
// file was deleted is left out; its row only keeps the hash.
func (r *CloudImageRepo) ListCloudImages(ctx context.Context) ([]*biz.CloudImage, error) {
	rows, err := r.data.Pool.Query(ctx,
		cloudImageSelect+` WHERE c.state <> 'ready' OR a.id IS NOT NULL`+newestFirst)
	if err != nil {
		return nil, fmt.Errorf("list cloud images: %w", err)
	}
	defer rows.Close()
	var out []*biz.CloudImage
	for rows.Next() {
		c, err := scanCloudImage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ReadyCloudImages returns the versions that can be installed, newest first.
func (r *CloudImageRepo) ReadyCloudImages(ctx context.Context, release string) ([]string, error) {
	return readyCloudImages(ctx, r.data, release)
}

func readyCloudImages(ctx context.Context, d *Data, release string) ([]string, error) {
	rows, err := d.Pool.Query(ctx,
		`SELECT c.version FROM cloud_images c
		 JOIN boot_artifacts a ON a.kind = 'cloud_image' AND a.release = c.release AND a.version = c.version
		 WHERE c.state = 'ready' AND c.release = $1`+newestFirst, release)
	if err != nil {
		return nil, fmt.Errorf("list ready cloud images: %w", err)
	}
	versions, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list ready cloud images: %w", err)
	}
	return versions, nil
}

// FailInterrupted marks images that were being worked on when the server
// stopped. Call it once at startup, before any fetch.
func (r *CloudImageRepo) FailInterrupted(ctx context.Context) (int64, error) {
	tag, err := r.data.Pool.Exec(ctx,
		`UPDATE cloud_images SET state = 'failed', error = 'interrupted by a restart', updated_at = now()
		 WHERE state IN ('downloading', 'verifying', 'preparing')`)
	if err != nil {
		return 0, fmt.Errorf("mark interrupted cloud images: %w", err)
	}
	return tag.RowsAffected(), nil
}

// cloudFileReferenced reports whether an image or a support set is needed: by
// an open session, by a profile that pins it, or as the newest one while a
// profile would use that.
func (s *ArtifactStore) cloudFileReferenced(ctx context.Context, key biz.ArtifactKey, kind biz.ArtifactKind) (bool, error) {
	switch kind {
	case biz.ArtifactCloudImage:
		return s.cloudImageReferenced(ctx, key)
	case biz.ArtifactSupportPackages:
		return s.supportSetReferenced(ctx, key.Version)
	}
	return false, fmt.Errorf("check cloud image references: unexpected kind %q", kind)
}

func (s *ArtifactStore) cloudImageReferenced(ctx context.Context, key biz.ArtifactKey) (bool, error) {
	if used, err := s.sessionUses(ctx, "image_version", key.Version); err != nil || used {
		return used, err
	}
	if used, err := s.cloudProfileExists(ctx, "cloud_image_version = $1", key.Version); err != nil || used {
		return used, err
	}
	ready, err := readyCloudImages(ctx, s.data, key.Release)
	if err != nil || len(ready) == 0 || ready[0] != key.Version {
		return false, err
	}
	return s.cloudProfileExists(ctx, "cloud_image_version = ''")
}

func (s *ArtifactStore) supportSetReferenced(ctx context.Context, id string) (bool, error) {
	if used, err := s.sessionUses(ctx, "support_id", id); err != nil || used {
		return used, err
	}
	newest, err := s.NewestSupportSet(ctx)
	if errors.Is(err, biz.ErrEntityNotFound) {
		return false, nil
	}
	if err != nil || newest.Version != id {
		return false, err
	}
	return s.cloudProfileExists(ctx, "true")
}

// sessionUses reports whether an open session was started with version in
// column, which is one of this file's constants.
func (s *ArtifactStore) sessionUses(ctx context.Context, column, version string) (bool, error) {
	var used bool
	if err := s.data.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM provisioning_sessions
		WHERE state IN ('active', 'verifying') AND `+column+` = $1)`, version).Scan(&used); err != nil {
		return false, fmt.Errorf("check session references: %w", err)
	}
	return used, nil
}

func (s *ArtifactStore) cloudProfileExists(ctx context.Context, where string, args ...any) (bool, error) {
	var used bool
	if err := s.data.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM profiles WHERE os_family = 'ubuntu_cloud' AND `+where+`)`, args...).Scan(&used); err != nil {
		return false, fmt.Errorf("check cloud image profiles: %w", err)
	}
	return used, nil
}

// liveSystemReferenced reports whether a Flatcar version is needed to install
// cloud images: the newest complete stable one while such a profile exists,
// and the one an open session runs.
func (s *ArtifactStore) liveSystemReferenced(ctx context.Context, version string) (bool, error) {
	if used, err := s.sessionUses(ctx, "live_version", version); err != nil || used {
		return used, err
	}
	if used, err := s.cloudProfileExists(ctx, "true"); err != nil || !used {
		return false, err
	}
	stable, err := s.ListFlatcarVersions(ctx, "stable")
	if err != nil {
		return false, err
	}
	return len(stable) > 0 && stable[0] == version, nil
}

// NewestSupportSet returns the support packages stored last.
func (s *ArtifactStore) NewestSupportSet(ctx context.Context) (*biz.Artifact, error) {
	return scanArtifact(s.data.Pool.QueryRow(ctx,
		`SELECT `+artifactCols+` FROM boot_artifacts WHERE kind = 'support_packages'
		 ORDER BY updated_at DESC, id LIMIT 1`))
}
