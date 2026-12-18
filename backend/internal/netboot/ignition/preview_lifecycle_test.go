package ignition

import (
	"slices"
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

func TestPreviewLifecycleWarnings(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*PreviewInput)
		want string
	}{
		{"public updates", func(in *PreviewInput) { in.Profile.UpdateSource = biz.UpdatePublic },
			"update source is public: hosts need internet access"},
		{"internal without server", func(in *PreviewInput) { in.Profile.UpdateSource = biz.UpdateInternal },
			"update source is internal but no update server is configured"},
		{"override without window", func(in *PreviewInput) { in.Machine.WindowStartOverride = "Fri 01:00" },
			"window override ignored: profile has no maintenance window"},
		{"data disk, sample without", func(in *PreviewInput) { in.Profile.DataDiskEnabled = true },
			"data disk enabled but the sample machine has no data_disk"},
		{"machine disk ignored", func(in *PreviewInput) { in.Machine.DataDisk = "/dev/disk/by-id/virtio-DATA0" },
			"machine has data_disk but the profile does not enable it; ignored"},
		{"stacks without version", func(in *PreviewInput) { in.Profile.ComposeStacks = []string{"web"} },
			"compose stacks are ignored without a compose_version"},
		{"unmirrored compose", func(in *PreviewInput) { in.Profile.ComposeVersion = "5.8.1" },
			"compose 5.8.1 is not mirrored"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := previewInput()
			c.mut(&in)
			res, err := Preview(in)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(res.Warnings, c.want) {
				t.Errorf("warnings = %v, want %q", res.Warnings, c.want)
			}
		})
	}
}

func TestPreviewFixtureMachineDataDisk(t *testing.T) {
	in := previewInput()
	in.Machine, in.Profile.DataDiskEnabled = nil, true
	in.UpdateServerURL = "http://nebraska.lan:8000/v1/update/"
	in.Profile.ComposeVersion, in.ComposeSHA256 = "5.8.1", strings.Repeat("a", 64)
	res, err := Preview(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("fixture preview warns: %v", res.Warnings)
	}
	for _, want := range []string{previewDataDisk, "SERVER=http://nebraska.lan:8000/v1/update/", "sha256-aaaa"} {
		if !strings.Contains(res.Config, want) {
			t.Errorf("preview lacks %q", want)
		}
	}
}

func TestPreviewDoesNotMutateMachine(t *testing.T) {
	in := previewInput()
	in.Profile.DataDiskEnabled = true
	if _, err := Preview(in); err != nil {
		t.Fatal(err)
	}
	if in.Machine.DataDisk != "" {
		t.Error("preview wrote a placeholder into the caller's machine")
	}
}
