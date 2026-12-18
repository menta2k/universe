package integration

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

func execOK(t *testing.T, db *pgxpool.Pool, q string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), q); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

// TestMigrateFlatcarBackfillAndConstraints covers 0007/0008 (T005): existing
// Ubuntu rows are backfilled, new constraints hold, and down works when no
// Flatcar data exists.
func TestMigrateFlatcarBackfillAndConstraints(t *testing.T) {
	dsn := testenv.NewDatabase(t)
	if err := data.MigrateTo(dsn, 6); err != nil {
		t.Fatalf("migrate to 6: %v", err)
	}
	env := testenv.Connect(t, dsn)
	ctx := context.Background()
	db := env.Data.Pool

	execOK(t, db, `INSERT INTO profiles (name, ubuntu_release, ssh_authorized_keys) VALUES ('old', 'jammy', '{"ssh-ed25519 AAAA k"}')`)
	execOK(t, db, `INSERT INTO boot_artifacts (kind, ubuntu_release, filename, path, size_bytes, sha256)
		VALUES ('kernel', 'jammy', 'jammy-vmlinuz', '/x', 1, repeat('a', 64))`)

	if err := data.MigrateTo(dsn, 8); err != nil {
		t.Fatalf("migrate to 8: %v", err)
	}

	var fam, rel string
	if err := db.QueryRow(ctx, `SELECT os_family::text, release FROM profiles WHERE name='old'`).Scan(&fam, &rel); err != nil {
		t.Fatal(err)
	}
	if fam != "ubuntu" || rel != "jammy" {
		t.Errorf("profile backfill = %s/%s", fam, rel)
	}
	if err := db.QueryRow(ctx, `SELECT os_family::text, release FROM boot_artifacts WHERE filename='jammy-vmlinuz'`).Scan(&fam, &rel); err != nil {
		t.Fatal(err)
	}
	if fam != "ubuntu" || rel != "jammy" {
		t.Errorf("artifact backfill = %s/%s", fam, rel)
	}
	var cols int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name='provisioning_sessions' AND column_name IN ('verifying_since','install_started_at')`).Scan(&cols); err != nil || cols != 2 {
		t.Errorf("session columns = %d (%v)", cols, err)
	}
	execOK(t, db, `SELECT 'verifying'::session_state, 'flatcar_image'::artifact_kind, 'signature'::artifact_kind,
		'media_verify'::event_phase, 'verify_report'::event_phase`)

	bad := map[string]string{
		"flatcar+jammy":       `INSERT INTO profiles (name, os_family, release, ssh_authorized_keys) VALUES ('b1','flatcar','jammy','{"k"}')`,
		"ubuntu+install_disk": `INSERT INTO profiles (name, release, install_disk, ssh_authorized_keys) VALUES ('b2','noble','/dev/sda','{"k"}')`,
		"ubuntu+firewall":     `INSERT INTO profiles (name, release, firewall_allow, ssh_authorized_keys) VALUES ('b3','noble','{"tcp/80"}','{"k"}')`,
		"flatcar no keys":     `INSERT INTO profiles (name, os_family, release, ssh_authorized_keys, install_password_hash) VALUES ('b4','flatcar','stable','{}','$6$x')`,
		"flatcar bad version": `INSERT INTO profiles (name, os_family, release, flatcar_version, ssh_authorized_keys) VALUES ('b5','flatcar','stable','current','{"k"}')`,
		"flatcar kernel no release": `INSERT INTO boot_artifacts (kind, os_family, version, filename, path, size_bytes, sha256)
			VALUES ('kernel','flatcar','1.2.3','f-k','/x',1,repeat('a',64))`,
	}
	for name, q := range bad {
		if _, err := db.Exec(ctx, q); err == nil {
			t.Errorf("%s: constraint did not fire", name)
		}
	}
	execOK(t, db, `INSERT INTO profiles (name, os_family, release, install_disk, firewall_allow, ssh_authorized_keys)
		VALUES ('fc','flatcar','stable','/dev/sda','{"tcp/6443"}','{"k"}')`)

	// Down refuses while Flatcar data exists, then succeeds once it is gone.
	if err := data.MigrateTo(dsn, 6); err == nil {
		t.Fatal("down migrated despite Flatcar profile")
	}
	// golang-migrate marks the target (7) dirty before running 0008.down; the
	// refused down rolled back, so the schema is still at 8.
	execOK(t, db, `UPDATE schema_migrations SET version = 8, dirty = false`)
	execOK(t, db, `DELETE FROM profiles WHERE os_family='flatcar'`)
	if err := data.MigrateTo(dsn, 6); err != nil {
		t.Fatalf("down to 6: %v", err)
	}
	if err := db.QueryRow(ctx, `SELECT ubuntu_release::text FROM profiles WHERE name='old'`).Scan(&rel); err != nil || rel != "jammy" {
		t.Errorf("down restore = %q (%v)", rel, err)
	}
}
