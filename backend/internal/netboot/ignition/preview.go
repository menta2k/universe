package ignition

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/menta2k/universe/backend/internal/biz"
)

// Sentinels rendered in place of secrets and unresolved values, then replaced
// in the preview output. They satisfy the render validators.
const (
	previewToken       = "PREVIEWxINSTALLxTOKEN0000"
	previewVerifyToken = "PREVIEWxVERIFYxTOKEN00000"
	previewHash        = "$6$PREVIEWxSALT$PREVIEWxHASH"
	previewVersion     = "99999.99.99"
	defaultPreviewURL  = "http://netbootd.invalid:8082"
)

// PreviewInput describes a Flatcar preview. A nil Machine uses a fixture
// machine and skips machine warnings; an empty FlatcarVersion means no
// complete set is stored for the profile.
type PreviewInput struct {
	Machine        *biz.Machine
	Profile        *biz.Profile
	BootURL        string
	VerifyURL      string
	FlatcarVersion string
	// 003: the configured internal update server, and the pinned hash of the
	// profile's Compose version ("" when it is not mirrored).
	UpdateServerURL string
	ComposeSHA256   string
}

// PreviewResult is the redacted install config, the kernel command line and
// operator warnings (contracts/admin-api.md).
type PreviewResult struct {
	Config   string
	Cmdline  string
	Warnings []string
}

// Preview renders the install config as an operator sees it: credentials
// replaced by <redacted>/<token>/<verify-token>, every embedded file decoded
// and the target config shown inline as JSON.
func Preview(in PreviewInput) (PreviewResult, error) {
	if in.Profile == nil {
		return PreviewResult{}, fmt.Errorf("preview: profile is required")
	}
	profile := *in.Profile
	if profile.InstallPasswordHash != "" {
		profile.InstallPasswordHash = previewHash
	}
	machine, warnings := previewMachine(in)
	if in.FlatcarVersion == "" {
		warnings = append(warnings, noFilesWarning(&profile))
	}
	render := Input{
		Machine: machine, Profile: &profile, BootURL: orDefault(in.BootURL), VerifyURL: in.VerifyURL,
		Token: previewToken, VerifyToken: previewVerifyToken, FlatcarVersion: in.FlatcarVersion,
		UpdateServerURL: in.UpdateServerURL, ComposeSHA256: in.ComposeSHA256,
	}
	warnings = append(warnings, previewLifecycle(&render, in.Machine != nil)...)
	if render.FlatcarVersion == "" {
		render.FlatcarVersion = previewVersion
	}
	out, err := RenderInstall(render)
	if err != nil {
		return PreviewResult{}, err
	}
	cmdline, err := Cmdline(render)
	if err != nil {
		return PreviewResult{}, err
	}
	decoded, err := decodeConfig(out)
	if err != nil {
		return PreviewResult{}, err
	}
	pretty, err := json.MarshalIndent(decoded, "", "  ")
	if err != nil {
		return PreviewResult{}, err
	}
	return PreviewResult{Config: redact(string(pretty)), Cmdline: redact(cmdline), Warnings: warnings}, nil
}

func orDefault(u string) string {
	if u == "" {
		return defaultPreviewURL
	}
	return u
}

// previewMachine returns the machine to render and its warnings.
func previewMachine(in PreviewInput) (*biz.Machine, []string) {
	if in.Machine == nil {
		return &biz.Machine{ID: "preview", MAC: "52:54:00:00:00:01", Name: "preview-host"}, nil
	}
	m := *in.Machine // previewLifecycle may substitute placeholders
	in.Machine = &m
	var w []string
	n := in.Machine.InstallNetwork
	if n.Address == "" {
		w = append(w, "machine has no production network; installed OS will use DHCP")
	}
	if len(n.DNS) == 0 && len(in.Profile.DefaultDNS) == 0 {
		w = append(w, "no DNS configured")
	}
	if len(in.Machine.NetworkConfig) > 0 {
		w = append(w, "machine network_config override is ignored for flatcar")
	}
	return in.Machine, w
}

func noFilesWarning(p *biz.Profile) string {
	if p.FlatcarVersion != "" {
		return "no stored boot files for flatcar " + p.FlatcarVersion
	}
	return "no stored boot files for channel " + p.Release
}

func redact(s string) string {
	return strings.NewReplacer(
		previewToken, "<token>", previewVerifyToken, "<verify-token>",
		previewHash, "<redacted>", previewVersion, "<version>",
	).Replace(s)
}

// decodeConfig parses an Ignition config and replaces each file's data URL
// with its decoded text; the embedded target config becomes a JSON object.
func decodeConfig(cfg string) (map[string]any, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(cfg), &doc); err != nil {
		return nil, fmt.Errorf("preview: parse config: %w", err)
	}
	if ign, ok := doc["ignition"].(map[string]any); ok {
		if c, ok := ign["config"].(map[string]any); ok {
			merges, _ := c["merge"].([]any)
			for _, m := range merges {
				if err := decodeSource(m); err != nil {
					return nil, err
				}
			}
		}
	}
	st, _ := doc["storage"].(map[string]any)
	files, _ := st["files"].([]any)
	for _, f := range files {
		fm, _ := f.(map[string]any)
		if err := decodeSource(fm["contents"]); err != nil {
			return nil, err
		}
	}
	return doc, nil
}

// decodeSource rewrites {"source": "data:,..."} to {"inline": <decoded>}; an
// embedded Ignition config is decoded recursively.
func decodeSource(v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	src, _ := m["source"].(string)
	rest, ok := strings.CutPrefix(src, "data:,")
	if !ok {
		return nil
	}
	text, err := url.PathUnescape(rest)
	if err != nil {
		return fmt.Errorf("preview: decode data url: %w", err)
	}
	delete(m, "source")
	if strings.HasPrefix(strings.TrimSpace(text), "{") {
		if inner, err := decodeConfig(text); err == nil {
			m["inline"] = inner
			return nil
		}
	}
	m["inline"] = text
	return nil
}
