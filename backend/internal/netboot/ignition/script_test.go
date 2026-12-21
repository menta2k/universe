package ignition

import (
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/netboot/scriptrun"
)

const testScriptToken = "script-token-CCCCCCCCCCCCCCCCC"

func hasFile(c ignCfg, path string) (string, bool) {
	for _, f := range c.Storage.Files {
		if f.Path == path {
			return f.Contents.Source, true
		}
	}
	return "", false
}

// TestTargetStagesScriptRunner proves a Flatcar install with a script token
// stages the runner files and enables its timer on the installed system, and
// that without a token nothing script-related is staged.
func TestTargetStagesScriptRunner(t *testing.T) {
	in := baseInput()
	in.ScriptToken = testScriptToken
	_, _, target := renderBoth(t, in)

	// runner.sh and the env file are storage files; service + timer are units.
	runner, mode := target.file(t, scriptrun.RunnerPath)
	if mode != 0o755 || !strings.Contains(runner, "#!/bin/bash") {
		t.Errorf("runner.sh staged wrong: mode=%o", mode)
	}
	if _, ok := hasFile(target, scriptrun.EnvPath); !ok {
		t.Error("runner env file not staged")
	}
	if !target.enabled(scriptrun.TimerName) {
		t.Error("script timer not enabled on the target")
	}

	// Without a token, the runner is absent (Secure by Default).
	_, _, plain := renderBoth(t, baseInput())
	if _, ok := hasFile(plain, scriptrun.RunnerPath); ok {
		t.Error("runner staged without a script token")
	}
	if plain.enabled(scriptrun.TimerName) {
		t.Error("script timer enabled without a token")
	}
}

// TestTargetScriptRunnerUsesVerifyBase proves the staged runner's env points at
// the production-reachable verify base, not the provisioning boot URL.
func TestTargetScriptRunnerUsesVerifyBase(t *testing.T) {
	in := baseInput()
	in.VerifyURL = "http://192.0.2.1:8082"
	in.ScriptToken = testScriptToken
	_, _, target := renderBoth(t, in)
	env, _ := target.file(t, scriptrun.EnvPath)
	if !strings.Contains(env, "192.0.2.1:8082") {
		t.Errorf("runner env does not point at the verify base:\n%s", env)
	}
}
