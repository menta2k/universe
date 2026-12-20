package cloudimage

import (
	"strings"

	"github.com/menta2k/universe/backend/internal/biz"
)

// The cloud-image data disk (004, research R8): one GPT partition labelled
// nb-data holding an ext4 filesystem labelled nb-data, mounted at the
// profile's data_mount (default /data). Unlike Flatcar, there is no Ignition
// on the installed system, so install.sh partitions and formats the disk and
// writes the fstab line (its UUID is known only then). The static units below
// are staged as ordinary settings files.
const (
	dataLabel        = "nb-data"
	defaultDataMount = "/data"
	dataGrowService  = "/etc/systemd/system/netbootd-data-grow.service"
	dataGrowUnitName = "netbootd-data-grow.service"
)

// dataMountPoint is the profile's data_mount, or the default.
func dataMountPoint(p *biz.Profile) string {
	if p.DataMount != "" {
		return p.DataMount
	}
	return defaultDataMount
}

// dataDiskEnabled reports whether this install manages a data disk.
func (in InstallInput) dataDiskEnabled() bool {
	return in.Seed.Profile.DataDiskEnabled && in.Seed.Machine.DataDisk != ""
}

// dataPlacedFiles are the data disk's static settings files (§5): the
// partition-growth service and the drop-ins that order cloud-init after the
// mount without requiring it (a missing disk must not stop cloud-init).
func (in InstallInput) dataPlacedFiles() []placed {
	mount := dataMountPoint(in.Seed.Profile)
	// Order cloud-config / cloud-final after the mount, but only Wants it, so a
	// nofail mount that did not happen does not block cloud-init (research R8).
	order := "[Unit]\nWants=" + systemdMountName(mount) + "\nAfter=" + systemdMountName(mount) + "\n"
	return []placed{
		{Path: dataGrowService, Mode: 0o644, Content: dataGrowUnit(in.Seed.Machine.DataDisk, mount)},
		{Path: "/etc/systemd/system/cloud-config.service.d/10-netbootd-data.conf", Mode: 0o644, Content: order},
		{Path: "/etc/systemd/system/cloud-final.service.d/10-netbootd-data.conf", Mode: 0o644, Content: order},
	}
}

// systemdMountName is the unit name systemd derives from a mount point, e.g.
// /data -> data.mount, /srv/x -> srv-x.mount.
func systemdMountName(mount string) string {
	trimmed := strings.Trim(mount, "/")
	if trimmed == "" {
		return "-.mount"
	}
	return strings.ReplaceAll(trimmed, "/", "-") + ".mount"
}

// dataGrowUnit grows the data partition to fill the disk before it is mounted;
// the fstab entry's x-systemd.growfs then grows the filesystem. growpart exits
// 1 when there is nothing to do, which is success here.
func dataGrowUnit(disk, mount string) string {
	return "[Unit]\n" +
		"Description=netbootd grow data partition\n" +
		"DefaultDependencies=no\n" +
		"After=systemd-udev-settle.service\n" +
		"Before=local-fs-pre.target " + systemdMountName(mount) + "\n" +
		"ConditionPathExists=/dev/disk/by-partlabel/" + dataLabel + "\n\n" +
		"[Service]\n" +
		"Type=oneshot\n" +
		"RemainAfterExit=yes\n" +
		"ExecStart=/usr/bin/growpart " + disk + " 1\n" +
		"SuccessExitStatus=0 1 2\n\n" +
		"[Install]\n" +
		"WantedBy=local-fs.target\n"
}
