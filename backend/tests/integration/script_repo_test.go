package integration

import (
	"context"
	"testing"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// seedMachine inserts a machine (with its own uniquely named profile) and
// returns the machine id, for script targeting.
func seedMachine(t *testing.T, env *testenv.Env, mac, name string) string {
	t.Helper()
	var profileID string
	if err := env.Data.Pool.QueryRow(context.Background(),
		`INSERT INTO profiles (name, release, ssh_authorized_keys)
		 VALUES ($1, 'noble', ARRAY['ssh-ed25519 AAAA test@example']) RETURNING id`,
		"profile-"+name).Scan(&profileID); err != nil {
		t.Fatalf("seed profile for %s: %v", name, err)
	}
	m, err := data.NewMachineRepo(env.Data).Create(context.Background(), &biz.Machine{
		MAC: mac, Name: name, Firmware: biz.FirmwareBIOS, ProfileID: profileID, State: biz.StateReady})
	if err != nil {
		t.Fatalf("seed machine: %v", err)
	}
	return m.ID
}

func TestScriptRepoLifecycle(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	repo := data.NewScriptRepo(env.Data)

	s, err := repo.CreateScript(ctx, &biz.Script{Name: "touch-marker", Description: "makes a marker"})
	if err != nil {
		t.Fatalf("create script: %v", err)
	}
	if s.CurrentVersion != 0 {
		t.Errorf("new script current_version = %d, want 0", s.CurrentVersion)
	}

	// Duplicate name is a field validation error.
	if _, err := repo.CreateScript(ctx, &biz.Script{Name: "touch-marker"}); err != nil {
		var ve *biz.ValidationError
		if !asVE(err, &ve) || ve.Fields["name"] == "" {
			t.Errorf("duplicate name: want ValidationError on name, got %v", err)
		}
	} else {
		t.Error("duplicate name should fail")
	}

	// Two monotonic versions.
	v1, err := repo.AddVersion(ctx, s.ID, "aa"+repeat("0", 62), 12, "")
	if err != nil {
		t.Fatalf("add v1: %v", err)
	}
	if v1.Version != 1 || v1.State != biz.ScriptDraft {
		t.Errorf("v1 = %d/%s, want 1/draft", v1.Version, v1.State)
	}
	v2, err := repo.AddVersion(ctx, s.ID, "bb"+repeat("0", 62), 20, "")
	if err != nil {
		t.Fatalf("add v2: %v", err)
	}
	if v2.Version != 2 {
		t.Errorf("v2.Version = %d, want 2", v2.Version)
	}

	// Publishing v1 makes it current; publishing v2 advances current to 2.
	got, err := repo.SetVersionState(ctx, s.ID, 1, biz.ScriptPublished)
	if err != nil {
		t.Fatalf("publish v1: %v", err)
	}
	if got.CurrentVersion != 1 {
		t.Errorf("after publish v1 current = %d, want 1", got.CurrentVersion)
	}
	got, err = repo.SetVersionState(ctx, s.ID, 2, biz.ScriptPublished)
	if err != nil {
		t.Fatalf("publish v2: %v", err)
	}
	if got.CurrentVersion != 2 {
		t.Errorf("after publish v2 current = %d, want 2", got.CurrentVersion)
	}

	// Withdrawing v2 falls the current pointer back to v1.
	got, err = repo.SetVersionState(ctx, s.ID, 2, biz.ScriptWithdrawn)
	if err != nil {
		t.Fatalf("withdraw v2: %v", err)
	}
	if got.CurrentVersion != 1 {
		t.Errorf("after withdraw v2 current = %d, want 1 (fallback)", got.CurrentVersion)
	}
	vv, err := repo.GetVersion(ctx, s.ID, 2)
	if err != nil || vv.State != biz.ScriptWithdrawn || vv.WithdrawnAt == nil {
		t.Errorf("v2 state = %+v, want withdrawn with timestamp", vv)
	}
}

func TestScriptAssignmentsAndGroups(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	repo := data.NewScriptRepo(env.Data)

	host := seedMachine(t, env, "52:54:00:aa:00:01", "host-a")
	other := seedMachine(t, env, "52:54:00:aa:00:02", "host-b")
	s, _ := repo.CreateScript(ctx, &biz.Script{Name: "harden-ssh"})
	_, _ = repo.AddVersion(ctx, s.ID, "cc"+repeat("0", 62), 10, "")
	_, _ = repo.SetVersionState(ctx, s.ID, 1, biz.ScriptPublished)

	// Direct host assignment.
	a, err := repo.CreateAssignment(ctx, &biz.Assignment{
		ScriptID: s.ID, TargetKind: biz.TargetHost, TargetID: host,
		VersionMode: biz.VersionPinned, PinnedVersion: 1, RerunRule: biz.RerunOncePerVersion})
	if err != nil {
		t.Fatalf("create assignment: %v", err)
	}
	active, err := repo.ListActiveForHost(ctx, host)
	if err != nil || len(active) != 1 {
		t.Fatalf("host active = %d (%v), want 1", len(active), err)
	}
	if n, _ := repo.ListActiveForHost(ctx, other); len(n) != 0 {
		t.Errorf("other host should have no assignments, got %d", len(n))
	}

	// Group assignment reaches members.
	var groupID string
	if err := env.Data.Pool.QueryRow(ctx,
		`INSERT INTO host_groups (name, member_machine_ids) VALUES ('fleet', ARRAY[$1::uuid]) RETURNING id`,
		other).Scan(&groupID); err != nil {
		t.Fatalf("seed group: %v", err)
	}
	if _, err := repo.CreateAssignment(ctx, &biz.Assignment{
		ScriptID: s.ID, TargetKind: biz.TargetGroup, TargetID: groupID,
		VersionMode: biz.VersionCurrent, RerunRule: biz.RerunOncePerVersion}); err != nil {
		t.Fatalf("group assignment: %v", err)
	}
	if n, _ := repo.ListActiveForHost(ctx, other); len(n) != 1 {
		t.Errorf("group member should see 1 assignment, got %d", len(n))
	}

	// Revoke stops delivery.
	if err := repo.RevokeAssignment(ctx, a.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if n, _ := repo.ListActiveForHost(ctx, host); len(n) != 0 {
		t.Errorf("revoked assignment should not deliver, got %d", len(n))
	}
}

func TestExecutionRecorderIdempotency(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	repo := data.NewScriptRepo(env.Data)

	host := seedMachine(t, env, "52:54:00:bb:00:01", "exec-host")
	s, _ := repo.CreateScript(ctx, &biz.Script{Name: "runner-script"})
	_, _ = repo.AddVersion(ctx, s.ID, "dd"+repeat("0", 62), 10, "")
	_, _ = repo.SetVersionState(ctx, s.ID, 1, biz.ScriptPublished)
	a, _ := repo.CreateAssignment(ctx, &biz.Assignment{
		ScriptID: s.ID, TargetKind: biz.TargetHost, TargetID: host,
		VersionMode: biz.VersionPinned, PinnedVersion: 1, RerunRule: biz.RerunOncePerVersion})

	base := func(outcome biz.ExecutionOutcome, exit *int) *biz.Execution {
		now := time.Now()
		return &biz.Execution{
			AssignmentID: a.ID, MachineID: host, ScriptID: s.ID, ScriptName: s.Name,
			Version: 1, ContentHash: "dd" + repeat("0", 62), Outcome: outcome,
			ExitStatus: exit, StartedAt: &now, FinishedAt: &now, ReportedAt: &now}
	}

	// Start a run (running), then finalize as succeeded.
	if _, err := repo.RecordExecution(ctx, base(biz.ExecRunning, nil)); err != nil {
		t.Fatalf("record running: %v", err)
	}
	zero := 0
	fin, err := repo.RecordExecution(ctx, base(biz.ExecSucceeded, &zero))
	if err != nil || fin.Outcome != biz.ExecSucceeded {
		t.Fatalf("finalize succeeded: %v (%+v)", err, fin)
	}

	// A duplicate/late report never flips a terminal row.
	seven := 7
	again, err := repo.RecordExecution(ctx, base(biz.ExecFailed, &seven))
	if err != nil {
		t.Fatalf("duplicate report: %v", err)
	}
	if again.Outcome != biz.ExecSucceeded {
		t.Errorf("terminal row changed to %s; want it to stay succeeded", again.Outcome)
	}

	// Exactly one row for (assignment, machine, version).
	list, err := repo.ListExecutions(ctx, biz.ExecutionFilter{MachineID: host})
	if err != nil || len(list) != 1 {
		t.Fatalf("expected one execution, got %d (%v)", len(list), err)
	}
	if byScript, _ := repo.ListExecutions(ctx, biz.ExecutionFilter{ScriptID: s.ID, Outcome: biz.ExecSucceeded}); len(byScript) != 1 {
		t.Errorf("by-script+outcome filter = %d, want 1", len(byScript))
	}
}

func TestSweepTimedOut(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	repo := data.NewScriptRepo(env.Data)

	host := seedMachine(t, env, "52:54:00:cc:00:01", "stuck-host")
	s, _ := repo.CreateScript(ctx, &biz.Script{Name: "stuck-script"})
	_, _ = repo.AddVersion(ctx, s.ID, "ee"+repeat("0", 62), 10, "")
	_, _ = repo.SetVersionState(ctx, s.ID, 1, biz.ScriptPublished)
	a, _ := repo.CreateAssignment(ctx, &biz.Assignment{
		ScriptID: s.ID, TargetKind: biz.TargetHost, TargetID: host,
		VersionMode: biz.VersionPinned, PinnedVersion: 1, RerunRule: biz.RerunOncePerVersion})

	now := time.Now()
	if _, err := repo.RecordExecution(ctx, &biz.Execution{
		AssignmentID: a.ID, MachineID: host, ScriptID: s.ID, ScriptName: s.Name,
		Version: 1, ContentHash: "ee" + repeat("0", 62), Outcome: biz.ExecRunning, StartedAt: &now}); err != nil {
		t.Fatalf("record running: %v", err)
	}
	// Sweep with a future cutoff so the running row is stale.
	n, err := repo.SweepTimedOut(ctx, time.Now().Add(time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("sweep = %d (%v), want 1", n, err)
	}
	got, _ := repo.GetExecution(ctx, a.ID, host, 1)
	if got.Outcome != biz.ExecTimedOut {
		t.Errorf("swept outcome = %s, want timed_out", got.Outcome)
	}
}

func TestScriptBlobStoreRoundTrip(t *testing.T) {
	store, err := data.NewScriptBlobStore(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatalf("new blob store: %v", err)
	}
	ctx := context.Background()
	content := []byte("#!/bin/bash\ntouch /run/universe-ran\n")
	hash, err := store.PutScript(ctx, content)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := store.GetScript(ctx, hash)
	if err != nil || string(got) != string(content) {
		t.Fatalf("get mismatch: %q (%v)", got, err)
	}
	// Identical content yields the same hash (dedup).
	hash2, _ := store.PutScript(ctx, content)
	if hash2 != hash {
		t.Errorf("content-addressing broke: %s != %s", hash2, hash)
	}
	// Empty content and unknown hash are rejected.
	if _, err := store.PutScript(ctx, nil); err == nil {
		t.Error("empty content should be rejected")
	}
	if _, err := store.GetScript(ctx, "not-a-hash"); err != biz.ErrEntityNotFound {
		t.Errorf("bad hash = %v, want ErrEntityNotFound", err)
	}
}

// repeat returns s repeated n times (small helper to build 64-hex hashes).
func repeat(s string, n int) string {
	out := make([]byte, 0, len(s)*n)
	for range n {
		out = append(out, s...)
	}
	return string(out)
}
