package integration

import (
	"context"
	"testing"

	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// TestMigrateLifecycle covers 0009/0010 (003 T004): defaults on existing
// rows, the new enum values usable right after migrating, the Ubuntu
// constraint, the media_pins key, and a down/up round trip.
func TestMigrateLifecycle(t *testing.T) {
	dsn := testenv.NewDatabase(t)
	if err := data.MigrateTo(dsn, 8); err != nil {
		t.Fatalf("migrate to 8: %v", err)
	}
	env := testenv.Connect(t, dsn)
	ctx := context.Background()
	db := env.Data.Pool

	execOK(t, db, `INSERT INTO profiles (name, release, ssh_authorized_keys) VALUES ('ub', 'noble', '{"k"}')`)
	execOK(t, db, `INSERT INTO profiles (name, os_family, release, install_disk, ssh_authorized_keys)
		VALUES ('fc', 'flatcar', 'stable', '/dev/sda', '{"k"}')`)
	execOK(t, db, `INSERT INTO machines (mac, name, profile_id)
		SELECT '52:54:00:00:00:01', 'm1', id FROM profiles WHERE name = 'fc'`)
	execOK(t, db, `INSERT INTO provisioning_sessions (machine_id, profile_id, profile_version)
		SELECT m.id, m.profile_id, 1 FROM machines m WHERE m.name = 'm1'`)

	if err := data.MigrateTo(dsn, 10); err != nil {
		t.Fatalf("migrate to 10: %v", err)
	}
	assertLifecycleDefaults(ctx, t, env)

	// New enum values are usable straight away (0009 committed separately).
	execOK(t, db, `SELECT 'flatcar_update'::artifact_kind, 'compose_sysext'::artifact_kind,
		'data_wipe_armed'::event_phase, 'data_wipe_consumed'::event_phase`)
	execOK(t, db, `INSERT INTO media_pins (kind, version, sha256, source) VALUES ('compose_sysext', '5.8.1', repeat('a', 64), 'fetched')`)

	bad := map[string]string{
		"ubuntu update_source":   `UPDATE profiles SET update_source = 'public' WHERE name = 'ub'`,
		"ubuntu data disk":       `UPDATE profiles SET data_disk_enabled = true WHERE name = 'ub'`,
		"ubuntu compose":         `UPDATE profiles SET compose_version = '5.8.1' WHERE name = 'ub'`,
		"bad update_source":      `UPDATE profiles SET update_source = 'nebraska' WHERE name = 'fc'`,
		"window without length":  `UPDATE profiles SET window_start = '04:00' WHERE name = 'fc'`,
		"stacks without compose": `UPDATE profiles SET compose_stacks = '{"web"}' WHERE name = 'fc'`,
		"bad data disk":          `UPDATE machines SET data_disk = '/dev/sdb' WHERE name = 'm1'`,
		"wipe without disk":      `UPDATE machines SET wipe_data_next_install = true WHERE name = 'm1'`,
		"duplicate pin":          `INSERT INTO media_pins (kind, version, sha256, source) VALUES ('compose_sysext', '5.8.1', repeat('b', 64), 'fetched')`,
		"pin on wrong kind":      `INSERT INTO media_pins (kind, version, sha256, source) VALUES ('kernel', '1.2.3', repeat('a', 64), 'fetched')`,
	}
	for name, q := range bad {
		if _, err := db.Exec(ctx, q); err == nil {
			t.Errorf("%s: constraint did not fire", name)
		}
	}
	execOK(t, db, `UPDATE profiles SET update_source = 'internal', window_start = 'Thu 04:00',
		window_length = '2h', data_disk_enabled = true, data_fs = 'xfs',
		compose_version = '5.8.1', compose_stacks = '{"web"}' WHERE name = 'fc'`)
	execOK(t, db, `UPDATE machines SET data_disk = '/dev/disk/by-id/virtio-DATA0', wipe_data_next_install = true WHERE name = 'm1'`)

	// Down then up round-trips.
	if err := data.MigrateTo(dsn, 8); err != nil {
		t.Fatalf("down to 8: %v", err)
	}
	var cols int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'profiles' AND column_name = 'update_source'`).Scan(&cols); err != nil || cols != 0 {
		t.Errorf("update_source survived down: %d (%v)", cols, err)
	}
	if err := data.MigrateTo(dsn, 10); err != nil {
		t.Fatalf("up to 10 again: %v", err)
	}
	assertLifecycleDefaults(ctx, t, env)
}

func assertLifecycleDefaults(ctx context.Context, t *testing.T, env *testenv.Env) {
	t.Helper()
	var src, strategy, fs string
	var disk bool
	if err := env.Data.Pool.QueryRow(ctx, `SELECT update_source, reboot_strategy, data_fs, data_disk_enabled
		FROM profiles WHERE name = 'fc'`).Scan(&src, &strategy, &fs, &disk); err != nil {
		t.Fatal(err)
	}
	if src != "" || strategy != "reboot" || fs != "ext4" || disk {
		t.Errorf("flatcar defaults = %q %q %q %v", src, strategy, fs, disk)
	}
	var wipe, requested bool
	var dataDisk string
	if err := env.Data.Pool.QueryRow(ctx, `SELECT m.data_disk, m.wipe_data_next_install, s.data_wipe_requested
		FROM machines m JOIN provisioning_sessions s ON s.machine_id = m.id WHERE m.name = 'm1'`).
		Scan(&dataDisk, &wipe, &requested); err != nil {
		t.Fatal(err)
	}
	if dataDisk != "" || wipe || requested {
		t.Errorf("machine/session defaults = %q %v %v", dataDisk, wipe, requested)
	}
	var pk string
	if err := env.Data.Pool.QueryRow(ctx, `SELECT string_agg(a.attname, ',' ORDER BY a.attnum)
		FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
		WHERE i.indrelid = 'media_pins'::regclass AND i.indisprimary`).Scan(&pk); err != nil || pk != "kind,version" {
		t.Errorf("media_pins primary key = %q (%v)", pk, err)
	}
}
