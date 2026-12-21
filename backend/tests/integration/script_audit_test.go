package integration

import (
	"context"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// TestScriptAuditQueries (US2 T024) proves runs are queryable by host and by
// script, a non-zero exit is recorded failed, and a denied request (assigned
// but the version is no longer deliverable) is recorded terminal.
func TestScriptAuditQueries(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	st := newScriptStack(t, env)
	host := seedMachine(t, env, "52:54:00:a1:00:01", "audit-host")
	content := []byte("#!/bin/bash\nexit 7\n")

	script, hash := st.publishAssigned(t, ctx, "collect-logs", host, content)
	assignmentID := assignmentOf(t, st, script.ID)

	// Fetch (marks running) then report a non-zero exit -> failed.
	if _, _, err := st.uc.FetchScript(ctx, host, "collect-logs", 1); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	exit := 7
	if _, err := st.uc.ReportResult(ctx, host, biz.RunResult{
		AssignmentID: assignmentID, Name: "collect-logs", Version: 1, ContentHash: hash,
		Outcome: biz.ExecSucceeded, ExitStatus: &exit, // claims success, but exit 7
	}); err != nil {
		t.Fatalf("report: %v", err)
	}

	byHost, _ := st.uc.ListExecutions(ctx, biz.ExecutionFilter{MachineID: host})
	byScript, _ := st.uc.ListExecutions(ctx, biz.ExecutionFilter{ScriptID: script.ID})
	if len(byHost) != 1 || len(byScript) != 1 {
		t.Fatalf("by host=%d by script=%d, want 1 and 1", len(byHost), len(byScript))
	}
	if byHost[0].Outcome != biz.ExecFailed || byHost[0].ExitStatus == nil || *byHost[0].ExitStatus != 7 {
		t.Errorf("a success claim with exit 7 must record failed/exit 7, got %+v", byHost[0])
	}

	// A separate assigned-but-withdrawn script/host: fetching the no-longer-
	// deliverable version is denied and recorded terminal (FR-016). A fresh
	// host/assignment avoids colliding with the run above under the
	// (assignment,machine,version) key.
	host2 := seedMachine(t, env, "52:54:00:a1:00:02", "denied-host")
	script2, _ := st.publishAssigned(t, ctx, "patch-kernel", host2, content)
	if _, err := st.uc.WithdrawVersion(ctx, script2.ID, 1); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if _, _, err := st.uc.FetchScript(ctx, host2, "patch-kernel", 1); err != biz.ErrScriptDenied {
		t.Fatalf("fetch after withdraw = %v, want ErrScriptDenied", err)
	}
	denied, _ := st.uc.ListExecutions(ctx, biz.ExecutionFilter{MachineID: host2, Outcome: biz.ExecDenied})
	if len(denied) != 1 {
		t.Errorf("expected one denied execution recorded, got %d", len(denied))
	}
}
