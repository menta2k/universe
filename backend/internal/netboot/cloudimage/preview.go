package cloudimage

import (
	"errors"
	"strings"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/ignition"
)

// Stand-ins for secrets. They pass the same checks as real values and are
// replaced in the output.
const (
	previewToken   = "PREVIEWxINSTALLxTOKEN0000"
	previewHash    = "$6$PREVIEWxSALT$PREVIEWxHASH"
	previewSession = "preview"
	previewBootURL = "http://netbootd.invalid:8082"
	redacted       = "[redacted]"
)

// PreviewInput describes a preview. A nil Machine uses a sample machine and
// leaves out warnings about it.
type PreviewInput struct {
	Machine *biz.Machine
	Profile *biz.Profile
	BootURL string
	// ImageReady reports whether the image the profile asks for is stored.
	ImageReady bool
}

// PreviewResult is what an operator sees: the documents without secrets.
type PreviewResult struct {
	Seed
	Cmdline  string
	Warnings []string
}

// Preview renders the first-boot settings a machine would get.
func Preview(in PreviewInput) (PreviewResult, error) {
	if in.Profile == nil {
		return PreviewResult{}, errors.New("preview: profile is required")
	}
	profile := *in.Profile
	if profile.InstallPasswordHash != "" {
		profile.InstallPasswordHash = previewHash
	}
	machine := in.Machine
	if machine == nil {
		machine = &biz.Machine{Name: "preview-host", MAC: "52:54:00:00:00:01"}
	}
	seed, err := RenderSeed(Input{SessionID: previewSession, Machine: machine, Profile: &profile})
	if err != nil {
		return PreviewResult{}, err
	}
	bootURL := in.BootURL
	if bootURL == "" {
		bootURL = previewBootURL
	}
	cmdline, err := ignition.Cmdline(ignition.Input{Machine: machine, Profile: &profile, BootURL: bootURL, Token: previewToken})
	if err != nil {
		return PreviewResult{}, err
	}
	seed.UserData = strings.ReplaceAll(seed.UserData, previewHash, redacted)
	return PreviewResult{
		Seed: seed, Cmdline: strings.ReplaceAll(cmdline, previewToken, redacted), Warnings: warnings(in),
	}, nil
}

func warnings(in PreviewInput) []string {
	var w []string
	add := func(cond bool, msg string) {
		if cond {
			w = append(w, msg)
		}
	}
	p, m := in.Profile, in.Machine
	if v := p.CloudImageVersion; v != "" {
		add(!in.ImageReady, "image "+v+" is not ready; machines can't install")
	} else {
		add(!in.ImageReady, "no image is ready; machines can't install")
	}
	if m == nil {
		return w
	}
	static := m.InstallNetwork.IsSet()
	add(!static, "the machine has no production network and will use DHCP")
	add(static && len(m.InstallNetwork.DNS) == 0 && len(p.DefaultDNS) == 0, "no DNS server is set")
	add(len(m.NetworkConfig) > 0, "the machine's network_config is not supported; use its production network fields")
	add(p.DataDiskEnabled && m.DataDisk == "", "the profile uses a data disk, but the machine has no data disk set")
	add(!p.DataDiskEnabled && m.DataDisk != "", "the machine has a data disk, but the profile does not use it")
	add(m.WindowStartOverride != "", "the machine's maintenance window is ignored")
	return w
}
