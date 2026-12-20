package integration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

func readMigration(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "internal", "data", "migrations", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestMigrateCloudImage covers 0011/0012 (004 T008): existing rows stay as
// they are, the new values are usable right after migrating, the constraints
// keep the families apart, and a downgrade never drops cloud image profiles.
func TestMigrateCloudImage(t *testing.T) {
	dsn := testenv.NewDatabase(t)
	if err := data.MigrateTo(dsn, 10); err != nil {
		t.Fatalf("migrate to 10: %v", err)
	}
	env := testenv.Connect(t, dsn)
	ctx := context.Background()
	db := env.Data.Pool
	execOK(t, db, `INSERT INTO profiles (name, release, ssh_authorized_keys) VALUES ('ub', 'noble', '{"k"}')`)
	execOK(t, db, `INSERT INTO profiles (name, os_family, release, install_disk, ssh_authorized_keys,
		data_disk_enabled, data_fs, compose_version, update_source)
		VALUES ('fc', 'flatcar', 'stable', '/dev/sda', '{"k"}', true, 'xfs', '5.8.1', 'public')`)
	execOK(t, db, `INSERT INTO boot_artifacts (kind, os_family, release, filename, path, size_bytes, sha256)
		VALUES ('kernel', 'ubuntu', 'noble', 'k', '/k', 1, repeat('a', 64))`)
	snapshot := func(cols string) (out string) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT string_agg(to_jsonb(x)::text, E'\n' ORDER BY x.name)
			FROM (SELECT `+cols+` FROM profiles) x`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	var cols string
	if err := db.QueryRow(ctx, `SELECT string_agg(quote_ident(column_name), ',' ORDER BY ordinal_position)
		FROM information_schema.columns WHERE table_name = 'profiles'`).Scan(&cols); err != nil {
		t.Fatal(err)
	}
	before := snapshot(cols)

	if err := data.MigrateTo(dsn, 12); err != nil {
		t.Fatalf("migrate to 12: %v", err)
	}
	if after := snapshot(cols); after != before {
		t.Errorf("existing profiles changed\nbefore %s\nafter  %s", before, after)
	}
	execOK(t, db, `SELECT 'cloud_image'::artifact_kind, 'support_packages'::artifact_kind, 'media_prepare'::event_phase`)
	execOK(t, db, `INSERT INTO profiles (name, os_family, release, install_disk, ssh_authorized_keys, firewall_allow,
		data_disk_enabled, data_mount, cloud_image_version, guest_agent)
		VALUES ('cl', 'ubuntu_cloud', 'noble', '/dev/disk/by-id/a', '{"k"}', '{tcp/443}', true, '/srv/db', '20250220.1', true)`)
	execOK(t, db, `INSERT INTO boot_artifacts (kind, os_family, release, version, filename, path, size_bytes, sha256)
		VALUES ('cloud_image', 'ubuntu_cloud', 'noble', '20261211', 'c', '/c', 1, repeat('a', 64))`)
	execOK(t, db, `INSERT INTO cloud_images (release, version, state, source) VALUES ('noble', '20261211', 'downloading', 'fetched')`)

	for name, q := range map[string]string{
		"cloud jammy":                `UPDATE profiles SET release = 'jammy' WHERE name = 'cl'`,
		"cloud without key":          `UPDATE profiles SET ssh_authorized_keys = '{}' WHERE name = 'cl'`,
		"cloud bad version":          `UPDATE profiles SET cloud_image_version = '../x' WHERE name = 'cl'`,
		"cloud xfs":                  `UPDATE profiles SET data_fs = 'xfs' WHERE name = 'cl'`,
		"cloud butane":               `UPDATE profiles SET butane_extra = 'x' WHERE name = 'cl'`,
		"cloud flatcar version":      `UPDATE profiles SET flatcar_version = '1.2.3' WHERE name = 'cl'`,
		"cloud compose":              `UPDATE profiles SET compose_version = '5.8.1' WHERE name = 'cl'`,
		"cloud update source":        `UPDATE profiles SET update_source = 'public' WHERE name = 'cl'`,
		"mount without disk":         `UPDATE profiles SET data_disk_enabled = false WHERE name = 'cl'`,
		"flatcar guest agent":        `UPDATE profiles SET guest_agent = true WHERE name = 'fc'`,
		"flatcar data mount":         `UPDATE profiles SET data_mount = '/data' WHERE name = 'fc'`,
		"flatcar without key":        `UPDATE profiles SET ssh_authorized_keys = '{}' WHERE name = 'fc'`,
		"ubuntu image version":       `UPDATE profiles SET cloud_image_version = '20261211' WHERE name = 'ub'`,
		"ubuntu data disk":           `UPDATE profiles SET data_disk_enabled = true WHERE name = 'ub'`,
		"ubuntu install disk":        `UPDATE profiles SET install_disk = '/dev/sda' WHERE name = 'ub'`,
		"image of another family":    `UPDATE boot_artifacts SET os_family = 'ubuntu' WHERE filename = 'c'`,
		"image without version":      `UPDATE boot_artifacts SET version = '' WHERE filename = 'c'`,
		"unknown image state":        `UPDATE cloud_images SET state = 'done'`,
		"unknown image source":       `UPDATE cloud_images SET source = 'usb'`,
		"bad image version in table": `UPDATE cloud_images SET version = 'latest'`,
	} {
		if _, err := db.Exec(ctx, q); err == nil {
			t.Errorf("%s: constraint did not fire", name)
		}
	}

	down := func() (string, error) {
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		_, err = tx.Exec(ctx, readMigration(t, "0012_cloud_image_columns.down.sql"))
		if err != nil {
			return err.Error(), err
		}
		return "", nil
	}
	if msg, err := down(); err == nil || !strings.Contains(msg, "cannot migrate down: ") {
		t.Errorf("downgrade with a cloud image profile: %v", err)
	}
	execOK(t, db, `DELETE FROM profiles WHERE name = 'cl'`)
	execOK(t, db, `DELETE FROM boot_artifacts WHERE filename = 'c'`)
	if err := data.MigrateTo(dsn, 10); err != nil {
		t.Fatalf("down to 10: %v", err)
	}
	if got := snapshot(cols); got != before {
		t.Errorf("profiles changed by the round trip: %s", got)
	}
	if _, err := db.Exec(ctx, `UPDATE profiles SET data_disk_enabled = true WHERE name = 'ub'`); err == nil {
		t.Error("the old constraint was not restored")
	}
	if err := data.MigrateTo(dsn, 12); err != nil {
		t.Fatalf("up to 12 again: %v", err)
	}
}
