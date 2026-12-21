package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// TestScriptOperatorFlow exercises the operator usecase: create, save a new
// draft, publish (with conflict), assign (with pinned-version validation),
// and withdraw.
func TestScriptOperatorFlow(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	st := newScriptStack(t, env)
	host := seedMachine(t, env, "52:54:00:de:00:03", "op-host")

	// Create → v1 draft, no current, content stored.
	s, err := st.uc.CreateScript(ctx, "deploy-agent", "installs the agent", []byte("#!/bin/bash\ntrue\n"), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(s.Versions) != 1 || s.Versions[0].State != biz.ScriptDraft || s.CurrentVersion != 0 {
		t.Fatalf("unexpected new script: %+v", s)
	}

	// Invalid name / empty content are field errors.
	if _, err := st.uc.CreateScript(ctx, "Bad Name", "", []byte("x"), ""); !isValidation(err, "name") {
		t.Errorf("bad name should be a name validation error, got %v", err)
	}
	if _, err := st.uc.CreateScript(ctx, "empty-one", "", nil, ""); !isValidation(err, "content") {
		t.Errorf("empty content should be a content validation error, got %v", err)
	}

	// A version that is not valid shell is refused, and no version is added.
	if _, err := st.uc.SaveVersion(ctx, s.ID, []byte("#!/bin/bash\nif true; then\n  echo hi\n"), ""); !isValidation(err, "content") {
		t.Errorf("invalid shell should be a content validation error, got %v", err)
	}

	// Save an edit → v2 draft.
	s, err = st.uc.SaveVersion(ctx, s.ID, []byte("#!/bin/bash\n# v2\ntrue\n"), "")
	if err != nil {
		t.Fatalf("save version: %v", err)
	}
	if len(s.Versions) != 2 {
		t.Fatalf("expected 2 versions, got %d", len(s.Versions))
	}

	// Publishing a draft that does not exist as a draft twice conflicts.
	if _, err := st.uc.PublishVersion(ctx, s.ID, 1); err != nil {
		t.Fatalf("publish v1: %v", err)
	}
	if _, err := st.uc.PublishVersion(ctx, s.ID, 1); !errors.Is(err, biz.ErrNotPublishable) {
		t.Errorf("re-publish v1 = %v, want ErrNotPublishable", err)
	}

	// The target must be the id of an existing machine or group: a name or a
	// MAC typed into the form is a field error, not an internal error.
	group, err := st.uc.CreateGroup(ctx, "op-group", nil)
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	for name, in := range map[string]biz.AssignmentInput{
		"host name":     {TargetKind: biz.TargetHost, TargetID: "op-host"},
		"mac":           {TargetKind: biz.TargetHost, TargetID: "52:54:00:de:00:03"},
		"unknown host":  {TargetKind: biz.TargetHost, TargetID: "00000000-0000-4000-8000-000000000000"},
		"group as host": {TargetKind: biz.TargetHost, TargetID: group.ID},
		"host as group": {TargetKind: biz.TargetGroup, TargetID: host},
		"group name":    {TargetKind: biz.TargetGroup, TargetID: "op-group"},
	} {
		in.VersionMode, in.PinnedVersion = biz.VersionPinned, 1
		if _, err := st.uc.Assign(ctx, s.ID, in, ""); !isValidation(err, "target_id") {
			t.Errorf("%s: want a target_id field error, got %v", name, err)
		}
	}

	// Assign pinned to a draft version → rejected; to a published one → ok.
	if _, err := st.uc.Assign(ctx, s.ID, biz.AssignmentInput{
		TargetKind: biz.TargetHost, TargetID: host, VersionMode: biz.VersionPinned, PinnedVersion: 2}, ""); !isValidation(err, "pinned_version") {
		t.Errorf("assign pinned to draft v2 should fail on pinned_version, got %v", err)
	}
	if _, err := st.uc.Assign(ctx, s.ID, biz.AssignmentInput{
		TargetKind: biz.TargetHost, TargetID: host, VersionMode: biz.VersionPinned, PinnedVersion: 99}, ""); !isValidation(err, "pinned_version") {
		t.Errorf("assign pinned to missing version should fail, got %v", err)
	}
	a, err := st.uc.Assign(ctx, s.ID, biz.AssignmentInput{
		TargetKind: biz.TargetHost, TargetID: host, VersionMode: biz.VersionPinned, PinnedVersion: 1}, "")
	if err != nil {
		t.Fatalf("assign pinned v1: %v", err)
	}

	// Withdraw the published v1; withdrawing again conflicts.
	if _, err := st.uc.WithdrawVersion(ctx, s.ID, 1); err != nil {
		t.Fatalf("withdraw v1: %v", err)
	}
	if _, err := st.uc.WithdrawVersion(ctx, s.ID, 1); !errors.Is(err, biz.ErrNotWithdrawable) {
		t.Errorf("re-withdraw v1 = %v, want ErrNotWithdrawable", err)
	}

	// Version content round-trips.
	if v, body, err := st.uc.GetVersionContent(ctx, s.ID, 2); err != nil || v.Version != 2 || len(body) == 0 {
		t.Errorf("get version content: v=%+v err=%v", v, err)
	}

	// Revoke the assignment.
	if err := st.uc.RevokeAssignment(ctx, s.ID, a.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if n, _ := st.repo.ListActiveForHost(ctx, host); len(n) != 0 {
		t.Errorf("revoked assignment still active (%d)", len(n))
	}
}

func isValidation(err error, field string) bool {
	var ve *biz.ValidationError
	return errors.As(err, &ve) && ve.Fields[field] != ""
}
