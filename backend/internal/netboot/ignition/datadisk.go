package ignition

import (
	"fmt"

	"github.com/menta2k/universe/backend/internal/biz"
)

// The data disk (003, research R2): one GPT partition labelled nb-data
// holding a filesystem labelled nb-data, mounted at /var/mnt/data, with
// /var/lib/{docker,containerd,apps} bind-mounted from it.
const (
	dataLabel    = "nb-data"
	dataMount    = "/var/mnt/data"
	dataDropin   = "10-netbootd-data.conf"
	dataDirsUnit = "netbootd-data-dirs.service"
)

// dataBinds maps each bind-mount unit to its source directory and target.
var dataBinds = []struct{ unit, dir, where string }{
	{"var-lib-docker.mount", "docker", "/var/lib/docker"},
	{"var-lib-containerd.mount", "containerd", "/var/lib/containerd"},
	{"var-lib-apps.mount", "apps", "/var/lib/apps"},
}

// addDataDisk adds the data disk when the profile enables it. Existing
// data is kept: wipe_table/wipe_filesystem are set only for a session that
// consumed the machine's one-shot wipe flag (research R3).
func (l *lifecycle) addDataDisk(in Input) error {
	p, m := in.Profile, in.Machine
	if !p.DataDiskEnabled {
		return nil
	}
	fs, ok := biz.ParseDataFS(string(p.DataFS))
	switch {
	case m.DataDisk == "":
		return fmt.Errorf("profile enables a data disk but machine %s has no data_disk", m.Name)
	case !biz.ValidDataDiskPath(m.DataDisk):
		return fmt.Errorf("invalid data disk %q", m.DataDisk)
	case m.DataDisk == in.installDisk():
		return fmt.Errorf("data disk %s is the install disk", m.DataDisk)
	case !ok:
		return fmt.Errorf("invalid data filesystem %q", p.DataFS)
	}
	l.disks = append(l.disks, disk{Device: m.DataDisk, WipeTable: ptr(in.DataWipe),
		Partitions: []partition{{Number: 1, Label: dataLabel, SizeMiB: ptr(0)}}})
	l.filesystems = append(l.filesystems, filesystem{
		Device: m.DataDisk + "-part1", Format: string(fs), Label: dataLabel, Path: dataMount,
		WipeFilesystem: ptr(in.DataWipe), WithMountUnit: ptr(true),
	})
	l.units = append(l.units, unit{Name: dataDirsUnit, Enabled: ptr(true), Contents: dataDirsUnitText})
	for _, b := range dataBinds {
		l.units = append(l.units, unit{Name: b.unit, Enabled: ptr(true), Contents: bindMountUnit(b.dir, b.where)})
	}
	dropinText := "[Unit]\nRequiresMountsFor=/var/lib/docker /var/lib/containerd\n"
	for _, u := range []string{"docker.service", "containerd.service"} {
		l.units = append(l.units, unit{Name: u, Dropins: []dropin{{Name: dataDropin, Contents: dropinText}}})
	}
	return nil
}

// dataDirsUnitText creates the bind sources on the data filesystem and the
// mount points, before local-fs.target (no default dependencies: those
// would order it after local-fs.target and form a cycle).
const dataDirsUnitText = `[Unit]
Description=netbootd data disk directories
DefaultDependencies=no
RequiresMountsFor=` + dataMount + `
Before=local-fs.target var-lib-docker.mount var-lib-containerd.mount var-lib-apps.mount

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/bin/mkdir -p ` + dataMount + `/docker ` + dataMount + `/containerd ` + dataMount + `/apps /var/lib/docker /var/lib/containerd /var/lib/apps

[Install]
WantedBy=local-fs.target
`

func bindMountUnit(dir, where string) string {
	return "[Unit]\nDescription=netbootd data disk: " + where + "\n" +
		"RequiresMountsFor=" + dataMount + "\nRequires=" + dataDirsUnit + "\nAfter=" + dataDirsUnit + "\n" +
		"Before=docker.service containerd.service\n\n" +
		"[Mount]\nWhat=" + dataMount + "/" + dir + "\nWhere=" + where + "\nType=none\nOptions=bind\n\n" +
		"[Install]\nWantedBy=local-fs.target\n"
}
