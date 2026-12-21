package biz

import (
	"context"
	"log/slog"
	"time"
)

// ScriptSweeper marks stale in-flight script runs as timed_out (FR-013): a host
// that fetched a script but never reported a result leaves a 'running' row,
// which this reaps after the execution timeout so the item is not pending again
// and the audit trail shows what happened. It runs as a background ticker under
// the app lifecycle, mirroring SessionSweeper.
type ScriptSweeper struct {
	executions ExecutionRecorder
	timeout    time.Duration
	interval   time.Duration
	log        *slog.Logger
}

// defaultExecutionTimeout bounds a run from its fetch (mirrors the config
// default) when none is configured.
const defaultExecutionTimeout = 30 * time.Minute

// NewScriptSweeper builds the sweeper; a zero timeout falls back to the default.
// The sweep interval is a quarter of the timeout, floored at one minute.
func NewScriptSweeper(executions ExecutionRecorder, timeout time.Duration, log *slog.Logger) *ScriptSweeper {
	if timeout <= 0 {
		timeout = defaultExecutionTimeout
	}
	return &ScriptSweeper{
		executions: executions,
		timeout:    timeout,
		interval:   max(timeout/4, time.Minute),
		log:        log,
	}
}

// Run sweeps until ctx is cancelled.
func (s *ScriptSweeper) Run(ctx context.Context) error {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			s.SweepOnce(ctx)
		}
	}
}

// SweepOnce runs a single sweep (used by tests and on-demand callers).
func (s *ScriptSweeper) SweepOnce(ctx context.Context) {
	n, err := s.executions.SweepTimedOut(ctx, time.Now().Add(-s.timeout))
	if err != nil {
		s.log.Error("script sweep: mark timed-out runs failed", "err", err)
		return
	}
	if n > 0 {
		s.log.Warn("script runs timed out", "count", n, "timeout", s.timeout.String())
	}
}
