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
		" ifname=boot:52:54:00:aa:bb:cc ip=boot:dhcp console=tty0 console=ttyS0 net.ifnames=0"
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

// The live system must DHCP on the NIC the machine PXE-booted from: with
// several NICs the initrd otherwise configures another one (e.g. a VLAN where
// the boot server is unreachable) and Ignition can never fetch its config.
func TestCmdlinePinsBootNIC(t *testing.T) {
	in := baseInput()
	got, err := Cmdline(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, " ifname=boot:52:54:00:aa:bb:cc ip=boot:dhcp ") {
		t.Errorf("cmdline does not pin the boot NIC: %s", got)
	}

	in.Machine = nil // preview without a machine
	if got, _ = Cmdline(in); strings.Contains(got, "ifname=") || strings.Contains(got, "ip=") {
		t.Errorf("cmdline without a machine = %s", got)
	}

	for _, mac := range []string{"52:54:00:aa:bb", "52:54:00:aa:bb:cc ip=evil", "zz:54:00:aa:bb:cc"} {
		in = baseInput()
		in.Machine.MAC = mac
		if _, err := Cmdline(in); err == nil {
			t.Errorf("MAC %q accepted", mac)
		}
	}
}
