package ignition

import (
	"strings"
	"testing"
)

const testComposePin = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func composeInput(stacks ...string) Input {
	in := baseInput()
	in.Profile.ComposeVersion, in.Profile.ComposeStacks = "5.8.1", stacks
	in.ComposeSHA256 = testComposePin
	return in
}

func TestRenderCompose(t *testing.T) {
	_, target, sc := renderTargetRaw(t, composeInput("web", "db"))
	img := "/opt/extensions/docker-compose/docker-compose-5.8.1-x86-64.raw"
	var found bool
	for _, f := range sc.Storage.Files {
		if f.Path != img {
			continue
		}
		found = true
		if f.Contents.Source != "http://boot:8082/boot/sysext/compose/5.8.1" || f.Mode != 0o644 ||
			f.Contents.Verification.Hash == nil || *f.Contents.Verification.Hash != "sha256-"+testComposePin {
			t.Errorf("sysext file = %+v", f)
		}
	}
	if !found {
		t.Fatal("sysext file missing")
	}
	if l := sc.Storage.Links; len(l) != 1 || l[0].Path != "/etc/extensions/docker-compose.raw" || l[0].Target != img {
		t.Errorf("links = %+v", l)
	}
	tpl, ok := target.unit("netbootd-compose@.service")
	for _, want := range []string{
		"Requires=docker.service", "After=docker.service network-online.target systemd-sysext.service",
		"RequiresMountsFor=/var/lib/apps", "ConditionPathExists=/var/lib/apps/%i/compose.yaml",
		"Type=oneshot", "RemainAfterExit=yes", "WorkingDirectory=/var/lib/apps/%i",
		"ExecStart=/usr/bin/docker compose up -d --remove-orphans", "ExecStop=/usr/bin/docker compose stop",
		"TimeoutStartSec=15min",
	} {
		if !ok || !strings.Contains(tpl, want) {
			t.Errorf("template unit lacks %q", want)
		}
	}
	for _, s := range []string{"web", "db"} {
		if !target.enabled("netbootd-compose@" + s + ".service") {
			t.Errorf("stack %s not enabled", s)
		}
	}
}

func TestRenderComposeGolden(t *testing.T) {
	out, err := RenderInstall(composeInput("web"))
	if err != nil {
		t.Fatal(err)
	}
	goldenCheck(t, "compose_stacks", out)
}

func TestRenderNoCompose(t *testing.T) {
	in := baseInput()
	in.ComposeSHA256 = testComposePin
	raw, target, sc := renderTargetRaw(t, in)
	if len(sc.Storage.Links) > 0 || strings.Contains(raw, "sysext") {
		t.Error("compose rendered without a version")
	}
	if _, ok := target.unit("netbootd-compose@.service"); ok {
		t.Error("stack template rendered without a version")
	}
}

func TestRenderComposeErrors(t *testing.T) {
	cases := map[string]func(*Input){
		"empty pin":   func(in *Input) { in.ComposeSHA256 = "" },
		"bad pin":     func(in *Input) { in.ComposeSHA256 = "zz" },
		"bad version": func(in *Input) { in.Profile.ComposeVersion = "latest" },
		"bad stack":   func(in *Input) { in.Profile.ComposeStacks = []string{"../x"} },
	}
	for name, mut := range cases {
		in := composeInput("web")
		mut(&in)
		if out, err := RenderInstall(in); err == nil || out != "" {
			t.Errorf("%s: rendered", name)
		}
	}
}
