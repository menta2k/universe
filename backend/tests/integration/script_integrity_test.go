package integration

import (
	"context"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// TestScriptIntegrityFailureRecorded proves a host that detects a hash
// mismatch records integrity_failed and that the terminal row never flips to
// succeeded on a later (late/duplicate) report (FR-008, FR-018).
func TestScriptIntegrityFailureRecorded(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	st := newScriptStack(t, env)
	host := seedMachine(t, env, "52:54:00:de:00:02", "integrity-host")
	content := []byte("#!/bin/bash\necho hi\n")

	script, hash := st.publishAssigned(ctx, t, "harden-ssh", host, content)
	asg := assignmentOf(t, st, script.ID)

	// Host fetched (marks running), then detected tampered bytes and reports
	// integrity_failed rather than running them.
	if _, _, err := st.uc.FetchScript(ctx, host, "harden-ssh", 1); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if _, err := st.uc.ReportResult(ctx, host, biz.RunResult{
		AssignmentID: asg, Name: "harden-ssh", Version: 1, ContentHash: hash,
		Outcome: biz.ExecIntegrityFailed}); err != nil {
		t.Fatalf("report integrity_failed: %v", err)
	}

	got, _ := st.repo.GetExecution(ctx, asg, host, 1)
	if got.Outcome != biz.ExecIntegrityFailed {
		t.Fatalf("outcome = %s, want integrity_failed", got.Outcome)
	}

	// A later report (even claiming success) must not flip the terminal row.
	zero := 0
	if _, err := st.uc.ReportResult(ctx, host, biz.RunResult{
		AssignmentID: asg, Name: "harden-ssh", Version: 1, ContentHash: hash,
		Outcome: biz.ExecSucceeded, ExitStatus: &zero}); err != nil {
		t.Fatalf("late report: %v", err)
	}
	got, _ = st.repo.GetExecution(ctx, asg, host, 1)
	if got.Outcome != biz.ExecIntegrityFailed {
		t.Errorf("terminal row flipped to %s; must stay integrity_failed", got.Outcome)
	}

	// Nothing recorded as succeeded for this host.
	if ok, _ := st.repo.ListExecutions(ctx, biz.ExecutionFilter{MachineID: host, Outcome: biz.ExecSucceeded}); len(ok) != 0 {
		t.Errorf("found %d succeeded executions, want 0", len(ok))
	}
}
