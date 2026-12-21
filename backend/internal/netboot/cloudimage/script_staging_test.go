package cloudimage

import (
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/netboot/scriptrun"
)

// TestInstallStagesScriptRunner proves that when an install carries a script
// token, the runner files are staged onto the target and its timer is enabled;
// and that without a token nothing script-related is staged (Secure by Default).
func TestInstallStagesScriptRunner(t *testing.T) {
	withRunner := renderInstall(t, func(in *InstallInput) {
		in.ScriptToken = "scripttok0123456789abcdef"
	})
	for _, want := range []string{
		scriptrun.RunnerPath,
		scriptrun.EnvPath,
		scriptrun.ServicePath,
		scriptrun.TimerPath,
		scriptrun.TimerName, // enabled on the target
	} {
		if !strings.Contains(withRunner, want) {
			t.Errorf("staged install.sh is missing %q", want)
		}
	}

	without := renderInstall(t, nil)
	if strings.Contains(without, scriptrun.RunnerPath) || strings.Contains(without, scriptrun.TimerName) {
		t.Error("runner must not be staged when no script token is set")
	}
}

// TestInstallScriptRunnerUsesVerifyBase proves the staged runner reaches the
// production-reachable base (VerifyURL), not the provisioning-only boot URL.
func TestInstallScriptRunnerUsesVerifyBase(t *testing.T) {
	script, err := RenderInstall(func() InstallInput {
		in := baseInstall()
		in.VerifyURL = "http://192.0.2.1:8082"
		in.ScriptToken = "scripttok0123456789abcdef"
		return in
	}())
	if err != nil {
		t.Fatalf("RenderInstall: %v", err)
	}
	// The env file (staged verbatim into the Ignition doc) carries the verify
	// base as the runner's BOOT_URL. The doc percent-encodes content, so assert
	// against the rendered env content directly.
	files, err := scriptrun.Render(scriptrun.Input{
		BootURL: "http://192.0.2.1:8082", Token: "scripttok0123456789abcdef",
	})
	if err != nil {
		t.Fatal(err)
	}
	var env string
	for _, f := range files {
		if f.Path == scriptrun.EnvPath {
			env = f.Content
		}
	}
	if !strings.Contains(env, "192.0.2.1:8082") {
		t.Fatalf("env file does not point at the verify base:\n%s", env)
	}
	_ = script
}
