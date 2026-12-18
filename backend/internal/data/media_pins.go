package data

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/menta2k/universe/backend/internal/biz"
)

// MediaPinRepo is the pgx implementation of biz.MediaPinRepo: the
// trust-on-first-use SHA-256 of unsigned upstream files (003).
type MediaPinRepo struct {
	data *Data
}

func NewMediaPinRepo(d *Data) *MediaPinRepo { return &MediaPinRepo{data: d} }

const pinCols = `kind, version, sha256, source, pinned_by, pinned_at`

func scanPin(row pgx.Row) (*biz.MediaPin, error) {
	var p biz.MediaPin
	err := row.Scan(&p.Kind, &p.Version, &p.SHA256, &p.Source, &p.PinnedBy, &p.PinnedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan media pin: %w", err)
	}
	return &p, nil
}

// Get returns the pin for kind and version, or ErrEntityNotFound.
func (r *MediaPinRepo) Get(ctx context.Context, kind biz.ArtifactKind, version string) (*biz.MediaPin, error) {
	return scanPin(r.data.Pool.QueryRow(ctx,
		`SELECT `+pinCols+` FROM media_pins WHERE kind = $1::artifact_kind AND version = $2`,
		string(kind), version))
}

// Pin records a pin once. An existing pin with the same hash is returned
// unchanged; a different hash is ErrPinMismatch (pins are never replaced).
func (r *MediaPinRepo) Pin(ctx context.Context, p biz.MediaPin) (*biz.MediaPin, error) {
	_, err := r.data.Pool.Exec(ctx,
		`INSERT INTO media_pins (kind, version, sha256, source, pinned_by)
		 VALUES ($1::artifact_kind, $2, $3, $4, $5) ON CONFLICT (kind, version) DO NOTHING`,
		string(p.Kind), p.Version, p.SHA256, string(p.Source), p.PinnedBy)
	if err != nil {
		return nil, fmt.Errorf("pin %s %s: %w", p.Kind, p.Version, err)
	}
	got, err := r.Get(ctx, p.Kind, p.Version)
	if err != nil {
		return nil, err
	}
	if got.SHA256 != p.SHA256 {
		return nil, biz.ErrPinMismatch
	}
	return got, nil
}

// Delete removes a pin, or returns ErrEntityNotFound.
func (r *MediaPinRepo) Delete(ctx context.Context, kind biz.ArtifactKind, version string) error {
	tag, err := r.data.Pool.Exec(ctx,
		`DELETE FROM media_pins WHERE kind = $1::artifact_kind AND version = $2`, string(kind), version)
	if err != nil {
		return fmt.Errorf("delete media pin: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return biz.ErrEntityNotFound
	}
	return nil
}

// Versions lists the pinned versions of kind whose stored artifact still
// matches its pin, newest first.
func (r *MediaPinRepo) Versions(ctx context.Context, kind biz.ArtifactKind) ([]string, error) {
	rows, err := r.data.Pool.Query(ctx,
		`SELECT DISTINCT p.version FROM media_pins p
		 JOIN boot_artifacts a ON a.kind = p.kind AND a.version = p.version AND a.sha256 = p.sha256
		 WHERE p.kind = $1::artifact_kind`, string(kind))
	if err != nil {
		return nil, fmt.Errorf("list pinned versions: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("scan pinned version: %w", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return biz.CompareFlatcarVersions(out[i], out[j]) > 0 })
	return out, nil
}
