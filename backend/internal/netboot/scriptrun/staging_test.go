package scriptrun

import (
	"strings"
	"testing"
)

func TestRenderStaging(t *testing.T) {
	s, err := RenderStaging(Input{BootURL: "http://10.0.0.1:8080", Token: testToken})
	if err != nil {
		t.Fatalf("render staging: %v", err)
	}
	if len(s.Files) != 4 {
		t.Fatalf("expected 4 files, got %d", len(s.Files))
	}
	// The enable commands reload systemd then start the timer.
	joined := strings.Join(s.Runcmd, "\n")
	if !strings.Contains(joined, "daemon-reload") || !strings.Contains(joined, "enable --now "+TimerName) {
		t.Errorf("runcmd missing enable steps: %q", s.Runcmd)
	}
}

func TestCloudInitWriteFiles(t *testing.T) {
	s, err := RenderStaging(Input{BootURL: "http://10.0.0.1:8080", Token: testToken})
	if err != nil {
		t.Fatalf("render staging: %v", err)
	}
	out := s.CloudInitWriteFiles("  ")
	// Each file appears with its path and octal permissions, under a list item.
	for _, want := range []string{
		"  - path: " + RunnerPath,
		"  - path: " + EnvPath,
		"    permissions: \"0600\"",
		"    content: |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("cloud-init output missing %q\n---\n%s", want, out)
		}
	}
	// The env file carries the token, indented inside the block scalar.
	if !strings.Contains(out, "TOKEN='"+testToken+"'") {
		t.Errorf("token not staged into env file content:\n%s", out)
	}
}
