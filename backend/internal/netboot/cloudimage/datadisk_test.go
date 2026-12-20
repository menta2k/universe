package cloudimage

import (
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

// dataInput returns an InstallInput with the data disk enabled, mounted at
// mount (empty uses the default).
func dataInput(t *testing.T, mount string) InstallInput {
	t.Helper()
	in := baseInstall()
	in.Seed.Profile.DataDiskEnabled = true
	in.Seed.Profile.DataFS = biz.DataFSExt4
	in.Seed.Profile.DataMount = mount
	in.Seed.Machine.DataDisk = "/dev/disk/by-id/scsi-data"
	return in
}

func TestDataDiskInstallScript(t *testing.T) {
	doc, err := RenderInstall(dataInput(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	script := decodeInstallScript(t, doc)
	for _, want := range []string{
		"preflight_data_disk",
		`mkfs.ext4 -F -O ^orphan_file,^metadata_csum_seed -L "$DATA_LABEL"`,
		`sgdisk -n 1:0:0 -c "1:$DATA_LABEL" -t 1:8300`,
		// Mount line by filesystem UUID, resilient to a missing disk, growing.
		`UUID=%s %s %s nofail,x-systemd.growfs 0 2`,
		// The empty mount point is locked while the disk is absent.
		`chattr +i "$TARGET$DATA_MOUNT"`,
		`DATA_MOUNT='/data'`,
		`DATA_LABEL='nb-data'`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("install.sh missing %q", want)
		}
	}
}

func TestDataDiskCustomMount(t *testing.T) {
	doc, err := RenderInstall(dataInput(t, "/srv/data"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(decodeInstallScript(t, doc), `DATA_MOUNT='/srv/data'`) {
		t.Error("custom data_mount not rendered into install.sh")
	}
}

func TestDataGrowUnit(t *testing.T) {
	u := dataGrowUnit("/dev/disk/by-id/scsi-data", "/data")
	for _, want := range []string{
		"ExecStart=/usr/bin/growpart /dev/disk/by-id/scsi-data 1",
		"ConditionPathExists=/dev/disk/by-partlabel/nb-data",
		"Before=local-fs-pre.target data.mount", // grows the partition before the mount
		"SuccessExitStatus=0 1 2",                // growpart exits 1 on NOCHANGE
		"WantedBy=local-fs.target",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("grow unit missing %q:\n%s", want, u)
		}
	}
}

// cloud-init is ordered after the mount but only Wants it, so a missing nofail
// mount does not stop cloud-init (research R8).
func TestDataOrderingDropins(t *testing.T) {
	in := dataInput(t, "")
	files := in.dataPlacedFiles()
	paths := map[string]string{}
	for _, f := range files {
		paths[f.Path] = f.Content
	}
	for _, p := range []string{
		"/etc/systemd/system/netbootd-data-grow.service",
		"/etc/systemd/system/cloud-config.service.d/10-netbootd-data.conf",
		"/etc/systemd/system/cloud-final.service.d/10-netbootd-data.conf",
	} {
		if _, ok := paths[p]; !ok {
			t.Errorf("missing placed file %q", p)
		}
	}
	order := paths["/etc/systemd/system/cloud-config.service.d/10-netbootd-data.conf"]
	if !strings.Contains(order, "Wants=data.mount") || !strings.Contains(order, "After=data.mount") {
		t.Errorf("ordering drop-in should Wants+After the mount: %q", order)
	}
	if strings.Contains(order, "Requires=") {
		t.Errorf("ordering drop-in must not Require the mount: %q", order)
	}
}

func TestSystemdMountName(t *testing.T) {
	cases := map[string]string{"/data": "data.mount", "/srv/x": "srv-x.mount", "/opt/a/b": "opt-a-b.mount"}
	for mount, want := range cases {
		if got := systemdMountName(mount); got != want {
			t.Errorf("systemdMountName(%q) = %q, want %q", mount, got, want)
		}
	}
}

// With the data disk off, none of its files or vars appear.
func TestNoDataDiskWhenDisabled(t *testing.T) {
	doc, err := RenderInstall(baseInstall())
	if err != nil {
		t.Fatal(err)
	}
	script := decodeInstallScript(t, doc)
	for _, absent := range []string{"preflight_data_disk", "DATA_MOUNT=", "mkfs.ext4"} {
		if strings.Contains(script, absent) {
			t.Errorf("install.sh should not mention %q without a data disk", absent)
		}
	}
}
