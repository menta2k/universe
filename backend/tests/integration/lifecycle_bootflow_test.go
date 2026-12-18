package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

// dataDiskMachine adds a data-disk profile and a machine using it.
func (fs *flatcarStack) dataDiskMachine(t *testing.T, name, mac string, wipe bool) (machineID, sessionID string) {
	t.Helper()
	ctx := context.Background()
	var profileID string
	if err := fs.env.Data.Pool.QueryRow(ctx, `INSERT INTO profiles (name, os_family, release, ssh_authorized_keys,
		install_disk, data_disk_enabled, data_fs) VALUES ($1, 'flatcar', 'stable', ARRAY['ssh-ed25519 AAAA t@e'],
		'/dev/disk/by-id/virtio-OS0', true, 'ext4') RETURNING id`, "fc-dd-"+name).Scan(&profileID); err != nil {
		t.Fatalf("seed profile: %v", err)
	}
	m, err := fs.machines.Register(ctx, biz.RegisterInput{MAC: mac, Name: name, ProfileID: profileID,
		DataDisk: "/dev/disk/by-id/virtio-DATA0"})
	if err != nil {
		t.Fatal(err)
	}
	if wipe {
		arm := true
		if _, err := fs.machines.Update(ctx, m.ID, biz.MachineUpdate{WipeDataNextInstall: &arm}); err != nil {
			t.Fatal(err)
		}
	}
	armed, err := fs.machines.Provision(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	return m.ID, armed.ActiveSessionID
}

// T021: the data disk reaches the rendered config, a foreign data disk is
// reported with its evidence, and verification requires the data checks.
func TestFlatcarDataDiskBootFlow(t *testing.T) {
	fs := newFlatcarStack(t)
	_, sid := fs.dataDiskMachine(t, "dd1", "52:54:00:dd:10:01", true)
	script, _ := get(t, fs.ts.URL+"/boot/ipxe/52:54:00:dd:10:01")
	m := ignitionTokRe.FindStringSubmatch(script)
	if m == nil {
		t.Fatalf("ipxe: %s", script)
	}
	cfg, code := get(t, fs.ts.URL+"/boot/ignition/"+m[1])
	outer := ignFiles(t, cfg)
	target := outer["/opt/netbootd/target.ign"]
	twice := outer["/opt/netbootd/install.sh"] + target + ignFiles(t, target)["/opt/netbootd/verify.sh"]
	for _, want := range []string{"DATA_DISK='/dev/disk/by-id/virtio-DATA0'", "DATA_WIPE='1'", "preflight_data_disk",
		`"label": "nb-data"`, `"wipeTable": true`, "var-lib-docker.mount", "add data_disk_mounted"} {
		if code != 200 || !strings.Contains(twice, want) {
			t.Errorf("config lacks %q", want)
		}
	}
	// The install fails on a foreign data disk: reason and found are kept.
	form := url.Values{"status": {"failed"}, "reason": {"data_disk_foreign"}, "found": {"xfs label=backup"}}
	if code := fs.report(t, m[1], form); code != http.StatusNoContent {
		t.Fatalf("report = %d", code)
	}
	s := fs.session(t, sid)
	if s.State != biz.SessionFailed || s.Evidence["reason"] != "data_disk_foreign" || s.Evidence["found"] != "xfs label=backup" {
		t.Errorf("session = %s %v", s.State, s.Evidence)
	}
	if !s.DataWipeRequested {
		t.Error("session does not record the consumed wipe")
	}
}

func TestFlatcarDataDiskVerifyRequiresDataChecks(t *testing.T) {
	fs := newFlatcarStack(t)
	_, sid := fs.dataDiskMachine(t, "dd2", "52:54:00:dd:10:02", false)
	install, verify := fs.boot(t, "52:54:00:dd:10:02")
	if code := fs.report(t, install, url.Values{"status": {"ok"}}); code != http.StatusNoContent {
		t.Fatalf("report = %d", code)
	}
	// The 002 checks alone (no data_disk_mounted / docker_on_data_disk).
	if code := fs.verify(t, verify, ""); code != http.StatusBadRequest {
		t.Fatalf("verify = %d, want 400 (missing required checks)", code)
	}
	if s := fs.session(t, sid); s.State != biz.SessionFailed {
		t.Errorf("state = %s, want failed without the data-disk checks", s.State)
	}
}

// ignFiles decodes an Ignition config's data-URL files by path.
func ignFiles(t *testing.T, cfg string) map[string]string {
	t.Helper()
	var doc struct {
		Storage struct {
			Files []struct {
				Path     string `json:"path"`
				Contents struct {
					Source string `json:"source"`
				} `json:"contents"`
			} `json:"files"`
		} `json:"storage"`
	}
	if err := json.Unmarshal([]byte(cfg), &doc); err != nil {
		t.Fatalf("parse ignition: %v", err)
	}
	out := map[string]string{}
	for _, f := range doc.Storage.Files {
		if rest, ok := strings.CutPrefix(f.Contents.Source, "data:,"); ok {
			text, err := url.PathUnescape(rest)
			if err != nil {
				t.Fatalf("%s: %v", f.Path, err)
			}
			out[f.Path] = text
		}
	}
	return out
}
