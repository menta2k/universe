package ignition

import (
	"strings"

	"github.com/menta2k/universe/backend/internal/biz"
)

// lifecycle is the 003 day-2 part of a target config: the data disk, the
// update configuration and Docker Compose. renderTarget merges it in.
type lifecycle struct {
	disks       []disk
	filesystems []filesystem
	files       []file
	links       []link
	units       []unit
}

// renderLifecycle collects every lifecycle part for in.
func renderLifecycle(in Input) (lifecycle, error) {
	var l lifecycle
	upd, err := updateConfFile(in)
	if err != nil {
		return l, err
	}
	l.files = append(l.files, upd)
	if err := l.addDataDisk(in); err != nil {
		return l, err
	}
	if err := l.addCompose(in); err != nil {
		return l, err
	}
	return l, nil
}

// verifyVars are the verify.sh template values: the 002 checks plus the
// expected update.conf values, the data disk and the Compose version.
func verifyVars(in Input) map[string]any {
	p := in.Profile
	stored, _ := biz.ParseUpdateSource(string(p.UpdateSource))
	server := "default"
	switch biz.ResolveUpdateSource(stored, in.UpdateServerURL != "") {
	case biz.UpdateInternal:
		server = in.UpdateServerURL
	case biz.UpdateDisabled:
		server = "disabled"
	}
	group := p.UpdateGroup
	if group == "" {
		group = p.Release
	}
	strategy, _ := biz.ParseRebootStrategy(string(p.RebootStrategy))
	dataDisk := ""
	if p.DataDiskEnabled {
		dataDisk = in.Machine.DataDisk
	}
	return map[string]any{
		"Hostname": in.Machine.Name, "ProdAddress": in.Machine.InstallNetwork.Address,
		"ProdGateway": in.Machine.InstallNetwork.Gateway,
		"UpdateGroup": group, "UpdateServer": server, "RebootStrategy": string(strategy),
		"DataDisk": dataDisk, "ComposeVersion": p.ComposeVersion,
	}
}

// installVars are the install.sh template values; DataDisk is set only when
// the profile enables a data disk, which adds the preflight (contracts §2).
func installVars(in Input) map[string]any {
	v := map[string]any{
		"ReportURL": in.bootURL() + "/boot/report/" + in.Token, "InstallDisk": in.installDisk(),
		"BootMAC": strings.ToLower(in.Machine.MAC), "ProdNetwork": in.Machine.InstallNetwork.Address != "",
		"Version": in.FlatcarVersion, "MirrorURL": in.bootURL() + "/boot/flatcar",
	}
	if in.Profile.DataDiskEnabled {
		fs, _ := biz.ParseDataFS(string(in.Profile.DataFS))
		wipe := "0"
		if in.DataWipe {
			wipe = "1"
		}
		v["DataDisk"], v["DataFS"], v["DataWipe"] = in.Machine.DataDisk, string(fs), wipe
	}
	return v
}
