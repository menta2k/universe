package ignition

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/shellkit"
)

// preflightBlock renders install.sh for a data-disk profile and returns the
// preflight section between its BEGIN/END markers.
func preflightBlock(t *testing.T, fs string, wipe bool) string {
	t.Helper()
	in := dataDiskInput(wipe)
	in.Profile.DataFS = biz.DataFS(fs)
	_, install, _ := renderBoth(t, in)
	script, _ := install.file(t, installScriptPath)
	start, end := strings.Index(script, "# BEGIN preflight"), strings.Index(script, "# END preflight")
	if start < 0 || end < start {
		t.Fatal("install.sh has no preflight block")
	}
	if i := strings.Index(script, "preflight_data_disk\n"); i < 0 || i > strings.Index(script, "flatcar-install -d") {
		t.Fatal("preflight does not run before flatcar-install")
	}
	return script[start:end]
}

type preflightCase struct {
	name    string
	missing bool   // data disk path absent
	same    bool   // data disk is the install disk
	wipe    bool   // session consumed the wipe flag
	fs      string // profile data_fs
	sigs    string // wipefs -n output
	sigsRC  string // wipefs exit status ("" = 0)
	lsblkRC string // lsblk exit status ("" = 0)
	lsblk   string // lsblk -nP output
	reason  string // expected reason ("" = continue)
	found   string // substring expected in found
}

func TestPreflightDataDisk(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	const gpt = `TYPE="disk" PTTYPE="gpt" PARTLABEL="" FSTYPE="" LABEL=""`
	ours := gpt + "\n" + `TYPE="part" PTTYPE="gpt" PARTLABEL="nb-data" FSTYPE="ext4" LABEL="nb-data"`
	cases := []preflightCase{
		{name: "missing", missing: true, reason: "data_disk_missing"},
		{name: "same as install", same: true, reason: "data_disk_same_as_install"},
		{name: "blank", lsblk: `TYPE="disk" PTTYPE="" PARTLABEL="" FSTYPE="" LABEL=""`},
		{name: "netbootd layout", sigs: "gpt\nPMBR", lsblk: ours},
		{name: "xfs backup", sigs: "xfs", lsblk: `TYPE="disk" PTTYPE="" PARTLABEL="" FSTYPE="xfs" LABEL="backup"`,
			reason: "data_disk_foreign", found: "xfs label=backup"},
		{name: "three partitions", sigs: "gpt", lsblk: gpt + "\n" +
			`TYPE="part" PTTYPE="gpt" PARTLABEL="a" FSTYPE="ext4" LABEL="a"` + "\n" +
			`TYPE="part" PTTYPE="gpt" PARTLABEL="b" FSTYPE="" LABEL=""` + "\n" +
			`TYPE="part" PTTYPE="gpt" PARTLABEL="c" FSTYPE="" LABEL=""`,
			reason: "data_disk_foreign", found: "gpt partition table 3 parts"},
		{name: "wrong fs with our label", fs: "xfs", sigs: "gpt", lsblk: ours, reason: "data_disk_foreign", found: "ext4 label=nb-data"},
		{name: "foreign but wipe", wipe: true, sigs: "xfs", lsblk: `TYPE="disk" PTTYPE="" PARTLABEL="" FSTYPE="xfs" LABEL="backup"`},
		// M1: a probe that fails must not read as "blank".
		{name: "wipefs fails", sigsRC: "1", lsblk: `TYPE="disk" PTTYPE="" PARTLABEL="" FSTYPE="" LABEL=""`,
			reason: "data_disk_probe_failed", found: "wipefs"},
		{name: "lsblk fails", lsblkRC: "32", reason: "data_disk_probe_failed", found: "lsblk"},
		{name: "lsblk empty", reason: "data_disk_not_a_disk"},
		{name: "probe fails even with wipe", wipe: true, sigsRC: "1", reason: "data_disk_probe_failed"},
		{name: "partition path", lsblk: `TYPE="part" PTTYPE="gpt" PARTLABEL="" FSTYPE="" LABEL=""`,
			reason: "data_disk_not_a_disk", found: "part"},
		{name: "hostile label", sigs: "ext4", lsblk: `TYPE="disk" PTTYPE="" PARTLABEL="" FSTYPE="ext4" LABEL="a;b$(reboot)|c"`,
			reason: "data_disk_foreign", found: "ext4 label=a_b__reboot__c"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { runPreflight(t, c) })
	}
}

func runPreflight(t *testing.T, c preflightCase) {
	t.Helper()
	fs := c.fs
	if fs == "" {
		fs = "ext4"
	}
	dir := t.TempDir()
	stubs := filepath.Join(dir, "bin")
	if err := os.Mkdir(stubs, 0o750); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "curl.log")
	// Like util-linux: -o is --offset (so "-o TYPE" is an error); the output
	// columns option is -O. Only the exact probe invocation is accepted.
	writeStub(t, stubs, "wipefs", `[ "$1 $2 $3 $4" = "-n --noheadings -O TYPE" ] && [ -n "$5" ] ||
	{ echo "wipefs: unexpected arguments: $*" >&2; exit 1; }
printf '%s' "$STUB_WIPEFS"; exit "${STUB_WIPEFS_RC:-0}"`)
	writeStub(t, stubs, "lsblk", `[ -n "$STUB_LSBLK" ] && printf '%s\n' "$STUB_LSBLK"; exit "${STUB_LSBLK_RC:-0}"`)
	writeStub(t, stubs, "curl", `printf '%s\n' "$@" > "$CURL_LOG"`)
	install := filepath.Join(dir, "os-disk")
	data := filepath.Join(dir, "data-disk")
	for _, f := range []string{install, data} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	switch {
	case c.missing:
		data = filepath.Join(dir, "absent")
	case c.same:
		data = install
	}
	harness := "set -euo pipefail\nREPORT_URL=http://boot/report/x\nDISK=" + shellkit.Quote(install) + "\n" +
		preflightBlock(t, fs, c.wipe) + "\nDATA_DISK=" + shellkit.Quote(data) + "\npreflight_data_disk\necho CONTINUE\n"
	cmd := exec.Command("bash", "-c", harness) // #nosec G204 -- test harness
	cmd.Env = append(os.Environ(), "PATH="+stubs+":"+os.Getenv("PATH"),
		"STUB_WIPEFS="+c.sigs, "STUB_LSBLK="+c.lsblk, "CURL_LOG="+log,
		"STUB_WIPEFS_RC="+c.sigsRC, "STUB_LSBLK_RC="+c.lsblkRC)
	out, err := cmd.CombinedOutput()
	posted, _ := os.ReadFile(log) // #nosec G304 -- test temp file
	if c.reason == "" {
		if err != nil || !strings.Contains(string(out), "CONTINUE") || len(posted) > 0 {
			t.Fatalf("expected continue: err=%v out=%s posted=%s", err, out, posted)
		}
		return
	}
	if err == nil || strings.Contains(string(out), "CONTINUE") {
		t.Fatalf("expected failure: out=%s", out)
	}
	p := string(posted)
	if !strings.Contains(p, "status=failed") || !strings.Contains(p, "reason="+c.reason) ||
		!strings.Contains(p, "found=") || !strings.Contains(p, c.found) {
		t.Errorf("report = %q, want reason=%s found~%q", p, c.reason, c.found)
	}
	if strings.ContainsAny(p[strings.Index(p, "found="):], ";$|()") {
		t.Errorf("found not sanitised: %q", p)
	}
}

func writeStub(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/bash\n"+body+"\n"), 0o700); err != nil { // #nosec G306 -- executable stub
		t.Fatal(err)
	}
}

// L6: compose_available retries while systemd-sysext is still merging; the
// pipeline's status must come from docker, not from head.
func TestVerifyComposeRetries(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	_, _, target := renderBoth(t, composeInput())
	script, _ := target.file(t, verifyScriptPath)
	start := strings.Index(script, "# compose_available (003)")
	end := strings.Index(script[start:], "\nfi\n")
	if start < 0 || end < 0 {
		t.Fatal("verify.sh has no compose_available block")
	}
	block := script[start : start+end+4]
	for _, c := range []struct {
		fails int
		want  string
	}{{0, "compose_available true version=5.8.1"}, {3, "compose_available true version=5.8.1"},
		{20, "compose_available false error=unknown command"}} {
		dir := t.TempDir()
		writeStub(t, dir, "sleep", "exit 0")
		writeStub(t, dir, "docker", `n=$(cat "$CNT" 2>/dev/null || echo 0); echo $((n+1)) > "$CNT"
if [ "$n" -lt "$FAILS" ]; then echo "unknown command: compose"; echo more; exit 1; fi
echo v5.8.1`)
		harness := "set -u\nCOMPOSE_VERSION=5.8.1\nadd() { echo \"$*\"; }\n" + block
		cmd := exec.Command("bash", "-c", harness) // #nosec G204 -- test harness
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"),
			"CNT="+filepath.Join(dir, "count"), "FAILS="+strconv.Itoa(c.fails))
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), c.want) {
			t.Errorf("fails=%d: err=%v out=%q, want %q", c.fails, err, out, c.want)
		}
	}
}
