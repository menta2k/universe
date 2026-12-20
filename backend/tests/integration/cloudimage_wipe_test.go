package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

func seedCloudDataProfile(t *testing.T, env *testenv.Env) string {
	t.Helper()
	var id string
	if err := env.Data.Pool.QueryRow(context.Background(),
		`INSERT INTO profiles (name, os_family, release, install_disk, data_disk_enabled, data_fs, ssh_authorized_keys)
		 VALUES ('ci-data', 'ubuntu_cloud', 'noble', '/dev/disk/by-id/virtio-OS0', true, 'ext4', '{"ssh-ed25519 AAAA k"}')
		 RETURNING id`).Scan(&id); err != nil {
		t.Fatalf("seed cloud data profile: %v", err)
	}
	return id
}

// The one-shot wipe flag is consumed exactly once for a cloud-image machine
// and the consumption is recorded with the operator's name (SC-009, 003 R3).
func TestCloudImageWipeFlagConsumedOnce(t *testing.T) {
	env := testenv.Start(t)
	ctx := biz.WithActor(context.Background(), "veselin")
	uc := wipeStack(t, env)
	m, err := uc.Register(ctx, biz.RegisterInput{MAC: "52:54:00:cd:00:01", Name: "ci-wipe1",
		ProfileID: seedCloudDataProfile(t, env), DataDisk: "/dev/disk/by-id/virtio-DATA0"})
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := uc.Update(ctx, m.ID, biz.MachineUpdate{WipeDataNextInstall: &yes}); err != nil {
		t.Fatal(err)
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
		t.Errorf("after provision: requested=%v flag=%v, want true/false", requested, flag)
	}
	var by string
	if err := env.Data.Pool.QueryRow(ctx, `SELECT detail->>'triggered_by' FROM provisioning_events
		WHERE phase = 'data_wipe_consumed'`).Scan(&by); err != nil || by != "veselin" {
		t.Errorf("consumed by %q (%v), want veselin", by, err)
	}

	// The next session must not wipe: the flag is gone.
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
		t.Errorf("consumed events = %d, want 1", n)
	}
}

// A cloud-image profile that enables the data disk cannot provision a machine
// that has no data disk (FR-002).
func TestCloudImageProvisionRefusedWithoutDataDisk(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	uc := wipeStack(t, env)
	m, err := uc.Register(ctx, biz.RegisterInput{MAC: "52:54:00:cd:00:02", Name: "ci-nodata",
		ProfileID: seedCloudDataProfile(t, env)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = uc.Provision(ctx, m.ID)
	var ve *biz.ValidationError
	if !errors.As(err, &ve) || ve.Fields["data_disk"] == "" {
		t.Fatalf("provision without a data disk = %v, want a data_disk validation error", err)
	}
}
