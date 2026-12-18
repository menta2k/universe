//go:build e2e

package e2e

// Flatcar end-to-end install (quickstart §3, tasks T044/T045). It drives real
// QEMU VMs against a running netbootd and needs, beyond the Ubuntu e2e:
//
//	NETBOOT_E2E=1             opt in
//	NBTEST_API                admin API base   (default http://192.168.90.1:8080)
//	NBTEST_BOOT               boot-HTTP base   (default http://192.168.90.1:8082)
//	NBTEST_USER/NBTEST_PASSWORD  operator login (user default admin)
//	NBTEST_FLATCAR_DIR        a downloaded, signed Flatcar amd64 release
//	NBTEST_FLATCAR_VERSION    its version; NBTEST_FLATCAR_CHANNEL (stable)
//	NBTEST_VERIFY_TIMEOUT     e.g. 3m when netbootd runs with that
//	                          boot.verify_timeout: enables the timeout path
//
// The bridges come from scripts/netenv-up.sh (no internet route) and netbootd
// must run with boot.verify_url on the production bridge (192.0.2.1). The
// test runs as root: it adds an nftables rule to block the verify path.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	prodGateway = "192.0.2.1"
	fcMem       = "3072"
)

func TestFlatcarInstall(t *testing.T) {
	if os.Getenv("NETBOOT_E2E") != "1" {
		t.Skip("set NETBOOT_E2E=1 with the e2e bridges and netbootd running")
	}
	requireTools(t, "qemu-system-x86_64", "qemu-img", "ssh", "ssh-keygen", "nft")
	dir := mustEnv(t, "NBTEST_FLATCAR_DIR")
	version := mustEnv(t, "NBTEST_FLATCAR_VERSION")
	channel := envOr("NBTEST_FLATCAR_CHANNEL", "stable")

	api := newAPI(t)
	api.uploadFlatcar(t, dir, channel, version)
	key, pub := sshKey(t)

	t.Run("happy path", func(t *testing.T) {
		const mac, prodMAC, addr = "52:54:00:fc:e2:01", "52:54:00:fd:e2:01", "192.0.2.50"
		profile := api.flatcarProfile(t, "e2e-fc-happy", channel, "/dev/vda", pub)
		machine := api.provision(t, "fc-e2e-happy", mac, profile, addr)
		start := time.Now()
		vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi")
		defer vm.stop()

		api.waitSessionState(t, machine, "verifying", 8*time.Minute)
		sess := api.waitSessionState(t, machine, "completed", 10*time.Minute-time.Since(start))
		if d := time.Since(start); d > 10*time.Minute {
			t.Errorf("install took %s, want < 10m (SC-001)", d)
		}
		t.Logf("installed and verified in %s", time.Since(start).Round(time.Second))

		out, err := sshRun(key, "core@"+addr, "hostname")
		if err != nil || strings.TrimSpace(out) != "fc-e2e-happy" {
			t.Errorf("ssh hostname = %q, %v", out, err)
		}
		if out, err := sshPasswordAttempt("core@" + addr); err == nil ||
			!strings.Contains(out, "Permission denied (publickey)") {
			t.Errorf("password auth not refused: %v %s", err, out)
		}
		if out, err := sshRun(key, "core@"+addr, "sudo nft list table inet netbootd"); err != nil ||
			!strings.Contains(out, "policy drop") {
			t.Errorf("firewall ruleset: %v\n%s", err, out)
		}
		conn, err := net.DialTimeout("tcp", addr+":8080", 3*time.Second)
		var ne net.Error
		switch {
		case err == nil:
			_ = conn.Close()
			t.Error("port 8080 reachable on the installed host")
		case !errors.As(err, &ne) || !ne.Timeout():
			t.Errorf("port 8080 should be dropped (timeout), got %v", err)
		}
		if body := api.bootScript(t, mac); body != "#!ipxe\nexit\n" {
			t.Errorf("netboot after install = %q, want exit", body)
		}
		api.requireVerifyCheck(t, sess, "root_disk", "")
	})

	t.Run("install failure", func(t *testing.T) {
		const mac = "52:54:00:fc:e2:02"
		profile := api.flatcarProfile(t, "e2e-fc-baddisk", channel, "/dev/sdz", pub)
		machine := api.provision(t, "fc-e2e-baddisk", mac, profile, "192.0.2.51")
		vm := bootVM(t, "--mac", mac, "--prod-mac", "52:54:00:fd:e2:02", "--firmware", "uefi")
		defer vm.stop()
		sess := api.waitSessionState(t, machine, "failed", 8*time.Minute)
		if tail, _ := sess.evidence["log_tail"].(string); !strings.Contains(tail, "flatcar-install") {
			t.Errorf("log_tail lacks the flatcar-install error: %q", tail)
		}
	})

	t.Run("disk identity survives renamed disks (U4)", func(t *testing.T) {
		const mac, prodMAC = "52:54:00:fc:e2:03", "52:54:00:fd:e2:03"
		profile := api.flatcarProfile(t, "e2e-fc-twodisk", channel, "/dev/vdb", pub)
		machine := api.provision(t, "fc-e2e-twodisk", mac, profile, "192.0.2.52")
		spare, target := qcow(t, "spare"), qcow(t, "target")
		// Install: target is vdb. QEMU exits at the installer's reboot.
		vm := bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi", "--no-reboot",
			"--disk", spare, "--disk", target+":nbinstall")
		api.waitSessionState(t, machine, "verifying", 8*time.Minute)
		vm.wait(t, 3*time.Minute)
		// First boot with the order swapped: target is now vda.
		vm = bootVM(t, "--mac", mac, "--prod-mac", prodMAC, "--firmware", "uefi",
			"--disk", target+":nbinstall", "--disk", spare)
		defer vm.stop()
		sess := api.waitSessionState(t, machine, "completed", 8*time.Minute)
		api.requireVerifyCheck(t, sess, "root_disk", "serial:")
	})

	t.Run("verify timeout", func(t *testing.T) {
		timeout, err := time.ParseDuration(os.Getenv("NBTEST_VERIFY_TIMEOUT"))
		if err != nil {
			t.Skip("set NBTEST_VERIFY_TIMEOUT to netbootd's boot.verify_timeout (e.g. 3m)")
		}
		blockVerify(t)
		const mac = "52:54:00:fc:e2:04"
		profile := api.flatcarProfile(t, "e2e-fc-noverify", channel, "/dev/vda", pub)
		machine := api.provision(t, "fc-e2e-noverify", mac, profile, "192.0.2.53")
		vm := bootVM(t, "--mac", mac, "--prod-mac", "52:54:00:fd:e2:04", "--firmware", "uefi")
		defer vm.stop()
		api.waitSessionState(t, machine, "verifying", 8*time.Minute)
		sess := api.waitSessionState(t, machine, "failed", timeout+3*time.Minute)
		if sess.evidence["reason"] != "verify_timeout" {
			t.Errorf("evidence = %v, want reason verify_timeout", sess.evidence)
		}
	})
}

// --- VM -----------------------------------------------------------------------

type vmProc struct {
	cmd  *exec.Cmd
	done chan error
}

func bootVM(t *testing.T, args ...string) *vmProc {
	t.Helper()
	cmd := exec.Command(scriptPath(t, "boot-vm.sh"), args...)
	cmd.Env = append(os.Environ(), "E2E_VM_MEM="+fcMem)
	console, err := os.Create(filepath.Join(t.TempDir(), "console.log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = console, console
	if err := cmd.Start(); err != nil {
		t.Fatalf("start vm: %v", err)
	}
	t.Logf("vm console: %s", console.Name())
	vm := &vmProc{cmd: cmd, done: make(chan error, 1)}
	go func() { vm.done <- cmd.Wait() }()
	return vm
}

func (v *vmProc) stop() { _ = v.cmd.Process.Kill() }

func (v *vmProc) wait(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case <-v.done:
	case <-time.After(d):
		v.stop()
		t.Fatal("vm did not exit after the install reboot")
	}
}

func qcow(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name+".qcow2")
	if out, err := exec.Command("qemu-img", "create", "-f", "qcow2", p, "20G").CombinedOutput(); err != nil {
		t.Fatalf("qemu-img: %v %s", err, out)
	}
	return p
}

// blockVerify drops installed hosts' traffic to netbootd on the production
// bridge for the rest of the subtest.
func blockVerify(t *testing.T) {
	t.Helper()
	rules := fmt.Sprintf(`table inet nbtest_block {
  chain input { type filter hook input priority -10; ip saddr 192.0.2.0/24 ip daddr %s drop; }
}`, prodGateway)
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(rules)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot block the verify path (run as root): %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("nft", "delete", "table", "inet", "nbtest_block").Run() })
}

// --- SSH ----------------------------------------------------------------------

func sshKey(t *testing.T) (path, pub string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", path).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	b, err := os.ReadFile(path + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	return path, strings.TrimSpace(string(b))
}

var sshOpts = []string{"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
	"-o", "ConnectTimeout=10", "-o", "LogLevel=ERROR"}

func sshRun(key, target, command string) (string, error) {
	args := append(append([]string{"-i", key, "-o", "BatchMode=yes"}, sshOpts...), target, command)
	out, err := exec.Command("ssh", args...).CombinedOutput()
	return string(out), err
}

// sshPasswordAttempt offers only password auth; sshd must list publickey alone.
func sshPasswordAttempt(target string) (string, error) {
	args := append(append([]string{"-o", "BatchMode=yes", "-o", "PubkeyAuthentication=no",
		"-o", "PreferredAuthentications=password,keyboard-interactive"}, sshOpts...), target, "true")
	out, err := exec.Command("ssh", args...).CombinedOutput()
	return string(out), err
}

// --- admin API ----------------------------------------------------------------

type apiClient struct {
	base, boot string
	http       *http.Client
}

func newAPI(t *testing.T) *apiClient {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	a := &apiClient{
		base: envOr("NBTEST_API", "http://192.168.90.1:8080"),
		boot: envOr("NBTEST_BOOT", "http://192.168.90.1:8082"),
		http: &http.Client{Jar: jar, Timeout: 10 * time.Minute},
	}
	b, _ := json.Marshal(map[string]string{
		"username": envOr("NBTEST_USER", "admin"), "password": mustEnv(t, "NBTEST_PASSWORD"),
	})
	resp, err := a.http.Post(a.base+"/api/v1/auth/login", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login: HTTP %d", resp.StatusCode)
	}
	return a
}

type envelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
}

func (a *apiClient) send(t *testing.T, req *http.Request, out any) {
	t.Helper()
	resp, err := a.http.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil || !env.Success {
		t.Fatalf("%s %s: %d %s", req.Method, req.URL.Path, resp.StatusCode, body)
	}
	if out != nil {
		if err := json.Unmarshal(env.Data, out); err != nil {
			t.Fatalf("decode %s: %v", req.URL.Path, err)
		}
	}
}

func (a *apiClient) call(t *testing.T, method, path string, in, out any) {
	t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, a.base+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	a.send(t, req, out)
}

// uploadFlatcar uploads kernel, initrd and image, each with its signature,
// streaming the multi-hundred-MB image instead of buffering it.
func (a *apiClient) uploadFlatcar(t *testing.T, dir, channel, version string) {
	t.Helper()
	for kind, name := range map[string]string{
		"kernel":        "flatcar_production_pxe.vmlinuz",
		"initrd":        "flatcar_production_pxe_image.cpio.gz",
		"flatcar_image": "flatcar_production_image.bin.bz2",
	} {
		pr, pw := io.Pipe()
		mw := multipart.NewWriter(pw)
		go func() { _ = pw.CloseWithError(writeFlatcarParts(mw, dir, name, kind, channel, version)) }()
		req, err := http.NewRequest("POST", a.base+"/api/v1/artifacts", pr)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())
		a.send(t, req, nil)
	}
}

func writeFlatcarParts(mw *multipart.Writer, dir, name, kind, channel, version string) error {
	for _, kv := range [][2]string{{"os_family", "flatcar"}, {"kind", kind}, {"release", channel}, {"version", version}} {
		if err := mw.WriteField(kv[0], kv[1]); err != nil {
			return err
		}
	}
	for _, part := range [][2]string{{"file", name}, {"signature", name + ".sig"}} {
		w, err := mw.CreateFormFile(part[0], part[1])
		if err != nil {
			return err
		}
		f, err := os.Open(filepath.Join(dir, part[1]))
		if err != nil {
			return err
		}
		_, err = io.Copy(w, f)
		_ = f.Close()
		if err != nil {
			return err
		}
	}
	return mw.Close()
}

func (a *apiClient) flatcarProfile(t *testing.T, name, channel, disk, pubKey string) string {
	t.Helper()
	var p struct {
		ID string `json:"id"`
	}
	a.call(t, "POST", "/api/v1/profiles", map[string]any{
		"name": fmt.Sprintf("%s-%d", name, time.Now().Unix()), "os_family": "flatcar", "release": channel,
		"install_disk": disk, "ssh_authorized_keys": []string{pubKey}, "default_dns": []string{prodGateway},
	}, &p)
	t.Cleanup(func() { a.delete("/api/v1/profiles/" + p.ID) })
	return p.ID
}

func (a *apiClient) provision(t *testing.T, name, mac, profileID, addr string) string {
	t.Helper()
	var m struct {
		ID string `json:"id"`
	}
	a.call(t, "POST", "/api/v1/machines", map[string]any{
		"mac": mac, "name": name, "firmware": "uefi_x64", "profile_id": profileID,
		"install_network": map[string]any{"address": addr + "/24", "gateway": prodGateway},
	}, &m)
	t.Cleanup(func() { a.delete("/api/v1/machines/" + m.ID) })
	a.call(t, "POST", "/api/v1/machines/"+m.ID+"/provision", map[string]any{}, nil)
	return m.ID
}

func (a *apiClient) delete(path string) {
	req, err := http.NewRequest("DELETE", a.base+path, nil)
	if err != nil {
		return
	}
	if resp, err := a.http.Do(req); err == nil {
		_ = resp.Body.Close()
	}
}

type timelineEntry struct {
	Phase  string          `json:"phase"`
	Detail json.RawMessage `json:"detail"`
}

type sessionView struct {
	id, state string
	timeline  []timelineEntry
	evidence  map[string]any
}

// waitSessionState polls the machine's latest session until it reaches want;
// a terminal state other than want fails at once.
func (a *apiClient) waitSessionState(t *testing.T, machineID, want string, within time.Duration) *sessionView {
	t.Helper()
	deadline := time.Now().Add(within)
	last := ""
	for time.Now().Before(deadline) {
		var list struct {
			Sessions []struct {
				ID string `json:"id"`
			} `json:"sessions"`
		}
		a.call(t, "GET", "/api/v1/sessions?machine_id="+machineID+"&page.page_size=1", nil, &list)
		if len(list.Sessions) > 0 {
			s := a.session(t, list.Sessions[0].ID)
			last = s.state
			if s.state == want {
				return s
			}
			if s.state == "completed" || s.state == "failed" || s.state == "stale" {
				t.Fatalf("session reached %s (want %s): evidence %v", s.state, want, s.evidence)
			}
		}
		time.Sleep(5 * time.Second)
	}
	t.Fatalf("session did not reach %s within %s (last %q)", want, within, last)
	return nil
}

func (a *apiClient) session(t *testing.T, id string) *sessionView {
	t.Helper()
	var d struct {
		Session struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"session"`
		Timeline []timelineEntry `json:"timeline"`
		Evidence string          `json:"evidence"`
	}
	a.call(t, "GET", "/api/v1/sessions/"+id, nil, &d)
	v := &sessionView{id: d.Session.ID, state: d.Session.State, timeline: d.Timeline, evidence: map[string]any{}}
	if d.Evidence != "" {
		_ = json.Unmarshal([]byte(d.Evidence), &v.evidence)
	}
	return v
}

// requireVerifyCheck asserts the verify report has check name ok, with a
// detail containing detailHas.
func (a *apiClient) requireVerifyCheck(t *testing.T, s *sessionView, name, detailHas string) {
	t.Helper()
	for _, ev := range s.timeline {
		if ev.Phase != "verify_report" {
			continue
		}
		raw := []byte(ev.Detail)
		var str string
		if json.Unmarshal(raw, &str) == nil {
			raw = []byte(str) // detail may arrive as a JSON string
		}
		var detail struct {
			Checks []struct {
				Name   string `json:"name"`
				OK     bool   `json:"ok"`
				Detail string `json:"detail"`
			} `json:"checks"`
		}
		_ = json.Unmarshal(raw, &detail)
		for _, c := range detail.Checks {
			if c.Name == name {
				if !c.OK || !strings.Contains(c.Detail, detailHas) {
					t.Errorf("check %s: ok=%v detail=%q (want %q)", name, c.OK, c.Detail, detailHas)
				}
				return
			}
		}
	}
	t.Errorf("no verify_report check %q in session %s", name, s.id)
}

func (a *apiClient) bootScript(t *testing.T, mac string) string {
	t.Helper()
	resp, err := a.http.Get(a.boot + "/boot/ipxe/" + mac)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func mustEnv(t *testing.T, k string) string {
	t.Helper()
	v := os.Getenv(k)
	if v == "" {
		t.Skipf("%s is not set", k)
	}
	return v
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
