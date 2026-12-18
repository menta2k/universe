package ignition

import (
	"strings"
	"testing"
)

func TestCmdline(t *testing.T) {
	in := baseInput()
	in.Profile.KernelCmdlineExtra = "net.ifnames=0"
	got, err := Cmdline(in)
	if err != nil {
		t.Fatal(err)
	}
	want := "flatcar.first_boot=1 ignition.config.url=http://boot:8082/boot/ignition/" + testToken +
		" console=tty0 console=ttyS0 net.ifnames=0"
	if got != want {
		t.Errorf("cmdline =\n%s\nwant\n%s", got, want)
	}
	in.Debug = true
	got, _ = Cmdline(in)
	if !strings.Contains(got, "console=ttyS0 flatcar.autologin net.ifnames=0") {
		t.Errorf("debug cmdline = %s", got)
	}
}

func TestCmdlineRejectsInjection(t *testing.T) {
	for _, extra := range []string{"a\nkernel evil", "a\rb"} {
		in := baseInput()
		in.Profile.KernelCmdlineExtra = extra
		if _, err := Cmdline(in); err == nil {
			t.Errorf("accepted %q", extra)
		}
	}
	in := baseInput()
	in.Token = "bad token"
	if _, err := Cmdline(in); err == nil {
		t.Error("accepted bad token")
	}
}
