//go:build e2e

package e2e

// Flatcar day-2 lifecycle end to end (003: quickstart §2 and §3, tasks
// T035/T050/T064). Same environment as flatcar_install_test.go, plus:
//
//	NBTEST_COMPOSE_VERSION   a Compose version netbootd has mirrored (US3)
//	NBTEST_UPDATE_TO         a newer Flatcar version registered in Nebraska
//	                         for the profile's group (US2); netbootd must run
//	                         with boot_files.flatcar.update_server_url set
//
// Disks get virtio serials, so the install disk is
// /dev/disk/by-id/virtio-OS0 and the data disk /dev/disk/by-id/virtio-DATA0.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	osDiskID   = "/dev/disk/by-id/virtio-OS0"
	dataDiskID = "/dev/disk/by-id/virtio-DATA0"
)

// lifecycleProfile creates a Flatcar profile with a data disk plus extra
// fields.
func (a *apiClient) lifecycleProfile(t *testing.T, name, channel, pubKey string, extra map[string]any) string {
	t.Helper()
	in := map[string]any{
		"name": fmt.Sprintf("%s-%d", name, time.Now().Unix()), "os_family": "flatcar", "release": channel,
		"install_disk": osDiskID, "ssh_authorized_keys": []string{pubKey}, "default_dns": []string{prodGateway},
		"data_disk_enabled": true,
	}
	for k, v := range extra {
		in[k] = v
	}
	var p struct {
		ID string `json:"id"`
	}
	a.call(t, "POST", "/api/v1/profiles", in, &p)
	t.Cleanup(func() { a.delete("/api/v1/profiles/" + p.ID) })
	return p.ID
}

// dataMachine registers a machine with the data disk and provisions it.
func (a *apiClient) dataMachine(t *testing.T, name, mac, profileID, addr string) string {
	t.Helper()
	var m struct {
		ID string `json:"id"`
	}
	a.call(t, "POST", "/api/v1/machines", map[string]any{
		"mac": mac, "name": name, "firmware": "uefi_x64", "profile_id": profileID, "data_disk": dataDiskID,
		"install_network": map[string]any{"address": addr + "/24", "gateway": prodGateway},
	}, &m)
	t.Cleanup(func() { a.delete("/api/v1/machines/" + m.ID) })
	a.call(t, "POST", "/api/v1/machines/"+m.ID+"/provision", map[string]any{}, nil)
	return m.ID
}

func (a *apiClient) reprovision(t *testing.T, machineID string, wipe bool) {
	t.Helper()
	if wipe {
		a.call(t, "PATCH", "/api/v1/machines/"+machineID, map[string]any{"wipe_data_next_install": true}, nil)
	}
	a.call(t, "POST", "/api/v1/machines/"+machineID+"/provision", map[string]any{}, nil)
}

// mustSSH runs command on the host and fails the test on error.
func mustSSH(t *testing.T, key, target, command string) string {
	t.Helper()
	out, err := sshRun(key, target, command)
	if err != nil {
		t.Fatalf("ssh %q: %v\n%s", command, err, out)
	}
	return strings.TrimSpace(out)
}

// rebootInto reboots the host and waits for the session to reach want.
func rebootInto(t *testing.T, api *apiClient, key, target, machineID, want string) *sessionView {
	t.Helper()
	_, _ = sshRun(key, target, "sudo systemctl reboot")
	return api.waitSessionState(t, machineID, want, 12*time.Minute)
}

func fileSHA(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sleepImage builds an offline image holding coreutils sleep, so stacks need
// no registry.
const sleepImage = `tar -ch $(ldd /usr/bin/sleep | grep -o '/[^ ]*') /usr/bin/sleep 2>/dev/null | sudo docker import - nbtest/sleep:1`

func TestFlatcarLifecycle(t *testing.T) {
	if os.Getenv("NETBOOT_E2E") != "1" {
		t.Skip("set NETBOOT_E2E=1 with the e2e bridges and netbootd running")
	}
	requireTools(t, "qemu-system-x86_64", "qemu-img", "ssh", "ssh-keygen")
	dir := mustEnv(t, "NBTEST_FLATCAR_DIR")
	version := mustEnv(t, "NBTEST_FLATCAR_VERSION")
	channel := envOr("NBTEST_FLATCAR_CHANNEL", "stable")
	api := newAPI(t)
	api.uploadFlatcar(t, dir, channel, version)
	key, pub := sshKey(t)

	t.Run("data disk kept, wiped, and foreign refused (US1)", func(t *testing.T) {
		const mac, prodMAC, addr = "52:54:00:fc:e3:01", "52:54:00:fd:e3:01", "192.0.2.60"
		target := "core@" + addr
		profile := api.lifecycleProfile(t, "e2e-fc-data", channel, pub, nil)
		machine := api.dataMachine(t, "fc-e2e-data", mac, profile, addr)
		osDisk, dataDisk := qcow(t, "os"), qcow(t, "data")
		vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi",
			"--disk", osDisk+":OS0", "--disk", dataDisk+":DATA0")
		sess := api.waitSessionState(t, machine, "completed", 12*time.Minute)
		api.requireVerifyCheck(t, sess, "data_disk_mounted", "")
		api.requireVerifyCheck(t, sess, "docker_on_data_disk", "")
		mustSSH(t, key, target, "echo keep-me | sudo tee /var/lib/apps/marker && "+sleepImage)

		api.reprovision(t, machine, false)
		rebootInto(t, api, key, target, machine, "completed")
		if got := mustSSH(t, key, target, "cat /var/lib/apps/marker && sudo docker image inspect -f ok nbtest/sleep:1"); got != "keep-me\nok" {
			t.Errorf("after reinstall: %q, want marker and image kept", got)
		}

		api.reprovision(t, machine, true)
		sess = rebootInto(t, api, key, target, machine, "completed")
		if out, _ := sshRun(key, target, "ls /var/lib/apps; sudo docker images -q | wc -l"); strings.TrimSpace(out) != "0" {
			t.Errorf("after wipe: %q, want an empty data disk", out)
		}

		// Make the data disk foreign, then reinstall: the install must
		// fail before touching either disk.
		mustSSH(t, key, target, "sudo systemctl stop docker.socket docker containerd && "+
			"sudo umount -R /var/lib/docker /var/lib/containerd /var/lib/apps /var/mnt/data && "+
			"sudo wipefs -a "+dataDiskID+" && sudo mkfs.xfs -f -L backup "+dataDiskID)
		_, _ = sshRun(key, target, "sudo poweroff")
		vm.wait(t, 3*time.Minute)
		before := [2]string{fileSHA(t, osDisk), fileSHA(t, dataDisk)}
		api.reprovision(t, machine, false)
		vm = bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi", "--no-reboot",
			"--disk", osDisk+":OS0", "--disk", dataDisk+":DATA0")
		sess = api.waitSessionState(t, machine, "failed", 8*time.Minute)
		vm.stop()
		if sess.evidence["reason"] != "data_disk_foreign" || !strings.Contains(fmt.Sprint(sess.evidence["found"]), "xfs label=backup") {
			t.Errorf("evidence = %v, want data_disk_foreign with xfs label=backup", sess.evidence)
		}
		if after := [2]string{fileSHA(t, osDisk), fileSHA(t, dataDisk)}; after != before {
			t.Error("a disk image changed during the refused install")
		}
	})

	t.Run("compose stacks survive a reboot (US3)", func(t *testing.T) {
		compose := os.Getenv("NBTEST_COMPOSE_VERSION")
		if compose == "" {
			t.Skip("set NBTEST_COMPOSE_VERSION to a mirrored Compose version")
		}
		const mac, prodMAC, addr = "52:54:00:fc:e3:02", "52:54:00:fd:e3:02", "192.0.2.61"
		target := "core@" + addr
		profile := api.lifecycleProfile(t, "e2e-fc-compose", channel, pub, map[string]any{
			"compose_version": compose, "compose_stacks": []string{"web", "empty"}})
		machine := api.dataMachine(t, "fc-e2e-compose", mac, profile, addr)
		vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi",
			"--disk", qcow(t, "os")+":OS0", "--disk", qcow(t, "data")+":DATA0")
		defer vm.stop()
		sess := api.waitSessionState(t, machine, "completed", 12*time.Minute)
		api.requireVerifyCheck(t, sess, "compose_available", compose)
		mustSSH(t, key, target, sleepImage+" && sudo mkdir -p /var/lib/apps/web && "+
			`printf 'services:\n  web:\n    image: nbtest/sleep:1\n    command: ["/usr/bin/sleep", "infinity"]\n' | sudo tee /var/lib/apps/web/compose.yaml`)
		_, _ = sshRun(key, target, "sudo systemctl reboot")
		time.Sleep(30 * time.Second)
		var running string
		for deadline := time.Now().Add(5 * time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Second) {
			if out, err := sshRun(key, target, "sudo docker compose -f /var/lib/apps/web/compose.yaml ps --status running -q | wc -l"); err == nil {
				if running = strings.TrimSpace(out); running == "1" {
					break
				}
			}
		}
		if running != "1" {
			t.Errorf("web stack not running after reboot (%q)", running)
		}
		if got := mustSSH(t, key, target, "systemctl show -p ConditionResult --value netbootd-compose@empty.service; systemctl is-failed netbootd-compose@empty.service || true"); !strings.HasPrefix(got, "no") {
			t.Errorf("empty stack = %q, want a skipped (not failed) unit", got)
		}
		if got := mustSSH(t, key, target, "docker compose version --short"); strings.TrimPrefix(got, "v") != compose {
			t.Errorf("compose version = %q, want %s", got, compose)
		}
	})

	t.Run("update applied inside the maintenance window (US2)", func(t *testing.T) {
		to := os.Getenv("NBTEST_UPDATE_TO")
		if to == "" {
			t.Skip("set NBTEST_UPDATE_TO to a newer version registered in Nebraska")
		}
		const mac, prodMAC, addr = "52:54:00:fc:e3:03", "52:54:00:fd:e3:03", "192.0.2.62"
		target := "core@" + addr
		start := time.Now().UTC().Add(5 * time.Minute)
		profile := api.lifecycleProfile(t, "e2e-fc-update", channel, pub, map[string]any{
			"update_source": "internal", "reboot_strategy": "reboot",
			"window_start": start.Format("15:04"), "window_length": "1h"})
		machine := api.dataMachine(t, "fc-e2e-update", mac, profile, addr)
		vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi",
			"--disk", qcow(t, "os")+":OS0", "--disk", qcow(t, "data")+":DATA0")
		defer vm.stop()
		sess := api.waitSessionState(t, machine, "completed", 12*time.Minute)
		api.requireVerifyCheck(t, sess, "update_conf", "")
		bootID := mustSSH(t, key, target, "cat /proc/sys/kernel/random/boot_id")
		_, _ = sshRun(key, target, "sudo update_engine_client -check_for_update")
		for time.Now().Before(start.Add(-30 * time.Second)) {
			if id, err := sshRun(key, target, "cat /proc/sys/kernel/random/boot_id"); err == nil && strings.TrimSpace(id) != bootID {
				t.Fatalf("rebooted at %s, before the window at %s", time.Now().UTC().Format(time.TimeOnly), start.Format(time.TimeOnly))
			}
			time.Sleep(15 * time.Second)
		}
		var got string
		for deadline := start.Add(20 * time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Second) {
			id, err := sshRun(key, target, "cat /proc/sys/kernel/random/boot_id")
			if err == nil && strings.TrimSpace(id) != bootID {
				got = mustSSH(t, key, target, ". /etc/os-release && echo $VERSION")
				break
			}
		}
		if got != to {
			t.Errorf("after the window: version %q, want %s", got, to)
		}
	})
}
