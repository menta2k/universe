package ignition

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

var update = flag.Bool("update", false, "rewrite golden files")

const (
	testToken       = "install-token-AAAAAAAAAAAAAAAA"
	testVerifyToken = "verify-token-BBBBBBBBBBBBBBBBB"
)

func baseInput() Input {
	return Input{
		Machine: prodMachine(),
		Profile: &biz.Profile{
			OSFamily: biz.OSFlatcar, Release: "stable",
			SSHAuthorizedKeys: []string{"ssh-ed25519 AAAAC3Nza test@host"},
		},
		BootURL: "http://boot:8082", VerifyURL: "http://10.0.0.1:8082",
		Token: testToken, VerifyToken: testVerifyToken, FlatcarVersion: "4757.2.5",
	}
}

// ignCfg is the subset of an Ignition config the tests inspect.
type ignCfg struct {
	Ignition struct{ Version string } `json:"ignition"`
	Passwd   struct {
		Users []struct {
			Name         string   `json:"name"`
			Groups       []string `json:"groups"`
			Keys         []string `json:"sshAuthorizedKeys"`
			PasswordHash *string  `json:"passwordHash"`
		} `json:"users"`
	} `json:"passwd"`
	Storage struct {
		Files []ignFile `json:"files"`
	} `json:"storage"`
	Systemd struct {
		Units []struct {
			Name     string `json:"name"`
			Enabled  *bool  `json:"enabled"`
			Contents string `json:"contents"`
			Dropins  []struct {
				Name     string `json:"name"`
				Contents string `json:"contents"`
			} `json:"dropins"`
		} `json:"units"`
	} `json:"systemd"`
}

func parseIgn(t *testing.T, s string) ignCfg {
	t.Helper()
	var c ignCfg
	if err := json.Unmarshal([]byte(s), &c); err != nil {
		t.Fatalf("parse ignition: %v", err)
	}
	return c
}

func decodeDataURL(t *testing.T, src string) string {
	t.Helper()
	if rest, ok := strings.CutPrefix(src, "data:;base64,"); ok {
		b, err := base64.StdEncoding.DecodeString(rest)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	rest, ok := strings.CutPrefix(src, "data:,")
	if !ok {
		t.Fatalf("not a data URL: %.40s", src)
	}
	s, err := url.PathUnescape(rest)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (c ignCfg) file(t *testing.T, path string) (string, int) {
	t.Helper()
	for _, f := range c.Storage.Files {
		if f.Path == path {
			return decodeDataURL(t, f.Contents.Source), f.Mode
		}
	}
	t.Fatalf("no file %s", path)
	return "", 0
}

func (c ignCfg) enabled(name string) bool {
	for _, u := range c.Systemd.Units {
		if u.Name == name {
			return u.Enabled != nil && *u.Enabled
		}
	}
	return false
}

func renderBoth(t *testing.T, in Input) (string, ignCfg, ignCfg) {
	t.Helper()
	out, err := RenderInstall(in)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	install := parseIgn(t, out)
	tgt, _ := install.file(t, targetPath)
	return out, install, parseIgn(t, tgt)
}

func TestRenderInstallConfig(t *testing.T) {
	_, install, target := renderBoth(t, baseInput())
	if install.Ignition.Version != "3.4.0" || target.Ignition.Version != "3.4.0" {
		t.Fatalf("versions = %s / %s", install.Ignition.Version, target.Ignition.Version)
	}
	if !install.enabled("netbootd-install.service") {
		t.Error("install unit not enabled")
	}
	script, mode := install.file(t, installScriptPath)
	if mode != 0o700 {
		t.Errorf("install.sh mode = %o", mode)
	}
	for _, want := range []string{
		"flatcar-install -d \"$DISK\" -V '4757.2.5' -b 'http://boot:8082/boot/flatcar' -i \"$TARGET\"",
		"DISK='/dev/sda'", "'http://boot:8082/boot/report/" + testToken + "'",
		"disk_identity()", `s/__ROOT_DISK_ID__/$id/`, `s/__PROD_MAC__/$PROD/g`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("install.sh missing %q", want)
		}
	}
}

func TestRenderTargetConfig(t *testing.T) {
	_, install, target := renderBoth(t, baseInput())
	raw, _ := install.file(t, targetPath)
	if strings.Contains(raw, testToken) {
		t.Error("install token leaked into the target config")
	}
	if n := strings.Count(raw, "__ROOT_DISK_ID__"); n != 1 {
		t.Errorf("__ROOT_DISK_ID__ occurs %d times in target, want 1", n)
	}
	if u := target.Passwd.Users; len(u) != 1 || u[0].Name != "core" || len(u[0].Keys) != 1 {
		t.Errorf("users = %+v", u)
	}
	if h, _ := target.file(t, "/etc/hostname"); h != "node1\n" {
		t.Errorf("hostname = %q", h)
	}
	for _, p := range []string{prodNetworkPath, provNetworkPath, sshdConfigPath, nftRulesPath} {
		target.file(t, p)
	}
	verify, mode := target.file(t, verifyScriptPath)
	if mode != 0o700 || !strings.Contains(verify, "__ROOT_DISK_ID__") {
		t.Errorf("verify.sh mode=%o", mode)
	}
	for _, c := range []string{"ssh_listening", "firewall_active", "networkd_active", "root_disk", "hostname", "prod_address"} {
		if !strings.Contains(verify, `"`+c+`"`) && !strings.Contains(verify, " "+c+" ") {
			t.Errorf("verify.sh missing check %s", c)
		}
	}
	if !target.enabled("nftables.service") || !target.enabled("netbootd-verify.service") {
		t.Error("nftables/verify units not enabled")
	}
	env, envMode := target.file(t, verifyEnvPath)
	want := "NETBOOTD_VERIFY_URL=http://10.0.0.1:8082/boot/verify/" + testVerifyToken
	if envMode != 0o600 || !strings.Contains(env, want) {
		t.Errorf("verify env mode=%o lacks %s", envMode, want)
	}
	if strings.Contains(raw, "Environment=NETBOOTD_VERIFY_URL") {
		t.Error("verify token in a world-readable unit drop-in")
	}
}

func TestRenderNamedUserNoProdNet(t *testing.T) {
	in := baseInput()
	in.Machine.InstallNetwork = biz.InstallNetwork{}
	hash := "$6$salt$hash"
	in.Profile.InstallUsername, in.Profile.InstallPasswordHash = "ops", hash
	_, install, target := renderBoth(t, in)
	u := target.Passwd.Users
	if len(u) != 1 || u[0].Name != "ops" || u[0].PasswordHash == nil || *u[0].PasswordHash != hash ||
		strings.Join(u[0].Groups, ",") != "sudo,docker" {
		t.Errorf("users = %+v", u)
	}
	for _, f := range target.Storage.Files {
		if strings.HasPrefix(f.Path, "/etc/systemd/network/") {
			t.Errorf("unexpected network unit %s", f.Path)
		}
	}
	script, _ := install.file(t, installScriptPath)
	if strings.Contains(script, "__PROD_MAC__") {
		t.Error("install.sh substitutes a prod MAC without a production network")
	}
}

func TestRenderGolden(t *testing.T) {
	named := baseInput()
	named.Machine.InstallNetwork = biz.InstallNetwork{}
	named.Profile.InstallUsername, named.Profile.InstallPasswordHash = "ops", "$6$salt$hash"
	for name, in := range map[string]Input{
		"install_core_static": baseInput(), "install_user_password_dhcp": named,
	} {
		out, err := RenderInstall(in)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join("testdata", name+".golden.json")
		if *update {
			_ = os.WriteFile(path, []byte(out), 0o600)
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%v (run with -update)", err)
		}
		if out != string(want) {
			t.Errorf("%s differs from golden (run with -update to accept)", name)
		}
	}
}

func TestRenderRejectsBadInput(t *testing.T) {
	cases := map[string]func(*Input){
		"nil machine":     func(in *Input) { in.Machine = nil },
		"nil profile":     func(in *Input) { in.Profile = nil },
		"ubuntu profile":  func(in *Input) { in.Profile.OSFamily = biz.OSUbuntu },
		"no keys":         func(in *Input) { in.Profile.SSHAuthorizedKeys = nil },
		"bad version":     func(in *Input) { in.FlatcarVersion = "current" },
		"empty token":     func(in *Input) { in.Token = "" },
		"no verify token": func(in *Input) { in.VerifyToken = "" },
		"bad boot url":    func(in *Input) { in.BootURL = "http://boot:8082/'; reboot #" },
		"bad hostname":    func(in *Input) { in.Machine.Name = "bad\nname" },
		"bad disk":        func(in *Input) { in.Profile.InstallDisk = "/dev/sda; rm -rf /" },
		"bad username":    func(in *Input) { in.Profile.InstallUsername = "root\nx" },
		"bad firewall":    func(in *Input) { in.Profile.FirewallAllow = []string{"tcp/99999"} },
	}
	for name, mutate := range cases {
		in := baseInput()
		in.Machine, in.Profile = prodMachine(), &biz.Profile{
			OSFamily: biz.OSFlatcar, Release: "stable", SSHAuthorizedKeys: []string{"ssh-ed25519 AAAA k"},
		}
		mutate(&in)
		if out, err := RenderInstall(in); err == nil || out != "" {
			t.Errorf("%s: err=%v out=%d bytes", name, err, len(out))
		}
	}
}

// TestRenderMatches002Baseline is the SC-008 regression (T040): a profile
// with no lifecycle fields renders exactly the 002 config, apart from the
// added /etc/flatcar/update.conf and the update_conf check in verify.sh.
func TestRenderMatches002Baseline(t *testing.T) {
	named := baseInput()
	named.Machine.InstallNetwork = biz.InstallNetwork{}
	named.Profile.InstallUsername, named.Profile.InstallPasswordHash = "ops", "$6$salt$hash"
	for name, in := range map[string]Input{
		"install_core_static": baseInput(), "install_user_password_dhcp": named,
	} {
		out, err := RenderInstall(in)
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join("testdata", "baseline_002", name+".golden.json"))
		if err != nil {
			t.Fatal(err)
		}
		gotInstall, wantInstall := parseIgn(t, out), parseIgn(t, string(want))
		gs, _ := gotInstall.file(t, installScriptPath)
		ws, _ := wantInstall.file(t, installScriptPath)
		if gs != ws {
			t.Errorf("%s: install.sh changed", name)
		}
		gt, _ := gotInstall.file(t, targetPath)
		wt, _ := wantInstall.file(t, targetPath)
		got, base := parseIgn(t, gt), parseIgn(t, wt)
		gv, _ := got.file(t, verifyScriptPath)
		wv, _ := base.file(t, verifyScriptPath)
		for _, line := range strings.Split(wv, "\n") {
			if !strings.Contains(gv, line) {
				t.Errorf("%s: verify.sh lost line %q", name, line)
			}
		}
		if !strings.Contains(gv, "add update_conf") {
			t.Errorf("%s: verify.sh lacks update_conf", name)
		}
		got.Storage.Files = withoutFiles(got.Storage.Files, updateConfPath, verifyScriptPath)
		base.Storage.Files = withoutFiles(base.Storage.Files, verifyScriptPath)
		// Two hardening fixes (harden.go, render.go) deliberately change the 002
		// Flatcar output and are validated on real hardware: nftables.service gains
		// a drop-in that loads netbootd's rules-save (Flatcar's stock unit loads a
		// path netbootd never writes, so the host booted with no input firewall),
		// and netbootd-verify.service orders After= locksmithd/docker (verify raced
		// locksmithd, flaking update_conf). Normalise both out so the rest of the
		// target config is still compared byte-for-byte against the frozen baseline.
		for i := range got.Systemd.Units {
			u := &got.Systemd.Units[i]
			if u.Name == "nftables.service" {
				u.Dropins = nil
			}
			if u.Name == "netbootd-verify.service" {
				u.Contents = strings.Replace(u.Contents, " locksmithd.service docker.service", "", 1)
			}
		}
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(base)
		if string(g) != string(w) {
			t.Errorf("%s: target config differs from 002 beyond update.conf and verify.sh:\n%s\n%s", name, g, w)
		}
	}
}

// ignFile is one storage.files entry of a parsed config.
type ignFile struct {
	Path     string `json:"path"`
	Mode     int    `json:"mode"`
	Contents struct {
		Source string `json:"source"`
	} `json:"contents"`
}

func withoutFiles(files []ignFile, drop ...string) []ignFile {
	out := make([]ignFile, 0, len(files))
	for _, f := range files {
		keep := true
		for _, d := range drop {
			keep = keep && f.Path != d
		}
		if keep {
			out = append(out, f)
		}
	}
	return out
}
