package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/menta2k/universe/backend/internal/biz"
)

// SessionRepo is the pgx implementation of biz.SessionRepo.
type SessionRepo struct {
	data *Data
}

func NewSessionRepo(d *Data) *SessionRepo { return &SessionRepo{data: d} }

const sessionCols = `id, machine_id, profile_id, profile_version, state,
	started_at, coalesce(ended_at, 'epoch'::timestamptz), coalesce(failure_phase,''), evidence,
	install_started_at, verifying_since`

func scanSession(row pgx.Row) (*biz.Session, error) {
	var s biz.Session
	var evidence []byte
	err := row.Scan(&s.ID, &s.MachineID, &s.ProfileID, &s.ProfileVersion,
		&s.State, &s.StartedAt, &s.EndedAt, &s.FailurePhase, &evidence,
		&s.InstallStartedAt, &s.VerifyingSince)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, biz.ErrEntityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan session: %w", err)
	}
	if len(evidence) > 0 {
		if err := json.Unmarshal(evidence, &s.Evidence); err != nil {
			return nil, fmt.Errorf("decode session evidence: %w", err)
		}
	}
	return &s, nil
}

func (r *SessionRepo) Create(ctx context.Context, s *biz.Session) (*biz.Session, error) {
	created, err := scanSession(r.data.Pool.QueryRow(ctx,
		`INSERT INTO provisioning_sessions (machine_id, profile_id, profile_version)
		 VALUES ($1, $2, $3) RETURNING `+sessionCols,
		s.MachineID, s.ProfileID, s.ProfileVersion))
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	return created, nil
}

func (r *SessionRepo) GetByID(ctx context.Context, id string) (*biz.Session, error) {
	return scanSession(r.data.Pool.QueryRow(ctx,
		`SELECT `+sessionCols+` FROM provisioning_sessions WHERE id = $1`, id))
}

func (r *SessionRepo) GetActiveByMachine(ctx context.Context, machineID string) (*biz.Session, error) {
	return scanSession(r.data.Pool.QueryRow(ctx,
		`SELECT `+sessionCols+` FROM provisioning_sessions
		 WHERE machine_id = $1 AND state = 'active'`, machineID))
}

// GetOpenByMachine returns the machine's active or verifying session.
func (r *SessionRepo) GetOpenByMachine(ctx context.Context, machineID string) (*biz.Session, error) {
	return scanSession(r.data.Pool.QueryRow(ctx,
		`SELECT `+sessionCols+` FROM provisioning_sessions
		 WHERE machine_id = $1 AND state IN ('active', 'verifying')`, machineID))
}

// Finish transitions active -> terminal, merging evidence. Idempotent: rows
// already in a terminal state are left untouched.
func (r *SessionRepo) Finish(ctx context.Context, id string, state biz.SessionState, failurePhase string, evidence map[string]any) error {
	ev, err := json.Marshal(evidence)
	if err != nil {
		return fmt.Errorf("marshal evidence: %w", err)
	}
	_, err = r.data.Pool.Exec(ctx,
		`UPDATE provisioning_sessions
		 SET state = $2::session_state, ended_at = now(),
		     failure_phase = NULLIF($3,''), evidence = evidence || $4::jsonb
		 WHERE id = $1 AND state IN ('active', 'verifying')`,
		id, string(state), failurePhase, ev)
	if err != nil {
		return fmt.Errorf("finish session: %w", err)
	}
	return nil
}

func (r *SessionRepo) ListActiveOlderThan(ctx context.Context, cutoff time.Time) ([]*biz.Session, error) {
	return r.listWhere(ctx, `state = 'active' AND install_started_at IS NULL AND started_at < $1`, cutoff)
}

// ListInstallingOlderThan returns active sessions whose Flatcar install
// started (first Ignition fetch) before the cutoff (R14).
func (r *SessionRepo) ListInstallingOlderThan(ctx context.Context, cutoff time.Time) ([]*biz.Session, error) {
	return r.listWhere(ctx, `state = 'active' AND install_started_at < $1`, cutoff)
}

// ListVerifyingOlderThan returns verifying sessions past the cutoff (R12).
func (r *SessionRepo) ListVerifyingOlderThan(ctx context.Context, cutoff time.Time) ([]*biz.Session, error) {
	return r.listWhere(ctx, `state = 'verifying' AND verifying_since < $1`, cutoff)
}

// MarkInstallStarted sets install_started_at once; retries leave it unchanged.
func (r *SessionRepo) MarkInstallStarted(ctx context.Context, id string, at time.Time) (bool, error) {
	tag, err := r.data.Pool.Exec(ctx,
		`UPDATE provisioning_sessions SET install_started_at = $2
		 WHERE id = $1 AND state = 'active' AND install_started_at IS NULL`, id, at)
	if err != nil {
		return false, fmt.Errorf("mark install started: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// SetVerifying moves an active session to verifying (no-op otherwise).
func (r *SessionRepo) SetVerifying(ctx context.Context, id string, at time.Time) error {
	if _, err := r.data.Pool.Exec(ctx,
		`UPDATE provisioning_sessions SET state = 'verifying', verifying_since = $2
		 WHERE id = $1 AND state = 'active'`, id, at); err != nil {
		return fmt.Errorf("set verifying: %w", err)
	}
	return nil
}

// listWhere runs a session query with a trusted, constant predicate.
func (r *SessionRepo) listWhere(ctx context.Context, predicate string, arg any) ([]*biz.Session, error) {
	rows, err := r.data.Pool.Query(ctx,
		`SELECT `+sessionCols+` FROM provisioning_sessions WHERE `+predicate, arg)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()
	var out []*biz.Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
