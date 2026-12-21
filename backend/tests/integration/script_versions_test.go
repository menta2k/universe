package integration

import (
	"context"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// TestScriptVersionResolution (US3 T030) proves a pinned host and a "current"
// host resolve to different versions, that each recorded execution carries the
// exact version, and that "current" is frozen at resolve time so a later
// publish does not change a version already fetched and run.
func TestScriptVersionResolution(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	st := newScriptStack(t, env)
	pinnedHost := seedMachine(t, env, "52:54:00:33:00:01", "pinned-host")
	currentHost := seedMachine(t, env, "52:54:00:33:00:02", "current-host")

	// Two published versions of one script.
	script, err := st.repo.CreateScript(ctx, &biz.Script{Name: "rollout"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	v1Hash := addPublished(t, ctx, st, script.ID, []byte("#!/bin/bash\necho v1\n"))
	v2Hash := addPublished(t, ctx, st, script.ID, []byte("#!/bin/bash\necho v2\n"))

	// Pinned-v1 assignment and a current assignment.
	mustAssign(t, ctx, st, &biz.Assignment{
		ScriptID: script.ID, TargetKind: biz.TargetHost, TargetID: pinnedHost,
		VersionMode: biz.VersionPinned, PinnedVersion: 1, RerunRule: biz.RerunOncePerVersion})
	mustAssign(t, ctx, st, &biz.Assignment{
		ScriptID: script.ID, TargetKind: biz.TargetHost, TargetID: currentHost,
		VersionMode: biz.VersionCurrent, RerunRule: biz.RerunOncePerVersion})

	// The pinned host gets v1; the current host gets v2 (latest published).
	if p, _ := st.uc.PendingForHost(ctx, pinnedHost); len(p) != 1 || p[0].Version != 1 || p[0].ContentHash != v1Hash {
		t.Fatalf("pinned host pending = %+v, want v1/%s", p, v1Hash)
	}
	cur, _ := st.uc.PendingForHost(ctx, currentHost)
	if len(cur) != 1 || cur[0].Version != 2 || cur[0].ContentHash != v2Hash {
		t.Fatalf("current host pending = %+v, want v2/%s", cur, v2Hash)
	}

	// The current host fetches and runs v2; its execution records v2 exactly.
	body, _, err := st.uc.FetchScript(ctx, currentHost, "rollout", 2)
	if err != nil || string(body) != "#!/bin/bash\necho v2\n" {
		t.Fatalf("fetch v2: body=%q err=%v", body, err)
	}
	exit := 0
	if _, err := st.uc.ReportResult(ctx, currentHost, biz.RunResult{
		AssignmentID: assignmentForHost(t, ctx, st, script.ID, currentHost),
		Name:         "rollout", Version: 2, ContentHash: v2Hash,
		Outcome: biz.ExecSucceeded, ExitStatus: &exit,
	}); err != nil {
		t.Fatalf("report v2: %v", err)
	}

	// Publish v3. The already-run v2 execution is untouched (frozen), and the
	// current host now sees v3 as its next pending item.
	addPublished(t, ctx, st, script.ID, []byte("#!/bin/bash\necho v3\n"))
	runs, _ := st.uc.ListExecutions(ctx, biz.ExecutionFilter{MachineID: currentHost})
	if len(runs) != 1 || runs[0].Version != 2 {
		t.Fatalf("current host executions = %+v, want one at v2", runs)
	}
	if next, _ := st.uc.PendingForHost(ctx, currentHost); len(next) != 1 || next[0].Version != 3 {
		t.Errorf("after publishing v3, current host pending = %+v, want v3", next)
	}
}

// addPublished stores content as the script's next version, publishes it, and
// returns its content hash.
func addPublished(t *testing.T, ctx context.Context, st *scriptStack, scriptID string, content []byte) string {
	t.Helper()
	hash, err := st.blobs.PutScript(ctx, content)
	if err != nil {
		t.Fatalf("put blob: %v", err)
	}
	v, err := st.repo.AddVersion(ctx, scriptID, hash, int64(len(content)), "")
	if err != nil {
		t.Fatalf("add version: %v", err)
	}
	if _, err := st.repo.SetVersionState(ctx, scriptID, v.Version, biz.ScriptPublished); err != nil {
		t.Fatalf("publish v%d: %v", v.Version, err)
	}
	return hash
}

func mustAssign(t *testing.T, ctx context.Context, st *scriptStack, a *biz.Assignment) {
	t.Helper()
	if _, err := st.repo.CreateAssignment(ctx, a); err != nil {
		t.Fatalf("assign: %v", err)
	}
}

func assignmentForHost(t *testing.T, ctx context.Context, st *scriptStack, scriptID, host string) string {
	t.Helper()
	as, _ := st.repo.ListAssignments(ctx, scriptID)
	for _, a := range as {
		if a.TargetID == host {
			return a.ID
		}
	}
	t.Fatalf("no assignment for host %s", host)
	return ""
}
