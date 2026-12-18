package integration

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

func seedDataDiskProfile(t *testing.T, env *testenv.Env) string {
	t.Helper()
	var id string
	if err := env.Data.Pool.QueryRow(context.Background(),
		`INSERT INTO profiles (name, os_family, release, install_disk, data_disk_enabled, ssh_authorized_keys)
		 VALUES ('fc-data', 'flatcar', 'stable', '/dev/disk/by-id/virtio-OS0', true, '{"ssh-ed25519 AAAA k"}')
		 RETURNING id`).Scan(&id); err != nil {
		t.Fatalf("seed profile: %v", err)
	}
	return id
}

func wipeStack(t *testing.T, env *testenv.Env) *biz.MachineUsecase {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	events := biz.NewEventRecorder(data.NewEventRepo(env.Data), data.NewEventPublisher(env.Data), log)
	return biz.NewMachineUsecase(data.NewMachineRepo(env.Data), data.NewSessionRepo(env.Data),
		data.NewProfileRepo(env.Data), &gate{enabled: true}, events, log)
}

func countEvents(t *testing.T, env *testenv.Env, phase string) int {
	t.Helper()
	var n int
	if err := env.Data.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM provisioning_events WHERE phase = $1::event_phase`, phase).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestWipeFlagConsumedOnce covers T017: provisioning with the flag armed
// sets data_wipe_requested and clears the flag in one transaction, records
// data_wipe_consumed once, and the next session does not wipe.
func TestWipeFlagConsumedOnce(t *testing.T) {
	env := testenv.Start(t)
	ctx := biz.WithActor(context.Background(), "alice")
	uc := wipeStack(t, env)
	m, err := uc.Register(ctx, biz.RegisterInput{MAC: "52:54:00:da:00:01", Name: "wipe1",
		ProfileID: seedDataDiskProfile(t, env), DataDisk: "/dev/disk/by-id/virtio-DATA0"})
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := uc.Update(ctx, m.ID, biz.MachineUpdate{WipeDataNextInstall: &yes}); err != nil {
		t.Fatal(err)
	}
	if n := countEvents(t, env, "data_wipe_armed"); n != 1 {
		t.Errorf("armed events = %d", n)
	}
	armed, err := uc.Provision(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	var requested, flag bool
	if err := env.Data.Pool.QueryRow(ctx, `SELECT s.data_wipe_requested, m.wipe_data_next_install
		FROM provisioning_sessions s JOIN machines m ON m.id = s.machine_id WHERE s.id = $1`,
		armed.ActiveSessionID).Scan(&requested, &flag); err != nil {
		t.Fatal(err)
	}
	if !requested || flag {
		t.Errorf("after provision: requested=%v flag=%v", requested, flag)
	}
	var by string
	if err := env.Data.Pool.QueryRow(ctx, `SELECT detail->>'triggered_by' FROM provisioning_events
		WHERE phase = 'data_wipe_consumed'`).Scan(&by); err != nil || by != "alice" {
		t.Errorf("consumed by %q (%v)", by, err)
	}
	if _, err := uc.Cancel(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	again, err := uc.Provision(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Data.Pool.QueryRow(ctx, `SELECT data_wipe_requested FROM provisioning_sessions WHERE id = $1`,
		again.ActiveSessionID).Scan(&requested); err != nil || requested {
		t.Errorf("second session wipes: %v (%v)", requested, err)
	}
	if n := countEvents(t, env, "data_wipe_consumed"); n != 1 {
		t.Errorf("consumed events = %d", n)
	}
}

// TestWipeConcurrentProvision: two concurrent provisions give one session
// and one consumption.
func TestWipeConcurrentProvision(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	uc := wipeStack(t, env)
	m, err := uc.Register(ctx, biz.RegisterInput{MAC: "52:54:00:da:00:02", Name: "wipe2",
		ProfileID: seedDataDiskProfile(t, env), DataDisk: "/dev/disk/by-id/virtio-DATA0"})
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := uc.Update(ctx, m.ID, biz.MachineUpdate{WipeDataNextInstall: &yes}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = uc.Provision(ctx, m.ID)
		}(i)
	}
	wg.Wait()
	okCount := 0
	for _, e := range errs {
		if e == nil {
			okCount++
		}
	}
	var sessions, wiping int
	if err := env.Data.Pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE data_wipe_requested)
		FROM provisioning_sessions WHERE machine_id = $1`, m.ID).Scan(&sessions, &wiping); err != nil {
		t.Fatal(err)
	}
	if okCount != 1 || sessions != 1 || wiping != 1 {
		t.Errorf("ok=%d sessions=%d wiping=%d errs=%v", okCount, sessions, wiping, errs)
	}
	if n := countEvents(t, env, "data_wipe_consumed"); n != 1 {
		t.Errorf("consumed events = %d", n)
	}
}
