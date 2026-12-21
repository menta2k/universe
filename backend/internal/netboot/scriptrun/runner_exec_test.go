package scriptrun

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeCurl stands in for curl: it serves the pending JSON, writes fetched
// script bytes to the -o target, and appends POSTed result bodies to a log.
const fakeCurl = `#!/bin/bash
outfile=""; post=0; datafile=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) outfile="$2"; shift 2;;
    -X) [ "$2" = POST ] && post=1; shift 2;;
    --data-binary) datafile="${2#@}"; shift 2;;
    -H) shift 2;;
    http*) shift;;
    *) shift;;
  esac
done
if [ "$post" = 1 ]; then cat "$datafile" >> "$FAKE_DIR/posted.jsonl"; printf '\n' >> "$FAKE_DIR/posted.jsonl"; exit 0; fi
if [ -n "$outfile" ]; then cp "$FAKE_DIR/script" "$outfile"; exit 0; fi
cat "$FAKE_DIR/pending.json"
`

// prepareRunner renders the runner and rewrites its absolute env/done paths to
// test temp paths, returning the runnable script path and the fake dir.
func prepareRunner(t *testing.T, scriptBody, servedHash string) (runnerPath, fakeDir, doneDir, ranMarker string) {
	t.Helper()
	files, err := Render(Input{BootURL: "http://127.0.0.1:0", Token: testToken})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	runner, _ := fileByPath(files, RunnerPath)

	base := t.TempDir()
	fakeDir = filepath.Join(base, "fake")
	doneDir = filepath.Join(base, "done")
	envPath := filepath.Join(base, "runner.env")
	ranMarker = filepath.Join(base, "ran")
	for _, d := range []string{fakeDir, doneDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Rewrite the baked absolute paths to writable temp locations.
	content := strings.ReplaceAll(runner.Content, EnvPath, envPath)
	content = strings.ReplaceAll(content, DoneDir, doneDir)
	runnerPath = filepath.Join(base, "runner.sh")
	if err := os.WriteFile(runnerPath, []byte(content), 0o700); err != nil { //nolint:gosec
		t.Fatal(err)
	}

	// Env the runner sources.
	if err := os.WriteFile(envPath,
		[]byte("BOOT_URL=http://127.0.0.1:0\nTOKEN="+testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Served script + the pending item naming the hash to verify against.
	if err := os.WriteFile(filepath.Join(fakeDir, "script"), []byte(scriptBody), 0o644); err != nil { //nolint:gosec
		t.Fatal(err)
	}
	pending := fmt.Sprintf(
		`{"pending":[{"assignment_id":"a1","name":"touch-marker","version":1,"content_hash":%q}]}`, servedHash)
	if err := os.WriteFile(filepath.Join(fakeDir, "pending.json"), []byte(pending), 0o644); err != nil { //nolint:gosec
		t.Fatal(err)
	}
	return runnerPath, fakeDir, doneDir, ranMarker
}

func runRunner(t *testing.T, runnerPath, fakeDir string) {
	t.Helper()
	// A fake-curl-only bin dir, prepended to PATH so the real curl is shadowed
	// while sha256sum/date/python3 come from the system.
	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "curl"), []byte(fakeCurl), 0o755); err != nil { //nolint:gosec
		t.Fatal(err)
	}
	cmd := exec.Command("/usr/bin/bash", runnerPath)
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+":"+os.Getenv("PATH"),
		"FAKE_DIR="+fakeDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("runner failed: %v\n%s", err, out)
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestRunnerVerifiedRun(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	base := t.TempDir()
	ran := filepath.Join(base, "ran")
	body := "#!/bin/bash\ntouch " + ran + "\nexit 0\n"
	runnerPath, fakeDir, doneDir, _ := prepareRunner(t, body, sha256Hex([]byte(body)))

	runRunner(t, runnerPath, fakeDir)

	if _, err := os.Stat(ran); err != nil {
		t.Errorf("verified script did not run (no marker): %v", err)
	}
	posted := readFile(t, filepath.Join(fakeDir, "posted.jsonl"))
	if !strings.Contains(posted, `"outcome": "succeeded"`) || !strings.Contains(posted, `"exit_status": 0`) {
		t.Errorf("expected a succeeded exit-0 report, got:\n%s", posted)
	}
	// A done-marker was written so a re-run is a no-op.
	if entries, _ := os.ReadDir(doneDir); len(entries) != 1 {
		t.Errorf("expected one done-marker, got %d", len(entries))
	}
}

func TestRunnerRefusesTamperedScript(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	base := t.TempDir()
	ran := filepath.Join(base, "ran")
	body := "#!/bin/bash\ntouch " + ran + "\n"
	// Serve a hash that does NOT match the bytes: the runner must refuse.
	runnerPath, fakeDir, doneDir, _ := prepareRunner(t, body, strings.Repeat("0", 64))

	runRunner(t, runnerPath, fakeDir)

	if _, err := os.Stat(ran); err == nil {
		t.Error("tampered script was run; it must be refused")
	}
	posted := readFile(t, filepath.Join(fakeDir, "posted.jsonl"))
	if !strings.Contains(posted, `"outcome": "integrity_failed"`) {
		t.Errorf("expected an integrity_failed report, got:\n%s", posted)
	}
	// No done-marker: the item was not completed.
	if entries, _ := os.ReadDir(doneDir); len(entries) != 0 {
		t.Errorf("integrity failure should not write a done-marker, got %d", len(entries))
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return ""
	}
	return string(b)
}
