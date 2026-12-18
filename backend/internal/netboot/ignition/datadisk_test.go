package ignition

import (
	"strings"
	"testing"
)

const testDataDisk = "/dev/disk/by-id/virtio-DATA0"

func dataDiskInput(wipe bool) Input {
	in := baseInput()
	in.Profile.InstallDisk = "/dev/disk/by-id/virtio-OS0"
	in.Profile.DataDiskEnabled, in.Profile.DataFS = true, "ext4"
	in.Machine.DataDisk = testDataDisk
	in.DataWipe = wipe
	return in
}

func TestRenderDataDiskKeep(t *testing.T) {
	_, target, sc := renderTargetRaw(t, dataDiskInput(false))
	d := sc.Storage.Disks
	if len(d) != 1 || d[0].Device != testDataDisk || d[0].WipeTable == nil || *d[0].WipeTable ||
		len(d[0].Partitions) != 1 || d[0].Partitions[0].Label != "nb-data" || d[0].Partitions[0].Number != 1 {
		t.Fatalf("disks = %+v", d)
	}
	fs := sc.Storage.Filesystems
	if len(fs) != 1 || fs[0].Device != testDataDisk+"-part1" || fs[0].Format != "ext4" ||
		fs[0].Label != "nb-data" || fs[0].Path != "/var/mnt/data" || fs[0].WipeFilesystem == nil || *fs[0].WipeFilesystem {
		t.Fatalf("filesystems = %+v", fs)
	}
	for _, m := range []struct{ unit, what string }{
		{"var-lib-docker.mount", "/var/mnt/data/docker"},
		{"var-lib-containerd.mount", "/var/mnt/data/containerd"},
		{"var-lib-apps.mount", "/var/mnt/data/apps"},
	} {
		c, ok := target.unit(m.unit)
		if !ok || !strings.Contains(c, "RequiresMountsFor=/var/mnt/data") || !strings.Contains(c, "What="+m.what) ||
			!strings.Contains(c, "Options=bind") || !target.enabled(m.unit) {
			t.Errorf("%s = %q", m.unit, c)
		}
	}
	if c, ok := target.unit("var-mnt-data.mount"); !ok || !strings.Contains(c, "Where=/var/mnt/data") {
		t.Errorf("data mount unit = %q", c)
	}
	if c, ok := target.unit("netbootd-data-dirs.service"); !ok || !strings.Contains(c, "mkdir -p") {
		t.Errorf("dirs unit = %q", c)
	}
	for _, u := range []string{"docker.service", "containerd.service"} {
		if c := target.dropin(u, "10-netbootd-data.conf"); !strings.Contains(c, "RequiresMountsFor=/var/lib/docker /var/lib/containerd") {
			t.Errorf("%s drop-in = %q", u, c)
		}
	}
}

func TestRenderDataDiskWipeAndXFS(t *testing.T) {
	in := dataDiskInput(true)
	in.Profile.DataFS = "xfs"
	_, _, sc := renderTargetRaw(t, in)
	if w := sc.Storage.Disks[0].WipeTable; w == nil || !*w {
		t.Error("wipe_table not set on a wipe session")
	}
	if fs := sc.Storage.Filesystems[0]; fs.WipeFilesystem == nil || !*fs.WipeFilesystem || fs.Format != "xfs" {
		t.Errorf("filesystem = %+v", fs)
	}
}

func TestRenderDataDiskGolden(t *testing.T) {
	for name, wipe := range map[string]bool{"datadisk_keep": false, "datadisk_wipe": true} {
		out, err := RenderInstall(dataDiskInput(wipe))
		if err != nil {
			t.Fatal(err)
		}
		goldenCheck(t, name, out)
	}
}

func TestRenderNoDataDisk(t *testing.T) {
	in := baseInput()
	in.Machine.DataDisk = testDataDisk // set on the machine, but the profile does not enable it
	raw, target, sc := renderTargetRaw(t, in)
	if len(sc.Storage.Disks)+len(sc.Storage.Filesystems) > 0 || strings.Contains(raw, "nb-data") {
		t.Error("data disk rendered without data_disk_enabled")
	}
	if _, ok := target.unit("var-lib-docker.mount"); ok {
		t.Error("bind mounts rendered without a data disk")
	}
}

func TestRenderDataDiskErrors(t *testing.T) {
	cases := map[string]func(*Input){
		"no machine disk": func(in *Input) { in.Machine.DataDisk = "" },
		"bad disk path":   func(in *Input) { in.Machine.DataDisk = "/dev/sdb" },
		"same as install": func(in *Input) { in.Machine.DataDisk = in.Profile.InstallDisk },
		"bad fs":          func(in *Input) { in.Profile.DataFS = "btrfs" },
	}
	for name, mut := range cases {
		in := dataDiskInput(false)
		mut(&in)
		if _, err := RenderInstall(in); err == nil {
			t.Errorf("%s: rendered", name)
		}
	}
}
