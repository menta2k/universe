package integration

import (
	"context"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// TestScriptLifecycleDelivery (US4 T034) proves a draft reaches no host,
// publishing starts delivery, withdrawing stops new delivery, and prior
// executions are preserved across the withdraw.
func TestScriptLifecycleDelivery(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	st := newScriptStack(t, env)
	host := seedMachine(t, env, "52:54:00:1f:00:01", "lifecycle-host")
	content := []byte("#!/bin/bash\necho hello\n")

	// A script with a single draft version, assigned in "current" mode.
	script, err := st.repo.CreateScript(ctx, &biz.Script{Name: "greet"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	hash, err := st.blobs.PutScript(ctx, content)
	if err != nil {
		t.Fatalf("blob: %v", err)
	}
	if _, err := st.repo.AddVersion(ctx, script.ID, hash, int64(len(content)), ""); err != nil {
		t.Fatalf("add version: %v", err)
	}
	mustAssign(t, ctx, st, &biz.Assignment{
		ScriptID: script.ID, TargetKind: biz.TargetHost, TargetID: host,
		VersionMode: biz.VersionCurrent, RerunRule: biz.RerunOncePerVersion})

	// Draft: nothing deliverable.
	if p, _ := st.uc.PendingForHost(ctx, host); len(p) != 0 {
		t.Fatalf("draft must not be delivered, pending=%d", len(p))
	}

	// Publish v1 -> it is delivered; run it to completion.
	if _, err := st.uc.PublishVersion(ctx, script.ID, 1); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if p, _ := st.uc.PendingForHost(ctx, host); len(p) != 1 || p[0].Version != 1 {
		t.Fatalf("after publish, pending=%+v want v1", p)
	}
	if _, _, err := st.uc.FetchScript(ctx, host, "greet", 1); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	exit := 0
	if _, err := st.uc.ReportResult(ctx, host, biz.RunResult{
		AssignmentID: assignmentForHost(t, ctx, st, script.ID, host),
		Name:         "greet", Version: 1, ContentHash: hash,
		Outcome: biz.ExecSucceeded, ExitStatus: &exit,
	}); err != nil {
		t.Fatalf("report: %v", err)
	}

	// Withdraw v1 -> new delivery stops (nothing deliverable now).
	if _, err := st.uc.WithdrawVersion(ctx, script.ID, 1); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if p, _ := st.uc.PendingForHost(ctx, host); len(p) != 0 {
		t.Errorf("withdraw must stop new delivery, pending=%d", len(p))
	}

	// The prior succeeded execution is preserved.
	runs, _ := st.uc.ListExecutions(ctx, biz.ExecutionFilter{MachineID: host})
	if len(runs) != 1 || runs[0].Outcome != biz.ExecSucceeded {
		t.Errorf("prior execution not preserved across withdraw: %+v", runs)
	}
}
