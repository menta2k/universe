package integration

import (
	"context"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// TestScriptGroupTargeting (US4 T035) proves a group assignment reaches every
// current member, and that a machine added to the group afterwards picks the
// assignment up on its next check-in.
func TestScriptGroupTargeting(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	st := newScriptStack(t, env)
	hostA := seedMachine(t, env, "52:54:00:69:00:01", "group-a")
	hostB := seedMachine(t, env, "52:54:00:69:00:02", "group-b")
	hostC := seedMachine(t, env, "52:54:00:69:00:03", "group-c")

	// A published script and a group with A and B as initial members.
	script, err := st.repo.CreateScript(ctx, &biz.Script{Name: "fleet-task"})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}
	addPublished(ctx, t, st, script.ID, []byte("#!/bin/bash\necho fleet\n"))
	group, err := st.uc.CreateGroup(ctx, "webservers", []string{hostA, hostB})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}

	// Assign the script to the group (current version).
	mustAssign(ctx, t, st, &biz.Assignment{
		ScriptID: script.ID, TargetKind: biz.TargetGroup, TargetID: group.ID,
		VersionMode: biz.VersionCurrent, RerunRule: biz.RerunOncePerVersion})

	// Both members see it; the non-member does not.
	for _, h := range []string{hostA, hostB} {
		if p, _ := st.uc.PendingForHost(ctx, h); len(p) != 1 || p[0].Name != "fleet-task" {
			t.Errorf("member %s pending = %+v, want fleet-task", h, p)
		}
	}
	if p, _ := st.uc.PendingForHost(ctx, hostC); len(p) != 0 {
		t.Errorf("non-member pending = %d, want 0", len(p))
	}

	// Add C to the group; it now picks the assignment up.
	if _, err := st.uc.SetGroupMembers(ctx, group.ID, []string{hostA, hostB, hostC}); err != nil {
		t.Fatalf("add member: %v", err)
	}
	if p, _ := st.uc.PendingForHost(ctx, hostC); len(p) != 1 || p[0].Name != "fleet-task" {
		t.Errorf("newly added member pending = %+v, want fleet-task", p)
	}
}
