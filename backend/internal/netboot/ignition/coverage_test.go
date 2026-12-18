package ignition

import (
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

func TestRenderRejectsMoreBadInput(t *testing.T) {
	cases := map[string]func(*Input){
		"bad verify url": func(in *Input) { in.VerifyURL = "http://x/%0a" },
		"bad mac":        func(in *Input) { in.Machine.MAC = "not-a-mac" },
		"multiline key":  func(in *Input) { in.Profile.SSHAuthorizedKeys = []string{"ssh-ed25519 A\nB"} },
		"bad prod net":   func(in *Input) { in.Machine.InstallNetwork.Address = "10.0.0.10" },
		"bad extra":      func(in *Input) { in.Profile.ButaneExtra = "variant: fcos\nversion: 1.5.0\n" },
	}
	for name, mutate := range cases {
		in := baseInput()
		mutate(&in)
		if out, err := RenderInstall(in); err == nil || out != "" {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}

func TestRenderDefaults(t *testing.T) {
	in := baseInput()
	in.VerifyURL, in.Profile.InstallDisk = "", ""
	_, install, target := renderBoth(t, in)
	script, _ := install.file(t, installScriptPath)
	if !strings.Contains(script, "/dev/sda") {
		t.Error("install disk does not default to /dev/sda")
	}
	if env, _ := target.file(t, verifyEnvPath); !strings.Contains(env, "http://boot:8082/boot/verify/") {
		t.Errorf("verify url does not default to the boot url: %s", env)
	}
}

func TestCmdlineDebugAndErrors(t *testing.T) {
	in := baseInput()
	in.Debug, in.Profile.KernelCmdlineExtra = true, "  quiet  "
	got, err := Cmdline(in)
	if err != nil || !strings.HasSuffix(got, "flatcar.autologin quiet") {
		t.Errorf("cmdline = %q %v", got, err)
	}
	in.Profile = nil
	if _, err := Cmdline(in); err == nil {
		t.Error("nil profile accepted")
	}
}

func TestExtraValidatorAdapter(t *testing.T) {
	var v biz.ButaneValidator = ExtraValidator{}
	if err := v.ValidateExtra("", "core"); err != nil {
		t.Error(err)
	}
	if err := v.ValidateExtra(extraHeader+"passwd:\n  users:\n    - name: core\n", "core"); err == nil {
		t.Error("conflict accepted")
	}
	// Links and directories are checked like files.
	src := extraHeader + "storage:\n  links:\n    - path: /etc/hostname\n      target: /tmp/x\n" +
		"  directories:\n    - path: /opt/netbootd\n"
	err := ValidateExtra(src, "core")
	if err == nil || !strings.Contains(err.Error(), "/etc/hostname") || !strings.Contains(err.Error(), "/opt/netbootd") {
		t.Errorf("links/directories: %v", err)
	}
}

func TestPreviewEdgeCases(t *testing.T) {
	if _, err := Preview(PreviewInput{}); err == nil {
		t.Error("nil profile accepted")
	}
	in := previewInput()
	in.BootURL, in.FlatcarVersion = "", ""
	in.Profile.FlatcarVersion = "4800.0.0"
	in.Profile.ButaneExtra = extraHeader + "storage:\n  files:\n    - path: /etc/motd.d/x.conf\n      contents:\n        inline: hi\n"
	res, err := Preview(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Cmdline, defaultPreviewURL) {
		t.Errorf("cmdline without boot url = %s", res.Cmdline)
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != "no stored boot files for flatcar 4800.0.0" {
		t.Errorf("warnings = %v", res.Warnings)
	}
	if !strings.Contains(res.Config, "/etc/motd.d/x.conf") {
		t.Error("merged extra snippet not decoded in the preview")
	}
	in.Machine.Name = "Bad_Name"
	if _, err := Preview(in); err == nil {
		t.Error("render error not surfaced")
	}
	if _, err := decodeConfig("{not json"); err == nil {
		t.Error("bad json accepted")
	}
	if err := decodeSource(map[string]any{"source": "data:,%zz"}); err == nil {
		t.Error("bad data url accepted")
	}
}
