package ignition

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

func previewInput() PreviewInput {
	in := baseInput()
	in.Profile.InstallPasswordHash = "$6$salt$secrethashvalue"
	in.Machine.InstallNetwork.DNS = []string{"10.0.0.53"}
	return PreviewInput{Machine: in.Machine, Profile: in.Profile, BootURL: in.BootURL,
		VerifyURL: in.VerifyURL, FlatcarVersion: "4757.2.5"}
}

func TestPreviewRedactsAndDecodes(t *testing.T) {
	res, err := Preview(previewInput())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secrethashvalue", previewToken, previewVerifyToken} {
		if strings.Contains(res.Config, secret) || strings.Contains(res.Cmdline, secret) {
			t.Errorf("preview leaks %q", secret)
		}
	}
	for _, want := range []string{"<redacted>", "/boot/report/<token>", "/boot/verify/<verify-token>"} {
		if !strings.Contains(res.Config, want) {
			t.Errorf("preview lacks %q", want)
		}
	}
	if !strings.Contains(res.Cmdline, "ignition.config.url=http://boot:8082/boot/ignition/<token>") {
		t.Errorf("cmdline = %s", res.Cmdline)
	}
	// The target config is shown decoded inline, its files readable.
	var doc map[string]any
	if err := json.Unmarshal([]byte(res.Config), &doc); err != nil {
		t.Fatalf("preview is not JSON: %v", err)
	}
	for _, want := range []string{
		"PasswordAuthentication no", // sshd_config
		"table inet netbootd",       // nftables rules
		"netbootd-verify.service",   // verify unit
		"/opt/netbootd/target.ign",
	} {
		if !strings.Contains(res.Config, want) {
			t.Errorf("preview lacks %q", want)
		}
	}
	if strings.Count(res.Config, `"version": "3.4.0"`) != 2 {
		t.Error("the target config should be shown decoded alongside the install config")
	}
	if strings.Contains(res.Config, "data:,") {
		t.Error("preview still contains encoded data URLs")
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}
}

func TestPreviewWarnings(t *testing.T) {
	in := previewInput()
	in.Machine.InstallNetwork = biz.InstallNetwork{}
	in.Machine.NetworkConfig = map[string]any{"version": 2}
	in.Profile.DefaultDNS = nil
	in.FlatcarVersion = ""
	res, err := Preview(in)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"machine has no production network; installed OS will use DHCP",
		"no DNS configured",
		"machine network_config override is ignored for flatcar",
		"no stored boot files for channel stable",
	}
	got := strings.Join(res.Warnings, "\n")
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing warning %q in %v", w, res.Warnings)
		}
	}
	if !strings.Contains(res.Config, "-V '<version>'") {
		t.Error("an unresolved version should render as <version>")
	}
}

func TestPreviewFixtureMachine(t *testing.T) {
	in := previewInput()
	in.Machine = nil
	res, err := Preview(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Config, "preview-host") {
		t.Error("fixture machine not used")
	}
	if len(res.Warnings) != 0 {
		t.Errorf("fixture produced machine warnings: %v", res.Warnings)
	}
}
