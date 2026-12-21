package cloudimage

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/menta2k/universe/backend/internal/biz"
)

var update = flag.Bool("update", false, "rewrite golden files")

func baseInput() Input {
	return Input{
		SessionID: "0b6c1a52-5f0e-4f0e-9d7e-3f6f2a1c9d11",
		Machine: &biz.Machine{Name: "web1", MAC: "BC:24:11:00:00:01", InstallNetwork: biz.InstallNetwork{
			Address: "192.0.2.10/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.53"}}},
		Profile: &biz.Profile{OSFamily: biz.OSUbuntuCloud, Release: "noble", InstallDisk: "/dev/sda",
			SSHAuthorizedKeys: []string{"ssh-ed25519 AAAAC3Nza ops@host"}},
	}
}

func TestSeedGolden(t *testing.T) {
	for name, mut := range map[string]func(*Input){
		"static": func(*Input) {},
		"dhcp":   func(in *Input) { in.Machine.InstallNetwork = biz.InstallNetwork{} },
		"ipv6": func(in *Input) {
			in.Machine.InstallNetwork = biz.InstallNetwork{Address: "2001:db8::10/64", Gateway: "2001:db8::1"}
			in.Profile.DefaultDNS = []string{"2001:db8::53", "192.0.2.53"}
		},
		"no_dns_no_gateway": func(in *Input) { in.Machine.InstallNetwork = biz.InstallNetwork{Address: "192.0.2.10/24"} },
		"password_timezone": func(in *Input) {
			in.Profile.InstallUsername, in.Profile.InstallPasswordHash = "ops", "$6$salt$hash/with.chars"
			in.Profile.Timezone = "Europe/Sofia"
			in.Profile.SSHAuthorizedKeys = append(in.Profile.SSHAuthorizedKeys, "ssh-rsa BBBB two")
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := baseInput()
			mut(&in)
			s, err := RenderSeed(in)
			if err != nil {
				t.Fatal(err)
			}
			got := "--- user-data ---\n" + s.UserData + "--- meta-data ---\n" + s.MetaData +
				"--- network-config ---\n" + s.NetworkConfig
			path := filepath.Join("testdata", "seed_"+name+".golden")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path) // #nosec G304 -- fixed test path
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("--- got ---\n%s\n--- want ---\n%s", got, want)
			}
		})
	}
}

func parse(t *testing.T, doc string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal([]byte(doc), &m); err != nil {
		t.Fatalf("not YAML: %v\n%s", err, doc)
	}
	return m
}

// Values that mean something in YAML or in a shell must arrive unchanged, as
// strings, and must not add settings.
func TestSeedQuotesHostileValues(t *testing.T) {
	plain, err := RenderSeed(baseInput())
	if err != nil {
		t.Fatal(err)
	}
	keys := reflect.ValueOf(parse(t, plain.UserData)).Len()
	for _, v := range []string{
		`ssh-rsa A it's "quoted" #comment`, "ssh-rsa A : {a: b} [c] & * ! | > %", "ssh-rsa A $(id) `id` \\n",
		"- ssh-rsa A", "yes", "0123", "1:30", "2024-01-01", "~", "null", "1_000", "{{ v1.local_hostname }}",
	} {
		in := baseInput()
		in.Profile.SSHAuthorizedKeys = []string{v}
		s, err := RenderSeed(in)
		if err != nil {
			t.Errorf("%q: %v", v, err)
			continue
		}
		m := parse(t, s.UserData)
		user, _ := m["users"].([]any)[0].(map[string]any)
		if got := user["ssh_authorized_keys"]; !reflect.DeepEqual(got, []any{v}) || len(m) != keys {
			t.Errorf("%q became %#v (%d settings, want %d)", v, got, len(m), keys)
		}
		if !strings.HasPrefix(s.UserData, "#cloud-config\n") || strings.Contains(s.UserData, "## template") {
			t.Errorf("header = %q", s.UserData[:20])
		}
	}
	in := baseInput()
	in.Machine.Name = "0123" // a valid host name, and an octal number in YAML
	s, err := RenderSeed(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := parse(t, s.MetaData)["local-hostname"]; got != "0123" {
		t.Errorf("host name became %#v", got)
	}
}

func TestSeedRejectsInvalidInput(t *testing.T) {
	for name, mut := range map[string]func(*Input){
		"no machine":      func(in *Input) { in.Machine = nil },
		"no profile":      func(in *Input) { in.Profile = nil },
		"other family":    func(in *Input) { in.Profile.OSFamily = biz.OSFlatcar },
		"session":         func(in *Input) { in.SessionID = "a\nb: c" },
		"no session":      func(in *Input) { in.SessionID = "" },
		"host name":       func(in *Input) { in.Machine.Name = "web1\nx" },
		"mac":             func(in *Input) { in.Machine.MAC = "x" },
		"address":         func(in *Input) { in.Machine.InstallNetwork.Address = "192.0.2.10" },
		"gateway":         func(in *Input) { in.Machine.InstallNetwork.Gateway = "gw" },
		"dns":             func(in *Input) { in.Machine.InstallNetwork.DNS = []string{"__PROD_MAC__"} },
		"user":            func(in *Input) { in.Profile.InstallUsername = "Ops" },
		"root":            func(in *Input) { in.Profile.InstallUsername = "root" },
		"no key":          func(in *Input) { in.Profile.SSHAuthorizedKeys = nil },
		"key with break":  func(in *Input) { in.Profile.SSHAuthorizedKeys = []string{"ssh-rsa A\nssh-rsa B"} },
		"empty key":       func(in *Input) { in.Profile.SSHAuthorizedKeys = []string{" "} },
		"key placeholder": func(in *Input) { in.Profile.SSHAuthorizedKeys = []string{"ssh-rsa A\x00"} },
		"time zone":       func(in *Input) { in.Profile.Timezone = "../../etc/shadow" },
		"hash":            func(in *Input) { in.Profile.InstallPasswordHash = "plain" },
	} {
		in := baseInput()
		mut(&in)
		if s, err := RenderSeed(in); err == nil || s != (Seed{}) {
			t.Errorf("%s: accepted, or returned a partial document", name)
		}
	}
}

func TestPreview(t *testing.T) {
	in := baseInput()
	in.Profile.InstallPasswordHash = "$6$salt$SECRETHASH"
	full, err := Preview(PreviewInput{Machine: in.Machine, Profile: in.Profile, BootURL: "http://boot:8082", ImageReady: true})
	if err != nil {
		t.Fatal(err)
	}
	all := full.UserData + full.MetaData + full.NetworkConfig + full.Cmdline
	if strings.Contains(all, "SECRETHASH") || strings.Contains(all, "PREVIEW") || !strings.Contains(full.UserData, "[redacted]") {
		t.Errorf("not redacted:\n%s", all)
	}
	if !strings.Contains(full.Cmdline, "/boot/ignition/[redacted]") || !strings.Contains(full.NetworkConfig, "192.0.2.10/24") {
		t.Errorf("cmdline %q\nnetwork %s", full.Cmdline, full.NetworkConfig)
	}
	if len(full.Warnings) != 0 {
		t.Errorf("warnings without a reason: %v", full.Warnings)
	}
	if in.Profile.InstallPasswordHash != "$6$salt$SECRETHASH" {
		t.Error("the preview changed the stored profile")
	}
}

func TestPreviewWarnings(t *testing.T) {
	for want, mut := range map[string]func(*PreviewInput){
		"no DNS server is set":        func(in *PreviewInput) { in.Machine.InstallNetwork.DNS = nil },
		"will use DHCP":               func(in *PreviewInput) { in.Machine.InstallNetwork = biz.InstallNetwork{} },
		"has no data disk set":        func(in *PreviewInput) { in.Profile.DataDiskEnabled = true },
		"profile does not use it":     func(in *PreviewInput) { in.Machine.DataDisk = "/dev/disk/by-id/x" },
		"no image is ready":           func(in *PreviewInput) { in.ImageReady = false },
		"maintenance window":          func(in *PreviewInput) { in.Machine.WindowStartOverride = "04:00" },
		"network_config is not":       func(in *PreviewInput) { in.Machine.NetworkConfig = map[string]any{"version": 2} },
		"image 20261211 is not ready": func(in *PreviewInput) { in.ImageReady, in.Profile.CloudImageVersion = false, "20261211" },
	} {
		base := baseInput()
		in := PreviewInput{Machine: base.Machine, Profile: base.Profile, ImageReady: true}
		mut(&in)
		res, err := Preview(in)
		if err != nil {
			t.Errorf("%s: %v", want, err)
			continue
		}
		if !strings.Contains(strings.Join(res.Warnings, "\n"), want) {
			t.Errorf("no warning %q in %q", want, res.Warnings)
		}
	}
	// Without a machine there is nothing to say about one.
	res, err := Preview(PreviewInput{Profile: baseInput().Profile, ImageReady: true})
	if err != nil || len(res.Warnings) != 0 || !strings.Contains(res.MetaData, "preview-host") {
		t.Errorf("sample machine: %+v, %v", res, err)
	}
}

// US6: the requested packages reach cloud-init's package list, in order.
func TestSeedPackages(t *testing.T) {
	in := baseInput()
	in.Profile.Packages = []string{"htop", "jq", "qemu-guest-agent"}
	s, err := RenderSeed(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.UserData, "packages:") {
		t.Fatalf("no packages list:\n%s", s.UserData)
	}
	last := -1
	for _, p := range in.Profile.Packages {
		i := strings.Index(s.UserData, p)
		if i < 0 {
			t.Errorf("package %q missing from user-data", p)
		}
		if i < last {
			t.Errorf("package %q is out of order", p)
		}
		last = i
	}
	// No packages field when none are set.
	if plain, _ := RenderSeed(baseInput()); strings.Contains(plain.UserData, "packages:") {
		t.Error("packages list present without any packages")
	}
}

// US6: commands.sh runs each command in order, quoted, and stops at the first
// failure recording its number.
func TestCommandsScript(t *testing.T) {
	cmds := []string{"echo first", "systemctl restart thing", `printf '%s\n' "a b"`}
	out, err := execScript("commands.sh.tmpl", map[string]any{"Commands": cmds})
	if err != nil {
		t.Fatal(err)
	}
	last := -1
	for _, c := range cmds {
		// Each command is passed single-quoted (the renderer's shq).
		want := "run '" + strings.ReplaceAll(c, "'", `'\''`) + "'"
		i := strings.Index(out, want)
		if i < 0 {
			t.Errorf("missing quoted command %q in:\n%s", want, out)
		}
		if i < last {
			t.Errorf("command %q is out of order", c)
		}
		last = i
	}
	for _, want := range []string{"n=$((n + 1))", "failed at %s", "exit 1", "printf 'ok\\n' >\"$RESULT\""} {
		if !strings.Contains(out, want) {
			t.Errorf("commands.sh missing %q", want)
		}
	}
	// bash -n accepts it.
	if _, err := exec.LookPath("bash"); err == nil {
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(out)
		if o, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("bash -n: %v\n%s", err, o)
		}
	}
}

// TestFirstBootUnitsAvoidOrderingCycle guards against a boot-time ordering
// cycle: cloud-init.target and cloud-final.service are ordered after
// multi-user.target, so a unit wanted by multi-user.target and ordered after
// them must not keep the default dependencies, or systemd silently drops it.
func TestFirstBootUnitsAvoidOrderingCycle(t *testing.T) {
	for name, unit := range map[string]string{"verify": verifyUnit, "commands": commandsUnit} {
		for _, want := range []string{
			"DefaultDependencies=no\n",
			"Requires=sysinit.target\n",
			"After=sysinit.target basic.target\n",
			"Conflicts=shutdown.target\n",
			"Before=shutdown.target\n",
			"WantedBy=multi-user.target\n",
		} {
			if !strings.Contains(unit, want) {
				t.Errorf("%s unit lacks %q:\n%s", name, want, unit)
			}
		}
	}
}
