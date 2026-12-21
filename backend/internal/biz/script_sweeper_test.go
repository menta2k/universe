package biz

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

// fakeRecorder is a minimal ExecutionRecorder for sweeper tests.
type fakeRecorder struct {
	swept  int
	err    error
	cutoff time.Time
}

func (f *fakeRecorder) RecordExecution(context.Context, *Execution) (*Execution, error) {
	return nil, nil
}
func (f *fakeRecorder) GetExecution(context.Context, string, string, int) (*Execution, error) {
	return nil, ErrEntityNotFound
}
func (f *fakeRecorder) ListExecutions(context.Context, ExecutionFilter) ([]*Execution, error) {
	return nil, nil
}
func (f *fakeRecorder) SweepTimedOut(_ context.Context, cutoff time.Time) (int, error) {
	f.cutoff = cutoff
	return f.swept, f.err
}

func newTestSweeper(rec ExecutionRecorder, timeout time.Duration) *ScriptSweeper {
	return NewScriptSweeper(rec, timeout, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestScriptSweeperDefaults(t *testing.T) {
	s := newTestSweeper(&fakeRecorder{}, 0)
	if s.timeout != defaultExecutionTimeout {
		t.Errorf("zero timeout should default, got %v", s.timeout)
	}
	if s.interval < time.Minute {
		t.Errorf("interval floored at 1m, got %v", s.interval)
	}
}

func TestScriptSweeperSweepOnce(t *testing.T) {
	rec := &fakeRecorder{swept: 3}
	s := newTestSweeper(rec, 20*time.Minute)
	before := time.Now().Add(-20 * time.Minute)
	s.SweepOnce(context.Background())
	// The cutoff is "now minus the timeout".
	if rec.cutoff.After(time.Now().Add(-19*time.Minute)) || rec.cutoff.Before(before.Add(-time.Minute)) {
		t.Errorf("cutoff %v not ~20m in the past", rec.cutoff)
	}
}

func TestScriptSweeperSweepOnceError(_ *testing.T) {
	// An error from the recorder is logged, not propagated (best-effort sweep).
	s := newTestSweeper(&fakeRecorder{err: errors.New("db down")}, time.Hour)
	s.SweepOnce(context.Background()) // must not panic
}

func TestScriptSweeperRunStopsOnContext(t *testing.T) {
	s := newTestSweeper(&fakeRecorder{}, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Run(ctx); err != nil {
		t.Errorf("Run returned %v on cancelled context, want nil", err)
	}
}
