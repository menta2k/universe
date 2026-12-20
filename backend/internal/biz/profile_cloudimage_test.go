package biz

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

type stubImages struct{ ready []string }

func (s stubImages) ReadyCloudImages(context.Context, string) ([]string, error) { return s.ready, nil }

func cloudUC(t *testing.T) (*ProfileUsecase, *fakeProfileRepo) {
	t.Helper()
	uc, repo := newProfileUC(t, nil)
	return uc.WithCloudImages(stubImages{ready: []string{"20261211", "20250220.1"}}), repo
}

func validCloudInput() ProfileInput {
	return ProfileInput{Name: "web-vm", OSFamily: OSUbuntuCloud, Release: "noble",
		SSHAuthorizedKeys: []string{"ssh-ed25519 AAAA ops"}}
}

func TestCloudProfileDefaults(t *testing.T) {
	uc, _ := cloudUC(t)
	p, err := uc.Create(context.Background(), validCloudInput())
	if err != nil {
		t.Fatal(err)
	}
	if !p.GuestAgent || p.InstallDisk != "/dev/sda" || p.DataFS != DataFSExt4 || p.DataDiskEnabled ||
		p.CloudImageVersion != "" || p.DataMount != "" || p.UbuntuRelease != "" {
		t.Errorf("defaults = %+v", p)
	}
	in, off := validCloudInput(), false
	in.GuestAgent = &off
	if p, err = uc.Create(context.Background(), in); err != nil || p.GuestAgent {
		t.Errorf("guest agent could not be turned off: %+v, %v", p, err)
	}
}

func TestCloudProfileAllowedFields(t *testing.T) {
	uc, _ := cloudUC(t)
	in := validCloudInput()
	in.CloudImageVersion, in.InstallDisk = "20250220.1", "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_drive-scsi0"
	in.DataDiskEnabled, in.DataMount, in.DataFS = true, "/srv/db", DataFSExt4
	in.InstallUsername, in.Password, in.Timezone = "ops", "secret", "Europe/Sofia"
	in.DefaultDNS, in.FirewallAllow = []string{"192.0.2.53", "2001:db8::53"}, []string{"tcp/443"}
	in.Packages, in.LateCommands = []string{"nginx-light", "g++", "libc6"}, []string{"systemctl enable --now nginx"}
	// What the UI sends for settings of other families.
	in.KeyboardLayout, in.Locale, in.RebootStrategy = "us", "en_US.UTF-8", RebootAuto
	p, err := uc.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if p.CloudImageVersion != "20250220.1" || p.DataMount != "/srv/db" || len(p.Packages) != 3 ||
		p.KeyboardLayout != "" || p.Locale != "" || p.InstallPasswordHash == "" {
		t.Errorf("stored = %+v", p)
	}
}

func TestCloudProfileFieldErrors(t *testing.T) {
	const other = "not supported for ubuntu_cloud"
	cases := map[string]struct {
		mut         func(*ProfileInput)
		field, want string
	}{
		"release":          {func(in *ProfileInput) { in.Release = "jammy" }, "release", "must be noble"},
		"no key":           {func(in *ProfileInput) { in.SSHAuthorizedKeys, in.Password = nil, "x" }, "ssh_authorized_keys", "at least one key is required"},
		"two keys in one":  {func(in *ProfileInput) { in.SSHAuthorizedKeys = []string{"ssh-rsa A a\nssh-rsa B b"} }, "ssh_authorized_keys", "one key per entry"},
		"version format":   {func(in *ProfileInput) { in.CloudImageVersion = "latest" }, "cloud_image_version", "must look like 20261211"},
		"version missing":  {func(in *ProfileInput) { in.CloudImageVersion = "20240101" }, "cloud_image_version", "not stored; available: 20261211, 20250220.1"},
		"root login":       {func(in *ProfileInput) { in.InstallUsername = "root" }, "install_username", "root login is turned off"},
		"install disk":     {func(in *ProfileInput) { in.InstallDisk = "sda" }, "install_disk", "must be an absolute /dev path"},
		"unstable disk":    {func(in *ProfileInput) { in.DataDiskEnabled = true }, "install_disk", "must be a /dev/disk/by-id/ path when the data disk is enabled"},
		"xfs":              {func(in *ProfileInput) { in.DataFS = DataFSXFS }, "data_fs", "must be ext4"},
		"mount only":       {func(in *ProfileInput) { in.DataMount = "/data" }, "data_mount", "needs data_disk_enabled"},
		"system mount":     {func(in *ProfileInput) { in.DataDiskEnabled, in.DataMount = true, "/var/x" }, "data_mount", "is a system folder"},
		"relative mount":   {func(in *ProfileInput) { in.DataDiskEnabled, in.DataMount = true, "data" }, "data_mount", "must be an absolute path"},
		"firewall":         {func(in *ProfileInput) { in.FirewallAllow = []string{"tcp/1", "x"} }, "firewall_allow[1]", "must be tcp/PORT"},
		"package":          {func(in *ProfileInput) { in.Packages = []string{"vim", "-o=x"} }, "packages[1]", "not a Debian package name"},
		"command lines":    {func(in *ProfileInput) { in.LateCommands = []string{"a\nb"} }, "late_commands[0]", "must be one line"},
		"empty command":    {func(in *ProfileInput) { in.LateCommands = []string{" "} }, "late_commands[0]", "must not be empty"},
		"dns":              {func(in *ProfileInput) { in.DefaultDNS = []string{"dns.example"} }, "default_dns", "must be IP addresses"},
		"time zone":        {func(in *ProfileInput) { in.Timezone = "../etc/passwd" }, "timezone", "must look like Europe/Sofia"},
		"storage":          {func(in *ProfileInput) { in.StorageLayout.Mode = "lvm" }, "storage_layout", other},
		"network":          {func(in *ProfileInput) { in.NetworkConfig = map[string]any{"version": 2} }, "network_config", other},
		"keyboard":         {func(in *ProfileInput) { in.KeyboardLayout = "de" }, "keyboard_layout", other},
		"keyboard variant": {func(in *ProfileInput) { in.KeyboardVariant = "x" }, "keyboard_variant", other},
		"locale":           {func(in *ProfileInput) { in.Locale = "de_DE.UTF-8" }, "locale", other},
		"template":         {func(in *ProfileInput) { in.UserDataTemplate = "x" }, "user_data_template", other},
		"cmdline":          {func(in *ProfileInput) { in.KernelCmdlineExtra = "quiet" }, "kernel_cmdline_extra", other},
		"butane":           {func(in *ProfileInput) { in.ButaneExtra = "x" }, "butane_extra", other},
		"flatcar version":  {func(in *ProfileInput) { in.FlatcarVersion = "1.2.3" }, "flatcar_version", other},
		"update source":    {func(in *ProfileInput) { in.UpdateSource = UpdatePublic }, "update_source", other},
		"update group":     {func(in *ProfileInput) { in.UpdateGroup = "x" }, "update_group", other},
		"reboot":           {func(in *ProfileInput) { in.RebootStrategy = RebootOff }, "reboot_strategy", other},
		"window":           {func(in *ProfileInput) { in.WindowStart = "04:00" }, "window_start", other},
		"compose":          {func(in *ProfileInput) { in.ComposeVersion = "5.8.1" }, "compose_version", other},
		"stacks":           {func(in *ProfileInput) { in.ComposeStacks = []string{"web"} }, "compose_stacks", other},
	}
	uc, _ := cloudUC(t)
	for name, c := range cases {
		in := validCloudInput()
		c.mut(&in)
		_, err := uc.Create(context.Background(), in)
		if got := fieldErrors(t, err)[c.field]; !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: %s = %q, want %q", name, c.field, got, c.want)
		}
	}
}

func TestOtherFamiliesRejectCloudFields(t *testing.T) {
	uc, _ := cloudUC(t)
	on := true
	for _, base := range []func() ProfileInput{validInput, validFlatcarInput} {
		in := base()
		in.CloudImageVersion, in.DataMount, in.GuestAgent = "20261211", "/data", &on
		_, err := uc.Create(context.Background(), in)
		got := fieldErrors(t, err)
		for _, f := range []string{"cloud_image_version", "data_mount", "guest_agent"} {
			if !strings.HasPrefix(got[f], "not supported for ") {
				t.Errorf("%s: %s = %q", in.Name, f, got[f])
			}
		}
		off := false
		in = base()
		in.GuestAgent = &off
		if _, err := uc.Create(context.Background(), in); err != nil {
			t.Errorf("%s: guest_agent=false rejected: %v", in.Name, err)
		}
	}
}

func TestCloudProfileFamilyIsFixed(t *testing.T) {
	uc, _ := cloudUC(t)
	p, err := uc.Create(context.Background(), validCloudInput())
	if err != nil {
		t.Fatal(err)
	}
	in := validInput()
	in.OSFamily = OSUbuntu
	_, err = uc.Update(context.Background(), p.ID, in)
	if fieldErrors(t, err)["os_family"] == "" {
		t.Error("family changed on update")
	}
}

func TestCloudProfileClone(t *testing.T) {
	ctx := context.Background()
	uc, _ := cloudUC(t)
	ub := validInput()
	ub.Packages, ub.LateCommands, ub.Timezone = []string{"vim"}, []string{"curtin in-target -- true"}, "Europe/Sofia"
	ub.KernelCmdlineExtra, ub.UserDataTemplate = "quiet", ""
	src, err := uc.Create(ctx, ub)
	if err != nil {
		t.Fatal(err)
	}
	cl, err := uc.Clone(ctx, src.ID, "cl", OSUbuntuCloud)
	if err != nil {
		t.Fatal(err)
	}
	// Late commands run in the installer, first-boot commands in the VM: not
	// interchangeable, so they are not carried over.
	if cl.Release != "noble" || cl.UbuntuRelease != "" || !cl.GuestAgent || cl.InstallDisk != "/dev/sda" ||
		cl.StorageLayout.Mode != "" || cl.KernelCmdlineExtra != "" || len(cl.LateCommands) != 0 ||
		!reflect.DeepEqual(cl.Packages, []string{"vim"}) || cl.Timezone != "Europe/Sofia" {
		t.Errorf("ubuntu to cloud = %+v", cl)
	}

	full := validCloudInput()
	full.Name, full.InstallDisk, full.DataDiskEnabled, full.DataMount = "full", "/dev/disk/by-id/a", true, "/srv/x"
	full.CloudImageVersion, full.LateCommands, full.FirewallAllow = "20261211", []string{"true"}, []string{"tcp/443"}
	src, err = uc.Create(ctx, full)
	if err != nil {
		t.Fatal(err)
	}
	for _, fam := range []OSFamily{OSUbuntu, OSFlatcar} {
		c, err := uc.Clone(ctx, src.ID, "to-"+string(fam), fam)
		if err != nil {
			t.Fatal(err)
		}
		if c.CloudImageVersion != "" || c.DataMount != "" || c.GuestAgent || c.DataDiskEnabled || len(c.LateCommands) != 0 {
			t.Errorf("cloud to %s kept cloud settings: %+v", fam, c)
		}
	}
	onlyPassword := validInput()
	onlyPassword.Name, onlyPassword.SSHAuthorizedKeys, onlyPassword.Password = "pw", nil, "secret"
	if src, err = uc.Create(ctx, onlyPassword); err != nil {
		t.Fatal(err)
	}
	_, err = uc.Clone(ctx, src.ID, "pw2", OSUbuntuCloud)
	if fieldErrors(t, err)["ssh_authorized_keys"] == "" {
		t.Error("cloned without an SSH key")
	}
}
