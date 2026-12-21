package data

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/menta2k/universe/backend/internal/biz"
)

// ScriptRepo is the pgx implementation of biz.ScriptRepo, biz.AssignmentRepo
// and biz.ExecutionRecorder (005). Script bytes are stored separately by
// ScriptBlobStore, content-addressed under the artifact root.
type ScriptRepo struct{ data *Data }

// NewScriptRepo builds the script metadata/assignment/execution repository.
func NewScriptRepo(d *Data) *ScriptRepo { return &ScriptRepo{data: d} }

// --- scripts & versions ----------------------------------------------------

const scriptCols = `id, name, description, coalesce(owner::text,''), current_version, created_at, updated_at`

func scanScript(row pgx.Row) (*biz.Script, error) {
	var s biz.Script
	err := row.Scan(&s.ID, &s.Name, &s.Description, &s.Owner, &s.CurrentVersion, &s.CreatedAt, &s.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan script: %w", err)
	}
	return &s, nil
}

const versionCols = `id, script_id, version, content_hash, size_bytes, state,
	coalesce(created_by::text,''), created_at, published_at, withdrawn_at`

func scanVersion(row pgx.Row) (*biz.ScriptVersion, error) {
	var v biz.ScriptVersion
	err := row.Scan(&v.ID, &v.ScriptID, &v.Version, &v.ContentHash, &v.SizeBytes, &v.State,
		&v.CreatedBy, &v.CreatedAt, &v.PublishedAt, &v.WithdrawnAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan script version: %w", err)
	}
	return &v, nil
}

// wrapScriptName maps a scripts.name unique violation to a field error.
func wrapScriptName(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "scripts_name_key" {
		return &biz.ValidationError{Fields: map[string]string{"name": "already exists"}}
	}
	return err
}

func (r *ScriptRepo) CreateScript(ctx context.Context, s *biz.Script) (*biz.Script, error) {
	created, err := scanScript(r.data.Pool.QueryRow(ctx,
		`INSERT INTO scripts (name, description, owner)
		 VALUES ($1, $2, NULLIF($3,'')::uuid)
		 RETURNING `+scriptCols, s.Name, s.Description, operatorID(s.Owner)))
	if err != nil {
		return nil, fmt.Errorf("create script: %w", wrapScriptName(err))
	}
	return created, nil
}

func (r *ScriptRepo) GetScript(ctx context.Context, id string) (*biz.Script, error) {
	s, err := scanScript(r.data.Pool.QueryRow(ctx,
		`SELECT `+scriptCols+` FROM scripts WHERE id = $1::uuid`, id))
	if err != nil {
		return nil, err
	}
	if s.Versions, err = r.listVersions(ctx, s.ID); err != nil {
		return nil, err
	}
	return s, nil
}

func (r *ScriptRepo) GetScriptByName(ctx context.Context, name string) (*biz.Script, error) {
	s, err := scanScript(r.data.Pool.QueryRow(ctx,
		`SELECT `+scriptCols+` FROM scripts WHERE name = $1`, name))
	if err != nil {
		return nil, err
	}
	if s.Versions, err = r.listVersions(ctx, s.ID); err != nil {
		return nil, err
	}
	return s, nil
}

func (r *ScriptRepo) ListScripts(ctx context.Context) ([]*biz.Script, error) {
	rows, err := r.data.Pool.Query(ctx, `SELECT `+scriptCols+` FROM scripts ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list scripts: %w", err)
	}
	defer rows.Close()
	var out []*biz.Script
	for rows.Next() {
		s, err := scanScript(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, s := range out {
		if s.Versions, err = r.listVersions(ctx, s.ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *ScriptRepo) listVersions(ctx context.Context, scriptID string) ([]biz.ScriptVersion, error) {
	rows, err := r.data.Pool.Query(ctx,
		`SELECT `+versionCols+` FROM script_versions WHERE script_id = $1::uuid ORDER BY version`, scriptID)
	if err != nil {
		return nil, fmt.Errorf("list script versions: %w", err)
	}
	defer rows.Close()
	var out []biz.ScriptVersion
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

func (r *ScriptRepo) AddVersion(ctx context.Context, scriptID, contentHash string, sizeBytes int64, createdBy string) (*biz.ScriptVersion, error) {
	// The next version is computed atomically from the existing rows; the
	// UNIQUE(script_id, version) constraint is the backstop against a race.
	v, err := scanVersion(r.data.Pool.QueryRow(ctx,
		`INSERT INTO script_versions (script_id, version, content_hash, size_bytes, state, created_by)
		 SELECT $1::uuid, COALESCE(MAX(version), 0) + 1, $2, $3, 'draft', NULLIF($4,'')::uuid
		   FROM script_versions WHERE script_id = $1::uuid
		 RETURNING `+versionCols, scriptID, contentHash, sizeBytes, operatorID(createdBy)))
	if err != nil {
		return nil, fmt.Errorf("add script version: %w", err)
	}
	_, err = r.data.Pool.Exec(ctx, `UPDATE scripts SET updated_at = now() WHERE id = $1::uuid`, scriptID)
	if err != nil {
		return nil, fmt.Errorf("touch script: %w", err)
	}
	return v, nil
}

func (r *ScriptRepo) GetVersion(ctx context.Context, scriptID string, version int) (*biz.ScriptVersion, error) {
	return scanVersion(r.data.Pool.QueryRow(ctx,
		`SELECT `+versionCols+` FROM script_versions WHERE script_id = $1::uuid AND version = $2`,
		scriptID, version))
}

// SetVersionState transitions a version and recomputes the script's current
// pointer as the highest published, non-withdrawn version (0 if none).
func (r *ScriptRepo) SetVersionState(ctx context.Context, scriptID string, version int, state biz.ScriptVersionState) (*biz.Script, error) {
	var tsCol string
	switch state {
	case biz.ScriptPublished:
		tsCol = "published_at"
	case biz.ScriptWithdrawn:
		tsCol = "withdrawn_at"
	default:
		tsCol = ""
	}
	tx, err := r.data.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin set-state: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	set := "state = $3::script_version_state"
	if tsCol != "" {
		set += ", " + tsCol + " = now()"
	}
	tag, err := tx.Exec(ctx,
		`UPDATE script_versions SET `+set+` WHERE script_id = $1::uuid AND version = $2`,
		scriptID, version, string(state))
	if err != nil {
		return nil, fmt.Errorf("update version state: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, biz.ErrEntityNotFound
	}
	if _, err := tx.Exec(ctx,
		`UPDATE scripts SET current_version = COALESCE(
		   (SELECT MAX(version) FROM script_versions WHERE script_id = $1::uuid AND state = 'published'), 0),
		 updated_at = now() WHERE id = $1::uuid`, scriptID); err != nil {
		return nil, fmt.Errorf("recompute current version: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit set-state: %w", err)
	}
	return r.GetScript(ctx, scriptID)
}

// --- assignments -----------------------------------------------------------

const assignmentCols = `id, script_id, target_kind, target_id::text, version_mode,
	coalesce(pinned_version, 0), rerun_rule, coalesce(created_by::text,''), created_at, revoked_at`

func scanAssignment(row pgx.Row) (*biz.Assignment, error) {
	var a biz.Assignment
	err := row.Scan(&a.ID, &a.ScriptID, &a.TargetKind, &a.TargetID, &a.VersionMode,
		&a.PinnedVersion, &a.RerunRule, &a.CreatedBy, &a.CreatedAt, &a.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan assignment: %w", err)
	}
	return &a, nil
}

func (r *ScriptRepo) CreateAssignment(ctx context.Context, a *biz.Assignment) (*biz.Assignment, error) {
	var pinned any
	if a.VersionMode == biz.VersionPinned {
		pinned = a.PinnedVersion
	}
	created, err := scanAssignment(r.data.Pool.QueryRow(ctx,
		`INSERT INTO script_assignments
		   (script_id, target_kind, target_id, version_mode, pinned_version, rerun_rule, created_by)
		 VALUES ($1::uuid, $2::assignment_target_kind, $3::uuid, $4::assignment_version_mode, $5,
		         $6::assignment_rerun_rule, NULLIF($7,'')::uuid)
		 RETURNING `+assignmentCols,
		a.ScriptID, string(a.TargetKind), a.TargetID, string(a.VersionMode), pinned,
		string(a.RerunRule), operatorID(a.CreatedBy)))
	if err != nil {
		return nil, fmt.Errorf("create assignment: %w", err)
	}
	return created, nil
}

func (r *ScriptRepo) GetAssignment(ctx context.Context, id string) (*biz.Assignment, error) {
	return scanAssignment(r.data.Pool.QueryRow(ctx,
		`SELECT `+assignmentCols+` FROM script_assignments WHERE id = $1::uuid`, id))
}

func (r *ScriptRepo) ListAssignments(ctx context.Context, scriptID string) ([]*biz.Assignment, error) {
	rows, err := r.data.Pool.Query(ctx,
		`SELECT `+assignmentCols+` FROM script_assignments WHERE script_id = $1::uuid ORDER BY created_at`,
		scriptID)
	if err != nil {
		return nil, fmt.Errorf("list assignments: %w", err)
	}
	return collectAssignments(rows)
}

// ListActiveForHost returns every non-revoked assignment targeting the machine
// directly or via a group it belongs to.
func (r *ScriptRepo) ListActiveForHost(ctx context.Context, machineID string) ([]*biz.Assignment, error) {
	rows, err := r.data.Pool.Query(ctx,
		`SELECT `+assignmentCols+` FROM script_assignments
		 WHERE revoked_at IS NULL AND (
		   (target_kind = 'host' AND target_id = $1::uuid)
		   OR (target_kind = 'group' AND target_id IN (
		        SELECT id FROM host_groups WHERE $1::uuid = ANY(member_machine_ids)))
		 ) ORDER BY created_at`, machineID)
	if err != nil {
		return nil, fmt.Errorf("list host assignments: %w", err)
	}
	return collectAssignments(rows)
}

func collectAssignments(rows pgx.Rows) ([]*biz.Assignment, error) {
	defer rows.Close()
	var out []*biz.Assignment
	for rows.Next() {
		a, err := scanAssignment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *ScriptRepo) RevokeAssignment(ctx context.Context, id string) error {
	tag, err := r.data.Pool.Exec(ctx,
		`UPDATE script_assignments SET revoked_at = now() WHERE id = $1::uuid AND revoked_at IS NULL`, id)
	if err != nil {
		return fmt.Errorf("revoke assignment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return biz.ErrEntityNotFound
	}
	return nil
}

// --- executions (audit) ----------------------------------------------------

const executionCols = `id, assignment_id, machine_id, script_id, script_name, version, content_hash,
	outcome, exit_status, output_excerpt, started_at, finished_at, reported_at, created_at`

func scanExecution(row pgx.Row) (*biz.Execution, error) {
	var e biz.Execution
	err := row.Scan(&e.ID, &e.AssignmentID, &e.MachineID, &e.ScriptID, &e.ScriptName, &e.Version,
		&e.ContentHash, &e.Outcome, &e.ExitStatus, &e.OutputExcerpt,
		&e.StartedAt, &e.FinishedAt, &e.ReportedAt, &e.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan execution: %w", err)
	}
	return &e, nil
}

// RecordExecution upserts the row for (assignment, machine, version). A row
// already in a terminal state is never overwritten: a repeat report returns
// the stored row unchanged (idempotent, FR-018). A 'running' row is finalized.
func (r *ScriptRepo) RecordExecution(ctx context.Context, e *biz.Execution) (*biz.Execution, error) {
	saved, err := scanExecution(r.data.Pool.QueryRow(ctx,
		`INSERT INTO script_executions
		   (assignment_id, machine_id, script_id, script_name, version, content_hash,
		    outcome, exit_status, output_excerpt, started_at, finished_at, reported_at)
		 VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7::script_execution_outcome,
		         $8, $9, $10, $11, $12)
		 ON CONFLICT (assignment_id, machine_id, version) DO UPDATE
		   SET outcome = EXCLUDED.outcome, exit_status = EXCLUDED.exit_status,
		       output_excerpt = EXCLUDED.output_excerpt,
		       started_at = COALESCE(script_executions.started_at, EXCLUDED.started_at),
		       finished_at = EXCLUDED.finished_at, reported_at = EXCLUDED.reported_at
		   WHERE script_executions.outcome = 'running'
		 RETURNING `+executionCols,
		e.AssignmentID, e.MachineID, e.ScriptID, e.ScriptName, e.Version, e.ContentHash,
		string(e.Outcome), e.ExitStatus, e.OutputExcerpt, e.StartedAt, e.FinishedAt, e.ReportedAt))
	if errors.Is(err, biz.ErrEntityNotFound) {
		// Conflict on an already-terminal row: nothing updated. Return the
		// stored row so a duplicate report is a no-op success.
		return r.GetExecution(ctx, e.AssignmentID, e.MachineID, e.Version)
	}
	if err != nil {
		return nil, fmt.Errorf("record execution: %w", err)
	}
	return saved, nil
}

func (r *ScriptRepo) GetExecution(ctx context.Context, assignmentID, machineID string, version int) (*biz.Execution, error) {
	return scanExecution(r.data.Pool.QueryRow(ctx,
		`SELECT `+executionCols+` FROM script_executions
		 WHERE assignment_id = $1::uuid AND machine_id = $2::uuid AND version = $3`,
		assignmentID, machineID, version))
}

func (r *ScriptRepo) ListExecutions(ctx context.Context, f biz.ExecutionFilter) ([]*biz.Execution, error) {
	rows, err := r.data.Pool.Query(ctx,
		`SELECT `+executionCols+` FROM script_executions
		 WHERE ($1 = '' OR machine_id = NULLIF($1,'')::uuid)
		   AND ($2 = '' OR script_id = NULLIF($2,'')::uuid)
		   AND ($3 = '' OR outcome = NULLIF($3,'')::script_execution_outcome)
		 ORDER BY created_at DESC`,
		f.MachineID, f.ScriptID, string(f.Outcome))
	if err != nil {
		return nil, fmt.Errorf("list executions: %w", err)
	}
	defer rows.Close()
	var out []*biz.Execution
	for rows.Next() {
		e, err := scanExecution(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SweepTimedOut marks still-running runs created before cutoff as timed_out.
func (r *ScriptRepo) SweepTimedOut(ctx context.Context, cutoff time.Time) (int, error) {
	tag, err := r.data.Pool.Exec(ctx,
		`UPDATE script_executions SET outcome = 'timed_out', finished_at = now()
		 WHERE outcome = 'running' AND created_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("sweep timed-out executions: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// --- content-addressed script blob store -----------------------------------

var scriptHashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ScriptBlobStore stores script bytes on disk under root, named by the
// SHA-256 hex of their contents (immutable, deduplicated). It implements
// biz.ScriptBlobStore.
type ScriptBlobStore struct {
	root string
	max  int64
}

// NewScriptBlobStore creates the blob directory under the artifact root.
func NewScriptBlobStore(root string, maxBytes int64) (*ScriptBlobStore, error) {
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, fmt.Errorf("create script blob root: %w", err)
	}
	return &ScriptBlobStore{root: root, max: maxBytes}, nil
}

// PutScript writes content under its SHA-256 hash and returns the hash. A hash
// that already exists is left as-is (content-addressed: identical bytes).
func (s *ScriptBlobStore) PutScript(_ context.Context, content []byte) (string, error) {
	if len(content) == 0 {
		return "", &biz.ValidationError{Fields: map[string]string{"content": "must not be empty"}}
	}
	if s.max > 0 && int64(len(content)) > s.max {
		return "", &biz.ValidationError{Fields: map[string]string{"content": "exceeds the maximum script size"}}
	}
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	path := filepath.Join(s.root, hash)
	if _, err := os.Stat(path); err == nil {
		return hash, nil
	}
	f, err := os.CreateTemp(s.root, ".script-*")
	if err != nil {
		return "", fmt.Errorf("create script temp: %w", err)
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("write script: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close script: %w", err)
	}
	if err := os.Chmod(tmp, 0o640); err != nil {
		return "", fmt.Errorf("chmod script: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", fmt.Errorf("install script: %w", err)
	}
	return hash, nil
}

// --- host groups (US4 targeting) -------------------------------------------

const hostGroupCols = `id, name, member_machine_ids, created_at, updated_at`

func scanHostGroup(row pgx.Row) (*biz.HostGroup, error) {
	g := &biz.HostGroup{}
	if err := row.Scan(&g.ID, &g.Name, &g.MemberMachineIDs, &g.CreatedAt, &g.UpdatedAt); err != nil {
		return nil, err
	}
	return g, nil
}

// wrapGroupName maps the host_groups unique-name violation to a field error.
func wrapGroupName(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "host_groups_name_key" {
		return &biz.ValidationError{Fields: map[string]string{"name": "already exists"}}
	}
	return err
}

func (r *ScriptRepo) CreateGroup(ctx context.Context, name string, members []string) (*biz.HostGroup, error) {
	if members == nil {
		members = []string{}
	}
	g, err := scanHostGroup(r.data.Pool.QueryRow(ctx,
		`INSERT INTO host_groups (name, member_machine_ids) VALUES ($1, $2::uuid[])
		 RETURNING `+hostGroupCols, name, members))
	if err != nil {
		return nil, wrapGroupName(fmt.Errorf("create host group: %w", err))
	}
	return g, nil
}

func (r *ScriptRepo) GetGroup(ctx context.Context, id string) (*biz.HostGroup, error) {
	g, err := scanHostGroup(r.data.Pool.QueryRow(ctx,
		`SELECT `+hostGroupCols+` FROM host_groups WHERE id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get host group: %w", err)
	}
	return g, nil
}

func (r *ScriptRepo) ListGroups(ctx context.Context) ([]*biz.HostGroup, error) {
	rows, err := r.data.Pool.Query(ctx,
		`SELECT `+hostGroupCols+` FROM host_groups ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list host groups: %w", err)
	}
	defer rows.Close()
	var out []*biz.HostGroup
	for rows.Next() {
		g, err := scanHostGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (r *ScriptRepo) SetGroupMembers(ctx context.Context, id string, members []string) (*biz.HostGroup, error) {
	if members == nil {
		members = []string{}
	}
	g, err := scanHostGroup(r.data.Pool.QueryRow(ctx,
		`UPDATE host_groups SET member_machine_ids = $2::uuid[], updated_at = now()
		 WHERE id = $1::uuid RETURNING `+hostGroupCols, id, members))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("set group members: %w", err)
	}
	return g, nil
}

// GetScript returns the bytes stored under hash, verifying the hash matches.
func (s *ScriptBlobStore) GetScript(_ context.Context, hash string) ([]byte, error) {
	if !scriptHashRe.MatchString(hash) {
		return nil, biz.ErrEntityNotFound
	}
	path := filepath.Join(s.root, hash) // #nosec G304 -- hash validated against [0-9a-f]{64}
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read script %s: %w", hash, err)
	}
	// Defend against on-disk corruption/tampering: the stored name is the hash.
	sum := sha256.Sum256(content)
	if hex.EncodeToString(sum[:]) != hash {
		return nil, fmt.Errorf("script %s failed content-hash check", hash)
	}
	return content, nil
}
