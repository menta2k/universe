package integration

import (
	"context"
	"strings"
	"testing"

	v1 "github.com/menta2k/universe/backend/api/netboot/v1"
	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

func cloudProfileInput(name string) *v1.ProfileInput {
	return &v1.ProfileInput{
		Name: name, OsFamily: "ubuntu_cloud", Release: "noble",
		InstallDisk:       "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_drive-scsi0",
		SshAuthorizedKeys: []string{"ssh-ed25519 AAAAC3Nz test@host"},
		DefaultDns:        []string{"192.0.2.53"}, FirewallAllow: []string{"tcp/443"},
		Packages: []string{"nginx-light"}, LateCommands: []string{"systemctl enable --now nginx"},
		DataDiskEnabled: true, DataMount: "/srv/db", Password: "console-only",
	}
}

// T016: create, read, update, clone and preview a cloud image profile.
func TestCloudImageProfileAPI(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	svc, machines := newProfileService(t, env)
	p, err := svc.CreateProfile(ctx, cloudProfileInput("vm"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetProfile(ctx, &v1.GetProfileRequest{Id: p.Id})
	if err != nil {
		t.Fatal(err)
	}
	if got.OsFamily != "ubuntu_cloud" || got.Release != "noble" || got.UbuntuRelease != "" || !got.GuestAgent ||
		got.DataMount != "/srv/db" || !got.DataDiskEnabled || got.DataFs != "ext4" || !got.HasPassword ||
		len(got.Packages) != 1 || len(got.LateCommands) != 1 || got.CloudImageVersion != "" {
		t.Errorf("round trip = %+v", got)
	}

	in, off := cloudProfileInput("vm"), false
	in.OsFamily, in.Password, in.GuestAgent, in.DataMount = "", "", &off, ""
	up, err := svc.UpdateProfile(ctx, &v1.UpdateProfileRequest{Id: p.Id, Profile: in})
	if err != nil || up.GuestAgent || up.DataMount != "" || !up.HasPassword || up.Version != 2 {
		t.Errorf("update = %+v, %v", up, err)
	}

	for _, fam := range []string{"ubuntu", "flatcar", "ubuntu_cloud"} {
		c, err := svc.CloneProfile(ctx, &v1.CloneProfileRequest{Id: p.Id, NewName: "to-" + fam, OsFamily: fam})
		if err != nil || c.OsFamily != fam {
			t.Errorf("clone to %s = %+v, %v", fam, c, err)
		}
	}
	ub, err := svc.CreateProfile(ctx, validProfileInput())
	if err != nil {
		t.Fatal(err)
	}
	if c, err := svc.CloneProfile(ctx, &v1.CloneProfileRequest{Id: ub.Id, NewName: "from-ub", OsFamily: "ubuntu_cloud"}); err != nil ||
		!c.GuestAgent || c.InstallDisk != "/dev/sda" {
		t.Errorf("clone from ubuntu = %+v, %v", c, err)
	}

	m, err := machines.Register(ctx, biz.RegisterInput{Name: "web1", MAC: "bc:24:11:00:00:01", ProfileID: p.Id,
		InstallNetwork: biz.InstallNetwork{Address: "192.0.2.10/24", Gateway: "192.0.2.1"}})
	if err != nil {
		t.Fatal(err)
	}
	prev, err := svc.PreviewProfile(ctx, &v1.PreviewProfileRequest{Id: p.Id, MachineId: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prev.UserData, "[redacted]") || strings.Contains(prev.UserData, "$6$") ||
		!strings.Contains(prev.NetworkConfig, "192.0.2.10/24") || !strings.Contains(prev.MetaData, "web1") || prev.Cmdline == "" {
		t.Errorf("preview = %+v", prev)
	}
	warn := strings.Join(prev.Warnings, "\n")
	if !strings.Contains(warn, "no image is ready") || !strings.Contains(warn, "no data disk set") {
		t.Errorf("warnings = %q", warn)
	}
}

func TestCloudImageProfileFieldErrors(t *testing.T) {
	env := testenv.Start(t)
	svc, _ := newProfileService(t, env)
	for field, c := range map[string]struct {
		mut  func(*v1.ProfileInput)
		want string
	}{
		"storage_layout":      {func(in *v1.ProfileInput) { in.StorageLayout = `{"mode":"lvm"}` }, "not supported for ubuntu_cloud"},
		"release":             {func(in *v1.ProfileInput) { in.Release = "jammy" }, "must be noble"},
		"cloud_image_version": {func(in *v1.ProfileInput) { in.CloudImageVersion = "20261211" }, "not stored; available: none"},
		"data_mount":          {func(in *v1.ProfileInput) { in.DataMount = "/etc" }, "is a system folder"},
		"data_fs":             {func(in *v1.ProfileInput) { in.DataFs = "xfs" }, "must be ext4"},
		"install_disk":        {func(in *v1.ProfileInput) { in.InstallDisk = "/dev/sda" }, "must be a /dev/disk/by-id/ path"},
		"ssh_authorized_keys": {func(in *v1.ProfileInput) { in.SshAuthorizedKeys = nil }, "at least one key is required"},
	} {
		in := cloudProfileInput("bad")
		c.mut(in)
		_, err := svc.CreateProfile(context.Background(), in)
		if md := fieldErr(t, err); len(md) != 1 || !strings.HasPrefix(md[field], c.want) {
			t.Errorf("%s: %v", field, md)
		}
	}
}
