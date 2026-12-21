package integration

import (
	"context"
	"log/slog"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// scriptStack wires the script usecase over real repos + a temp blob store.
type scriptStack struct {
	uc    *biz.ScriptUsecase
	repo  *data.ScriptRepo
	blobs *data.ScriptBlobStore
}

func newScriptStack(t *testing.T, env *testenv.Env) *scriptStack {
	t.Helper()
	repo := data.NewScriptRepo(env.Data)
	blobs, err := data.NewScriptBlobStore(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatalf("blob store: %v", err)
	}
	uc := biz.NewScriptUsecase(repo, repo, repo, repo, blobs, data.NewMachineRepo(env.Data),
		1<<20, slog.New(slog.NewTextHandler(discard{}, nil)))
	return &scriptStack{uc: uc, repo: repo, blobs: blobs}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// publishAssigned creates a script, stores content as v1, publishes it, and
// pins it to the host; it returns the script and its content hash.
func (s *scriptStack) publishAssigned(ctx context.Context, t *testing.T, name, host string, content []byte) (*biz.Script, string) {
	t.Helper()
	script, err := s.repo.CreateScript(ctx, &biz.Script{Name: name})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}
	hash, err := s.blobs.PutScript(ctx, content)
	if err != nil {
		t.Fatalf("put blob: %v", err)
	}
	if _, err := s.repo.AddVersion(ctx, script.ID, hash, int64(len(content)), ""); err != nil {
		t.Fatalf("add version: %v", err)
	}
	if _, err := s.repo.SetVersionState(ctx, script.ID, 1, biz.ScriptPublished); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if _, err := s.repo.CreateAssignment(ctx, &biz.Assignment{
		ScriptID: script.ID, TargetKind: biz.TargetHost, TargetID: host,
		VersionMode: biz.VersionPinned, PinnedVersion: 1, RerunRule: biz.RerunOncePerVersion}); err != nil {
		t.Fatalf("assign: %v", err)
	}
	return script, hash
}

func TestScriptDeliverVerifiedRun(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	st := newScriptStack(t, env)
	host := seedMachine(t, env, "52:54:00:de:00:01", "deliver-host")
	content := []byte("#!/bin/bash\ntouch /run/universe-ran\n")

	script, hash := st.publishAssigned(ctx, t, "touch-marker", host, content)

	// Pending resolves the pinned version with the frozen content hash.
	pending, err := st.uc.PendingForHost(ctx, host)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending = %d (%v), want 1", len(pending), err)
	}
	item := pending[0]
	if item.Name != "touch-marker" || item.Version != 1 || item.ContentHash != hash {
		t.Fatalf("pending item wrong: %+v (hash %s)", item, hash)
	}

	// Fetch returns the exact bytes and marks the run in flight.
	body, gotHash, err := st.uc.FetchScript(ctx, host, "touch-marker", 1)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if string(body) != string(content) || gotHash != hash {
		t.Fatalf("fetched bytes/hash mismatch")
	}

	// Report success (exit 0) -> one succeeded execution.
	zero := 0
	if _, err := st.uc.ReportResult(ctx, host, biz.RunResult{
		AssignmentID: assignmentOf(t, st, script.ID), Name: "touch-marker", Version: 1,
		ContentHash: hash, Outcome: biz.ExecSucceeded, ExitStatus: &zero}); err != nil {
		t.Fatalf("report: %v", err)
	}

	execs, _ := st.repo.ListExecutions(ctx, biz.ExecutionFilter{MachineID: host})
	if len(execs) != 1 || execs[0].Outcome != biz.ExecSucceeded || execs[0].Version != 1 {
		t.Fatalf("expected one succeeded execution, got %+v", execs)
	}

	// Already ran: nothing pending now (once_per_version).
	if again, _ := st.uc.PendingForHost(ctx, host); len(again) != 0 {
		t.Errorf("after run, pending = %d, want 0", len(again))
	}
}

// assignmentOf returns the (single) assignment id for a script.
func assignmentOf(t *testing.T, st *scriptStack, scriptID string) string {
	t.Helper()
	as, err := st.repo.ListAssignments(context.Background(), scriptID)
	if err != nil || len(as) == 0 {
		t.Fatalf("list assignments: %v", err)
	}
	return as[0].ID
}
