package scriptrun

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testToken = "abcDEF0123456789_tok"

func renderOK(t *testing.T) []File {
	t.Helper()
	files, err := Render(Input{BootURL: "http://10.0.0.1:8082", Token: testToken, Interval: 5 * time.Minute})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	return files
}

func fileByPath(files []File, path string) (File, bool) {
	for _, f := range files {
		if f.Path == path {
			return f, true
		}
	}
	return File{}, false
}

func TestRenderProducesAllFiles(t *testing.T) {
	files := renderOK(t)
	for _, want := range []string{RunnerPath, EnvPath, ServicePath, TimerPath} {
		if _, ok := fileByPath(files, want); !ok {
			t.Errorf("missing rendered file %s", want)
		}
	}
	env, _ := fileByPath(files, EnvPath)
	if env.Mode != 0o600 {
		t.Errorf("env file mode = %o, want 0600 (holds the host token)", env.Mode)
	}
	if !strings.Contains(env.Content, testToken) {
		t.Error("env file should carry the token")
	}
	if !strings.Contains(env.Content, "http://10.0.0.1:8082") {
		t.Error("env file should carry the boot url")
	}
	runner, _ := fileByPath(files, RunnerPath)
	if runner.Mode != 0o755 {
		t.Errorf("runner mode = %o, want 0755", runner.Mode)
	}
	for _, frag := range []string{"sha256sum", "integrity_failed", "/boot/scripts/$TOKEN/result", DoneDir} {
		if !strings.Contains(runner.Content, frag) {
			t.Errorf("runner missing expected fragment %q", frag)
		}
	}
	timer, _ := fileByPath(files, TimerPath)
	if !strings.Contains(timer.Content, "OnUnitActiveSec=300s") {
		t.Errorf("timer interval not rendered from Input.Interval:\n%s", timer.Content)
	}
}

func TestRenderValidation(t *testing.T) {
	if _, err := Render(Input{BootURL: "ftp://bad", Token: testToken}); err == nil {
		t.Error("bad boot url should fail")
	}
	if _, err := Render(Input{BootURL: "http://10.0.0.1:8082", Token: "short"}); err == nil {
		t.Error("short token should fail")
	}
}

// TestRunnerShellSyntax checks the rendered runner is valid bash (bash -n).
func TestRunnerShellSyntax(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	files := renderOK(t)
	runner, _ := fileByPath(files, RunnerPath)
	path := filepath.Join(t.TempDir(), "runner.sh")
	if err := os.WriteFile(path, []byte(runner.Content), 0o700); err != nil { //nolint:gosec
		t.Fatal(err)
	}
	if out, err := exec.Command(bash, "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("bash -n failed: %v\n%s", err, out)
	}
}
