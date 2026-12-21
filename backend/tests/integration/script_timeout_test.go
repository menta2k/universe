package integration

import (
	"context"
	"testing"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// TestScriptTimeoutSweep (US2 T025) proves a run that is fetched but never
// reported is swept to timed_out, and that a late report reconciles
// idempotently without duplicating the row or flipping it to succeeded.
func TestScriptTimeoutSweep(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	st := newScriptStack(t, env)
	host := seedMachine(t, env, "52:54:00:71:00:01", "timeout-host")
	content := []byte("#!/bin/bash\nsleep 1\n")

	script, hash := st.publishAssigned(ctx, t, "long-runner", host, content)
	assignmentID := assignmentOf(t, st, script.ID)

	// Fetch marks the run in flight; the host never reports.
	if _, _, err := st.uc.FetchScript(ctx, host, "long-runner", 1); err != nil {
		t.Fatalf("fetch: %v", err)
	}

	// Sweep anything older than "now" (the in-flight row qualifies).
	n, err := st.repo.SweepTimedOut(ctx, time.Now().Add(time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("sweep marked %d rows (%v), want 1", n, err)
	}
	ex, err := st.repo.GetExecution(ctx, assignmentID, host, 1)
	if err != nil || ex.Outcome != biz.ExecTimedOut {
		t.Fatalf("row outcome=%v err=%v, want timed_out", ex.Outcome, err)
	}

	// A late success report must NOT overwrite the terminal timed_out row.
	exit := 0
	if _, err := st.uc.ReportResult(ctx, host, biz.RunResult{
		AssignmentID: assignmentID, Name: "long-runner", Version: 1, ContentHash: hash,
		Outcome: biz.ExecSucceeded, ExitStatus: &exit,
	}); err != nil {
		t.Fatalf("late report: %v", err)
	}
	all, _ := st.uc.ListExecutions(ctx, biz.ExecutionFilter{MachineID: host})
	if len(all) != 1 {
		t.Fatalf("expected exactly one execution row, got %d", len(all))
	}
	if all[0].Outcome != biz.ExecTimedOut {
		t.Errorf("late report flipped the row to %v; must stay timed_out", all[0].Outcome)
	}

	// Sweeping again changes nothing (the row is already terminal).
	if n, _ := st.repo.SweepTimedOut(ctx, time.Now().Add(time.Minute)); n != 0 {
		t.Errorf("second sweep changed %d rows, want 0", n)
	}
}
