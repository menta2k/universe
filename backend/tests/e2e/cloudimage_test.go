//go:build e2e

package e2e

// Ubuntu cloud-image end-to-end install (spec 004, quickstart). It drives real
// QEMU VMs against a running netbootd on the e2e bridges (no internet route)
// and needs, beyond the shared Flatcar e2e environment:
//
//	NETBOOT_E2E=1             opt in
//	NBTEST_CLOUD_DIR          a directory with the prepared image to upload
//	NBTEST_CLOUD_FILE         the image file name (default disk.raw.zst)
//	NBTEST_CLOUD_VERSION      its version (YYYYMMDD or YYYYMMDD.N)
//	NBTEST_CLOUD_RELEASE      release codename (default noble)
//	NBTEST_CLOUD_USER         the install user the seed creates (default ubuntu)
//
// netbootd must run with boot.verify_url on the production bridge (192.0.2.1),
// exactly as the Flatcar e2e requires. The covered success criteria are
// SC-001 (under ten minutes), SC-002 (BIOS and UEFI), SC-003 (SSH login),
// SC-006 (only the expected ports), and SC-008 (a minimal package set and ten
// installs in a row).

import (
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCloudImageInstall(t *testing.T) {
	if os.Getenv("NETBOOT_E2E") != "1" {
		t.Skip("set NETBOOT_E2E=1 with the e2e bridges and netbootd running")
	}
	requireTools(t, "qemu-system-x86_64", "qemu-img", "ssh", "ssh-keygen")
	dir := mustEnv(t, "NBTEST_CLOUD_DIR")
	version := mustEnv(t, "NBTEST_CLOUD_VERSION")
	release := envOr("NBTEST_CLOUD_RELEASE", "noble")
	file := envOr("NBTEST_CLOUD_FILE", "disk.raw.zst")
	user := envOr("NBTEST_CLOUD_USER", "ubuntu")

	api := newAPI(t)
	api.uploadCloudImage(t, dir, file, release, version)
	api.waitCloudImageReady(t, version, 5*time.Minute)
	key, pub := sshKey(t)

	// SC-002: the same image installs under both firmwares. SC-001: each run
	// finishes (install and verification) within ten minutes.
	for i, fw := range []string{"bios", "uefi"} {
		t.Run(fw, func(t *testing.T) {
			mac := fmt.Sprintf("52:54:00:c1:e2:%02x", i+1)
			prodMAC := fmt.Sprintf("52:54:00:c1:e3:%02x", i+1)
			addr := fmt.Sprintf("192.0.2.%d", 60+i)
			profile := api.cloudProfile(t, "e2e-ci-"+fw, release, version, pub)
			machine := api.provisionFirmware(t, "ci-e2e-"+fw, mac, profile, addr, fw)

			start := time.Now()
			vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", fw)
			defer vm.stop()

			api.waitSessionState(t, machine, "verifying", 8*time.Minute)
			sess := api.waitSessionState(t, machine, "completed", 10*time.Minute-time.Since(start))
			if d := time.Since(start); d > 10*time.Minute {
				t.Errorf("install took %s, want < 10m (SC-001)", d)
			}
			t.Logf("%s install verified in %s", fw, time.Since(start).Round(time.Second))

			target := user + "@" + addr
			// SC-003: the seeded user logs in by key; passwords are refused.
			if out, err := sshRun(key, target, "hostname"); err != nil || strings.TrimSpace(out) != "ci-e2e-"+fw {
				t.Errorf("ssh hostname = %q, %v", out, err)
			}
			if out, err := sshPasswordAttempt(target); err == nil ||
				!strings.Contains(out, "Permission denied (publickey)") {
				t.Errorf("password auth not refused: %v %s", err, out)
			}
			// SC-006: the firewall drops everything but SSH.
			assertPortOpen(t, addr+":22")
			assertPortDropped(t, addr+":8080")
			if out, err := sshRun(key, target, "sudo nft list table inet netbootd"); err != nil ||
				!strings.Contains(out, "policy drop") {
				t.Errorf("firewall ruleset: %v\n%s", err, out)
			}
			// SC-008: a minimal system stays well under 300 packages.
			if n := api.packageCount(t, key, target); n >= 300 {
				t.Errorf("installed %d packages, want < 300 (SC-008)", n)
			}
			api.requireVerifyCheck(t, sess, "root_disk", "")
			// After a completed install the machine stops netbooting.
			if body := api.bootScript(t, mac); body != "#!ipxe\nexit\n" {
				t.Errorf("netboot after install = %q, want exit", body)
			}
		})
	}

	// SC-008: ten installs in a row on one machine all complete.
	t.Run("ten installs in a row", func(t *testing.T) {
		if testing.Short() {
			t.Skip("skipped in -short")
		}
		const mac, prodMAC, addr = "52:54:00:c1:e2:10", "52:54:00:c1:e3:10", "192.0.2.70"
		profile := api.cloudProfile(t, "e2e-ci-repeat", release, version, pub)
		machine := api.provisionFirmware(t, "ci-e2e-repeat", mac, profile, addr, "uefi")
		for i := 0; i < 10; i++ {
			if i > 0 {
				api.reArm(t, machine)
			}
			vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi")
			api.waitSessionState(t, machine, "completed", 10*time.Minute)
			vm.stop()
			t.Logf("install %d/10 completed", i+1)
		}
	})
}

// TestCloudImageDataDisk covers the second-disk story (SC-009, SC-010) and
// that every reportable failure carries its reason (SC-007).
func TestCloudImageDataDisk(t *testing.T) {
	if os.Getenv("NETBOOT_E2E") != "1" {
		t.Skip("set NETBOOT_E2E=1 with the e2e bridges and netbootd running")
	}
	requireTools(t, "qemu-system-x86_64", "qemu-img", "ssh", "ssh-keygen", "mkfs.ext4")
	dir := mustEnv(t, "NBTEST_CLOUD_DIR")
	version := mustEnv(t, "NBTEST_CLOUD_VERSION")
	release := envOr("NBTEST_CLOUD_RELEASE", "noble")
	user := envOr("NBTEST_CLOUD_USER", "ubuntu")
	api := newAPI(t)
	api.uploadCloudImage(t, dir, envOr("NBTEST_CLOUD_FILE", "disk.raw.zst"), release, version)
	api.waitCloudImageReady(t, version, 5*time.Minute)
	key, pub := sshKey(t)

	// A data disk is addressed by a stable by-id path; QEMU exposes the serial
	// as /dev/disk/by-id/...-<serial>.
	const dataSerial = "nbdata0"
	dataID := "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_" + dataSerial

	t.Run("keep across reinstall, then wipe", func(t *testing.T) {
		const mac, prodMAC, addr = "52:54:00:c1:d0:01", "52:54:00:c1:d1:01", "192.0.2.80"
		profile := api.cloudDataProfile(t, "e2e-ci-keep", release, version, pub, "/data")
		machine := api.provisionData(t, "ci-keep", mac, profile, addr, dataID)
		data := rawDisk(t, "data", "")
		target := user + "@" + addr

		// First install, write a marker on the data disk.
		vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi",
			"--disk", data+":serial="+dataSerial)
		api.waitSessionState(t, machine, "completed", 10*time.Minute)
		vm.stop()
		if out, err := sshRun(key, target, "sudo touch /data/keepme && ls /data"); err != nil ||
			!strings.Contains(out, "keepme") {
			t.Fatalf("write marker: %v\n%s", err, out)
		}

		// Reinstall (no wipe): the marker survives (SC-009).
		api.reArm(t, machine)
		vm = bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi",
			"--disk", data+":serial="+dataSerial)
		api.waitSessionState(t, machine, "completed", 10*time.Minute)
		vm.stop()
		if out, err := sshRun(key, target, "ls /data"); err != nil || !strings.Contains(out, "keepme") {
			t.Errorf("marker lost across reinstall: %v\n%s", err, out)
		}

		// Arm wipe and reinstall: the marker is gone (SC-010).
		api.armWipe(t, machine)
		vm = bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi",
			"--disk", data+":serial="+dataSerial)
		api.waitSessionState(t, machine, "completed", 10*time.Minute)
		vm.stop()
		if out, err := sshRun(key, target, "ls /data"); err != nil || strings.Contains(out, "keepme") {
			t.Errorf("marker survived a wipe: %v\n%s", err, out)
		}
	})

	// A foreign disk (not a netbootd data disk) is refused with a reason when
	// the wipe flag is not set (SC-007).
	t.Run("foreign disk refused", func(t *testing.T) {
		const mac, prodMAC, addr = "52:54:00:c1:d0:02", "52:54:00:c1:d1:02", "192.0.2.81"
		profile := api.cloudDataProfile(t, "e2e-ci-foreign", release, version, pub, "/data")
		machine := api.provisionData(t, "ci-foreign", mac, profile, addr, dataID)
		data := rawDisk(t, "foreign", "other") // pre-formatted ext4, label "other"
		vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi",
			"--disk", data+":serial="+dataSerial)
		defer vm.stop()
		sess := api.waitSessionState(t, machine, "failed", 8*time.Minute)
		if sess.evidence["reason"] != "data_disk_foreign" {
			t.Errorf("evidence = %v, want reason data_disk_foreign", sess.evidence)
		}
	})

	// The installed system boots when the data disk is absent (nofail), with
	// the mount point locked (SC-010 restart-without-disk).
	t.Run("restart without the data disk", func(t *testing.T) {
		const mac, prodMAC, addr = "52:54:00:c1:d0:03", "52:54:00:c1:d1:03", "192.0.2.82"
		profile := api.cloudDataProfile(t, "e2e-ci-nodisk", release, version, pub, "/data")
		machine := api.provisionData(t, "ci-nodisk", mac, profile, addr, dataID)
		data := rawDisk(t, "data", "")
		vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi",
			"--disk", data+":serial="+dataSerial)
		api.waitSessionState(t, machine, "completed", 10*time.Minute)
		vm.stop()
		// Boot again with the data disk removed: SSH still answers.
		vm = bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi", "--no-pxe")
		defer vm.stop()
		target := user + "@" + addr
		waitSSH(t, key, target, 3*time.Minute)
		if out, err := sshRun(key, target, "test -d /data && lsattr -d /data"); err != nil {
			t.Errorf("mount point missing without the disk: %v\n%s", err, out)
		}
	})
}

// TestCloudImagePackagesAndCommands covers US6: a first-boot command that
// fails is named in the session (SC-007), and a package plus a passing command
// take effect on a host with a reachable mirror.
func TestCloudImagePackagesAndCommands(t *testing.T) {
	if os.Getenv("NETBOOT_E2E") != "1" {
		t.Skip("set NETBOOT_E2E=1 with the e2e bridges and netbootd running")
	}
	requireTools(t, "qemu-system-x86_64", "qemu-img", "ssh", "ssh-keygen")
	dir := mustEnv(t, "NBTEST_CLOUD_DIR")
	version := mustEnv(t, "NBTEST_CLOUD_VERSION")
	release := envOr("NBTEST_CLOUD_RELEASE", "noble")
	user := envOr("NBTEST_CLOUD_USER", "ubuntu")
	api := newAPI(t)
	api.uploadCloudImage(t, dir, envOr("NBTEST_CLOUD_FILE", "disk.raw.zst"), release, version)
	api.waitCloudImageReady(t, version, 5*time.Minute)
	key, pub := sshKey(t)

	// A failing command fails verification and names the command in the session.
	t.Run("failing command is reported", func(t *testing.T) {
		const mac, prodMAC, addr = "52:54:00:c1:c0:01", "52:54:00:c1:c1:01", "192.0.2.90"
		profile := api.cloudProfileExtra(t, "e2e-ci-badcmd", release, version, pub, map[string]any{
			"late_commands": []string{"true", "exit 7"},
		})
		machine := api.provisionFirmware(t, "ci-badcmd", mac, profile, addr, "uefi")
		vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi")
		defer vm.stop()
		api.waitSessionState(t, machine, "verifying", 8*time.Minute)
		sess := api.waitSessionState(t, machine, "failed", 6*time.Minute)
		failed, _ := sess.evidence["failed_checks"].([]any)
		found := false
		for _, f := range failed {
			if f == "commands" {
				found = true
			}
		}
		if !found {
			t.Errorf("evidence should list the failed commands check: %v", sess.evidence)
		}
	})

	// A package install and a passing command take effect (needs a mirror).
	t.Run("package and command applied", func(t *testing.T) {
		if os.Getenv("NBTEST_APT_READY") == "" {
			t.Skip("set NBTEST_APT_READY=1 with a reachable archive.ubuntu.com mirror")
		}
		const mac, prodMAC, addr = "52:54:00:c1:c0:02", "52:54:00:c1:c1:02", "192.0.2.91"
		profile := api.cloudProfileExtra(t, "e2e-ci-pkg", release, version, pub, map[string]any{
			"packages":      []string{"cowsay"},
			"late_commands": []string{"touch /etc/netbootd-ran"},
		})
		machine := api.provisionFirmware(t, "ci-pkg", mac, profile, addr, "uefi")
		vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi")
		defer vm.stop()
		api.waitSessionState(t, machine, "completed", 10*time.Minute)
		target := user + "@" + addr
		if out, err := sshRun(key, target, "dpkg-query -W cowsay && test -f /etc/netbootd-ran"); err != nil {
			t.Errorf("package or command did not take effect: %v\n%s", err, out)
		}
	})
}

// --- cloud-image API ----------------------------------------------------------

// uploadCloudImage stores a prepared image file for the given release/version,
// streaming it instead of buffering the multi-GB body.
func (a *apiClient) uploadCloudImage(t *testing.T, dir, file, release, version string) {
	t.Helper()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() { _ = pw.CloseWithError(writeCloudParts(mw, filepath.Join(dir, file), release, version)) }()
	req, err := http.NewRequest("POST", a.base+"/api/v1/artifacts", pr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	a.send(t, req, nil)
}

func writeCloudParts(mw *multipart.Writer, path, release, version string) error {
	for _, kv := range [][2]string{{"os_family", "ubuntu_cloud"}, {"kind", "cloud_image"}, {"release", release}, {"version", version}} {
		if err := mw.WriteField(kv[0], kv[1]); err != nil {
			return err
		}
	}
	w, err := mw.CreateFormFile("file", filepath.Base(path))
	if err != nil {
		return err
	}
	f, err := os.Open(path) // #nosec G304 -- operator-provided e2e fixture
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err := io.Copy(w, f); err != nil {
		return err
	}
	return mw.Close()
}

// waitCloudImageReady polls the image list until the version is ready (prepare
// writes the disk image and its support packages).
func (a *apiClient) waitCloudImageReady(t *testing.T, version string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		var reply struct {
			Images []struct {
				Version string `json:"version"`
				State   string `json:"state"`
				Error   string `json:"error"`
			} `json:"images"`
		}
		a.call(t, "GET", "/api/v1/artifacts/cloud-images", nil, &reply)
		for _, img := range reply.Images {
			if img.Version != version {
				continue
			}
			switch img.State {
			case "ready":
				return
			case "failed":
				t.Fatalf("cloud image %s failed to prepare: %s", version, img.Error)
			}
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("cloud image %s not ready within %s", version, within)
}

func (a *apiClient) cloudProfile(t *testing.T, name, release, version, pubKey string) string {
	t.Helper()
	var p struct {
		ID string `json:"id"`
	}
	a.call(t, "POST", "/api/v1/profiles", map[string]any{
		"name": fmt.Sprintf("%s-%d", name, time.Now().UnixNano()), "os_family": "ubuntu_cloud", "release": release,
		"cloud_image_version": version, "install_disk": "/dev/vda",
		"ssh_authorized_keys": []string{pubKey}, "default_dns": []string{prodGateway},
	}, &p)
	t.Cleanup(func() { a.delete("/api/v1/profiles/" + p.ID) })
	return p.ID
}

// cloudProfileExtra is cloudProfile with extra profile fields merged in (US6
// packages and first-boot commands).
func (a *apiClient) cloudProfileExtra(t *testing.T, name, release, version, pubKey string, extra map[string]any) string {
	t.Helper()
	body := map[string]any{
		"name": fmt.Sprintf("%s-%d", name, time.Now().UnixNano()), "os_family": "ubuntu_cloud", "release": release,
		"cloud_image_version": version, "install_disk": "/dev/vda",
		"ssh_authorized_keys": []string{pubKey}, "default_dns": []string{prodGateway},
	}
	for k, v := range extra {
		body[k] = v
	}
	var p struct {
		ID string `json:"id"`
	}
	a.call(t, "POST", "/api/v1/profiles", body, &p)
	t.Cleanup(func() { a.delete("/api/v1/profiles/" + p.ID) })
	return p.ID
}

// provisionFirmware registers and provisions a machine with a chosen firmware.
func (a *apiClient) provisionFirmware(t *testing.T, name, mac, profileID, addr, fw string) string {
	t.Helper()
	firmware := "uefi_x64"
	if fw == "bios" {
		firmware = "bios"
	}
	var m struct {
		ID string `json:"id"`
	}
	a.call(t, "POST", "/api/v1/machines", map[string]any{
		"mac": mac, "name": name, "firmware": firmware, "profile_id": profileID,
		"install_network": map[string]any{"address": addr + "/24", "gateway": prodGateway},
	}, &m)
	t.Cleanup(func() { a.delete("/api/v1/machines/" + m.ID) })
	a.call(t, "POST", "/api/v1/machines/"+m.ID+"/provision", map[string]any{}, nil)
	return m.ID
}

// reArm opens a fresh install session on an already-registered machine.
func (a *apiClient) reArm(t *testing.T, machineID string) {
	t.Helper()
	a.call(t, "POST", "/api/v1/machines/"+machineID+"/provision", map[string]any{}, nil)
}

// armWipe sets the one-shot wipe flag for the next install.
func (a *apiClient) armWipe(t *testing.T, machineID string) {
	t.Helper()
	a.call(t, "PATCH", "/api/v1/machines/"+machineID, map[string]any{"wipe_data_next_install": true}, nil)
	a.reArm(t, machineID)
}

func (a *apiClient) cloudDataProfile(t *testing.T, name, release, version, pubKey, mount string) string {
	t.Helper()
	var p struct {
		ID string `json:"id"`
	}
	a.call(t, "POST", "/api/v1/profiles", map[string]any{
		"name": fmt.Sprintf("%s-%d", name, time.Now().UnixNano()), "os_family": "ubuntu_cloud", "release": release,
		"cloud_image_version": version, "install_disk": osDiskID, "data_disk_enabled": true,
		"data_mount": mount, "data_fs": "ext4", "ssh_authorized_keys": []string{pubKey},
		"default_dns": []string{prodGateway},
	}, &p)
	t.Cleanup(func() { a.delete("/api/v1/profiles/" + p.ID) })
	return p.ID
}

// provisionData registers and provisions a machine with a data disk.
func (a *apiClient) provisionData(t *testing.T, name, mac, profileID, addr, dataID string) string {
	t.Helper()
	var m struct {
		ID string `json:"id"`
	}
	a.call(t, "POST", "/api/v1/machines", map[string]any{
		"mac": mac, "name": name, "firmware": "uefi_x64", "profile_id": profileID, "data_disk": dataID,
		"install_network": map[string]any{"address": addr + "/24", "gateway": prodGateway},
	}, &m)
	t.Cleanup(func() { a.delete("/api/v1/machines/" + m.ID) })
	a.call(t, "POST", "/api/v1/machines/"+m.ID+"/provision", map[string]any{}, nil)
	return m.ID
}

// rawDisk creates a raw disk image; a non-empty label pre-formats it as ext4
// so the data-disk preflight sees a foreign disk.
func rawDisk(t *testing.T, name, label string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name+".raw")
	if out, err := exec.Command("qemu-img", "create", "-f", "raw", p, "2G").CombinedOutput(); err != nil {
		t.Fatalf("qemu-img: %v %s", err, out)
	}
	if label != "" {
		if out, err := exec.Command("mkfs.ext4", "-F", "-L", label, p).CombinedOutput(); err != nil {
			t.Fatalf("mkfs.ext4: %v %s", err, out)
		}
	}
	return p
}

// waitSSH polls until the host answers SSH or the deadline passes.
func waitSSH(t *testing.T, key, target string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if _, err := sshRun(key, target, "true"); err == nil {
			return
		}
		time.Sleep(5 * time.Second)
	}
	t.Fatalf("%s did not answer SSH within %s", target, within)
}

// packageCount returns the number of installed dpkg packages.
func (a *apiClient) packageCount(t *testing.T, key, target string) int {
	t.Helper()
	out, err := sshRun(key, target, "dpkg-query -f '.\\n' -W | wc -l")
	if err != nil {
		t.Fatalf("count packages: %v\n%s", err, out)
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		t.Fatalf("package count %q: %v", out, err)
	}
	return n
}

// --- port checks --------------------------------------------------------------

func assertPortOpen(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Errorf("port %s should be open: %v", addr, err)
		return
	}
	_ = conn.Close()
}

func assertPortDropped(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	var ne net.Error
	switch {
	case err == nil:
		_ = conn.Close()
		t.Errorf("port %s reachable on the installed host", addr)
	case !errors.As(err, &ne) || !ne.Timeout():
		t.Errorf("port %s should be dropped (timeout), got %v", addr, err)
	}
}
