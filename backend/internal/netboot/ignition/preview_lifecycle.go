package ignition

import "github.com/menta2k/universe/backend/internal/biz"

// Placeholders a preview renders with when the real value is missing; the
// matching warning tells the operator what a real install would need.
const (
	previewDataDisk = "/dev/disk/by-id/PREVIEW-DATA-DISK"
	previewPin      = "0000000000000000000000000000000000000000000000000000000000000000"
)

// previewLifecycle adjusts the render input for the 003 lifecycle fields
// and returns the operator warnings (contracts/admin-api.md, Preview).
// withMachine is false when the preview uses the fixture machine.
func previewLifecycle(in *Input, withMachine bool) []string {
	var w []string
	p, m := in.Profile, in.Machine
	if p.UpdateSource == biz.UpdatePublic {
		w = append(w, "update source is public: hosts need internet access")
	}
	if p.UpdateSource == biz.UpdateInternal && in.UpdateServerURL == "" {
		w = append(w, "update source is internal but no update server is configured")
		in.UpdateServerURL = "http://update-server.invalid/v1/update/"
	}
	if m.WindowStartOverride != "" && p.WindowStart == "" {
		w = append(w, "window override ignored: profile has no maintenance window")
	}
	switch {
	case p.DataDiskEnabled && m.DataDisk == "":
		if withMachine {
			w = append(w, "data disk enabled but the sample machine has no data_disk")
		}
		m.DataDisk = previewDataDisk
	case !p.DataDiskEnabled && m.DataDisk != "":
		w = append(w, "machine has data_disk but the profile does not enable it; ignored")
	}
	if len(p.ComposeStacks) > 0 && p.ComposeVersion == "" {
		w = append(w, "compose stacks are ignored without a compose_version")
	}
	if p.ComposeVersion != "" && in.ComposeSHA256 == "" {
		w = append(w, "compose "+p.ComposeVersion+" is not mirrored")
		in.ComposeSHA256 = previewPin
	}
	return w
}
