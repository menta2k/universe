package cloudimage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

// writeTempFile writes body to a new file and returns its path.
func writeTempFile(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// decodeInstallScript pulls install.sh out of the rendered Ignition document
// and percent-decodes its data URL.
func decodeInstallScript(t *testing.T, doc string) string {
	t.Helper()
	var ign struct {
		Storage struct {
			Files []struct {
				Path     string `json:"path"`
				Contents struct {
					Source string `json:"source"`
				} `json:"contents"`
			} `json:"files"`
		} `json:"storage"`
	}
	if err := json.Unmarshal([]byte(doc), &ign); err != nil {
		t.Fatalf("parse ignition: %v", err)
	}
	for _, f := range ign.Storage.Files {
		if f.Path == installScriptPath {
			enc := strings.TrimPrefix(f.Contents.Source, "data:,")
			s, err := url.PathUnescape(enc)
			if err != nil {
				t.Fatalf("decode install.sh: %v", err)
			}
			return s
		}
	}
	t.Fatalf("install.sh not found in the document")
	return ""
}

// imageBytes is what the fake curl streams for the image download; its sha256
// is what a happy-path install expects.
const imageBytes = "IMAGEDATA"

func imageSHA() string {
	sum := sha256.Sum256([]byte(imageBytes))
	return hex.EncodeToString(sum[:])
}

func baseInstall() InstallInput {
	return InstallInput{
		Seed:         baseInput(),
		BootURL:      "http://10.0.0.1:8082",
		Token:        "tok0123456789abcdef0123",
		VerifyToken:  "vtok0123456789abcdef0123",
		ImageVersion: "20261211",
		ImageSHA256:  imageSHA(),
		DiskBytes:    8 << 30,
	}
}

func renderInstall(t *testing.T, mut func(*InstallInput)) string {
	t.Helper()
	in := baseInstall()
	if mut != nil {
		mut(&in)
	}
	script, err := RenderInstall(in)
	if err != nil {
		t.Fatalf("RenderInstall: %v", err)
	}
	// The Ignition document carries install.sh as a percent-encoded data URL;
	// run the script itself, not the JSON wrapper.
	return decodeInstallScript(t, script)
}

// installRun is the outcome of running the rendered install.sh with fakes.
type installRun struct {
	err    error
	out    string   // combined stdout+stderr
	log    []string // one line per stubbed command: "name arg arg ..."
	report string   // the body posted to /boot/report (status, reason, ...)
}

func (r installRun) ran(name string) bool {
	for _, l := range r.log {
		if l == name || strings.HasPrefix(l, name+" ") {
			return true
		}
	}
	return false
}

// stub writes an executable that logs its call to $NB_LOG then runs body.
func stub(t *testing.T, dir, name, body string) {
	t.Helper()
	full := "#!/bin/bash\nprintf '%s\\n' \"" + name + " $*\" >>\"$NB_LOG\"\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(full), 0o700); err != nil { // #nosec G306 -- test stub
		t.Fatal(err)
	}
}

func runInstall(t *testing.T, script string, env ...string) installRun {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o750); err != nil {
		t.Fatal(err)
	}
	logf := filepath.Join(dir, "log")
	report := filepath.Join(dir, "report")

	// Disk inspection: STUB_TYPE/STUB_TYPE_RC drive "lsblk -ndo TYPE DEV";
	// STUB_NDISKS drives "lsblk -dno TYPE".
	stub(t, bin, "lsblk", `if [ "$1" = -ndo ]; then printf '%s\n' "${STUB_TYPE:-disk}"; exit "${STUB_TYPE_RC:-0}"; fi
if [ "$1" = -dno ]; then i=0; while [ "$i" -lt "${STUB_NDISKS:-1}" ]; do echo disk; i=$((i+1)); done; fi
if [ "$1" = -nP ]; then printf '%s\n' "${STUB_DATA_ROWS:-TYPE=\"disk\" PTTYPE=\"\" PARTLABEL=\"\" FSTYPE=\"\" LABEL=\"\"}"; exit "${STUB_DATA_ROWS_RC:-0}"; fi`)
	stub(t, bin, "blockdev", `echo "${STUB_SIZE:-21474836480}"`)
	// curl: a report POST (has -X) is captured; any other call is a download
	// and streams the fake image to stdout (unless -o writes a file).
	stub(t, bin, "curl", `is_report=; out=
for a in "$@"; do [ "$a" = -X ] && is_report=1; done
prev=; for a in "$@"; do [ "$prev" = -o ] && out=$a; prev=$a; done
if [ -n "$is_report" ]; then printf '%s\n' "$*" >>"$NB_REPORT"; exit 0; fi
if [ -n "$out" ]; then : >"$out"; exit 0; fi
printf '%s' "`+imageBytes+`"; exit "${STUB_CURL_RC:-0}"`)
	stub(t, bin, "zstd", `cat`)
	stub(t, bin, "dd", `cat >/dev/null; exit "${STUB_DD_RC:-0}"`)
	stub(t, bin, "sgdisk", `exit 0`)
	stub(t, bin, "sfdisk", `exit 0`)
	stub(t, bin, "partprobe", `exit 0`)
	// Data-disk tools (US5): the preflight inspects the disk with wipefs/lsblk,
	// the format step partitions and makes the filesystem, blkid reads its UUID.
	stub(t, bin, "wipefs", `printf '%s' "${STUB_DATA_SIGS:-}"; exit "${STUB_WIPEFS_RC:-0}"`)
	stub(t, bin, "mkfs.ext4", `exit "${STUB_MKFS_RC:-0}"`)
	stub(t, bin, "blkid", `echo "${STUB_UUID:-1111-2222-3333-4444}"`)
	stub(t, bin, "chattr", `exit 0`)
	stub(t, bin, "udevadm", `[ "$1" = info ] && echo "ID_SERIAL=${STUB_DISK_SERIAL:-testserial}"; exit 0`)
	stub(t, bin, "mount", `exit "${STUB_MOUNT_RC:-0}"`)
	// readlink -f: STUB_LINKS="link=target;link2=target2" resolves the listed
	// paths like udev's /dev/disk/by-id links; anything else uses the real tool.
	stub(t, bin, "readlink", `last=; for a in "$@"; do last=$a; done
IFS=';'; for m in ${STUB_LINKS:-}; do [ "${m%%=*}" = "$last" ] && { printf '%s\n' "${m#*=}"; exit 0; }; done
for p in /usr/bin/readlink /bin/readlink; do [ -x "$p" ] && exec "$p" "$@"; done
exit 127`)
	stub(t, bin, "umount", `exit 0`)
	stub(t, bin, "sync", `exit 0`)
	stub(t, bin, "install", `exit "${STUB_INSTALL_RC:-0}"`)
	// sed -i edits target files that the stubbed "install" never created, so
	// no-op it; every other sed (disk_identity parsing) uses the real tool.
	stub(t, bin, "sed", `if [ "$1" = -i ]; then exit 0; fi
for p in /usr/bin/sed /bin/sed; do [ -x "$p" ] && exec "$p" "$@"; done
exit 127`)
	stub(t, bin, "chmod", `exit 0`)
	stub(t, bin, "systemctl", `exit 0`)
	stub(t, bin, "journalctl", `echo "journal tail"`)

	cmd := exec.Command("bash", filepath.Join(dir, "install.sh")) // #nosec G204 -- test harness
	if err := os.WriteFile(filepath.Join(dir, "install.sh"), []byte(script), 0o700); err != nil { // #nosec G306
		t.Fatal(err)
	}
	cmd.Env = append(os.Environ(),
		"PATH="+bin+":/usr/bin:/bin",
		"NB_LOG="+logf, "NB_REPORT="+report)
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	logBytes, _ := os.ReadFile(logf)    // #nosec G304
	repBytes, _ := os.ReadFile(report)  // #nosec G304
	var lines []string
	for _, l := range strings.Split(strings.TrimRight(string(logBytes), "\n"), "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return installRun{err: err, out: string(out), log: lines, report: string(repBytes)}
}

func TestInstallSyntax(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	script := renderInstall(t, nil)
	cmd := exec.Command("bash", "-n") // #nosec G204
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
}

func TestInstallHappyPath(t *testing.T) {
	r := runInstall(t, renderInstall(t, nil))
	if r.err != nil {
		t.Fatalf("install failed: %v\n%s\nlog: %v", r.err, r.out, r.log)
	}
	if !strings.Contains(r.report, "status=ok") {
		t.Errorf("report = %q, want status=ok", r.report)
	}
	// Writes happened only after the checks, and only on the named disk.
	wantOrder := []string{"lsblk", "blockdev", "dd", "mount", "systemctl", "curl"}
	assertOrder(t, r.log, wantOrder)
	if !r.ran("systemctl") {
		t.Error("units were never enabled")
	}
	// The report (status=ok) and the reboot are the final actions.
	if last := r.log[len(r.log)-1]; !strings.HasPrefix(last, "systemctl reboot") {
		t.Errorf("last action = %q, want systemctl reboot", last)
	}
	assertOnlyDisk(t, r.log, "/dev/sda")
}

func TestInstallFailures(t *testing.T) {
	cases := []struct {
		name    string
		mut     func(*InstallInput)
		env     []string
		reason  string
		noWrite bool // no disk write (dd/mount) must have happened
	}{
		{name: "missing", env: []string{"STUB_TYPE_RC=1"}, reason: "install_disk_missing", noWrite: true},
		{name: "not a disk", env: []string{"STUB_TYPE=part"}, reason: "install_disk_missing", noWrite: true},
		{name: "too small", env: []string{"STUB_SIZE=1024"}, reason: "install_disk_too_small", noWrite: true},
		{name: "ambiguous", env: []string{"STUB_NDISKS=2"}, reason: "install_disk_ambiguous", noWrite: true},
		{name: "write failed", env: []string{"STUB_DD_RC=1"}, reason: "image_write_failed"},
		{name: "hash mismatch", mut: func(in *InstallInput) { in.ImageSHA256 = strings.Repeat("0", 64) }, reason: "image_hash_mismatch"},
		{name: "mount failed", env: []string{"STUB_MOUNT_RC=1"}, reason: "target_mount_failed"},
		{name: "settings failed", env: []string{"STUB_INSTALL_RC=1"}, reason: "settings_failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := runInstall(t, renderInstall(t, c.mut), c.env...)
			if r.err == nil {
				t.Fatalf("expected failure, got success\n%s", r.out)
			}
			if !strings.Contains(r.report, "status=failed") || !strings.Contains(r.report, "reason="+c.reason) {
				t.Errorf("report = %q, want reason=%s", r.report, c.reason)
			}
			// A failed install is never restarted (contracts §4).
			for _, l := range r.log {
				if strings.HasPrefix(l, "systemctl reboot") {
					t.Error("the machine was rebooted after a failure")
				}
			}
			if c.noWrite && (r.ran("dd") || r.ran("mount")) {
				t.Errorf("a disk was written before all checks passed: %v", r.log)
			}
		})
	}
}

// A by-id disk is never ambiguous, even with several disks present.
func TestInstallByIDNotAmbiguous(t *testing.T) {
	mut := func(in *InstallInput) { in.Seed.Profile.InstallDisk = "/dev/disk/by-id/scsi-xyz" }
	r := runInstall(t, renderInstall(t, mut), "STUB_NDISKS=3")
	if r.err != nil {
		t.Fatalf("by-id disk with 3 disks should install: %v\n%s", r.err, r.out)
	}
	if !strings.Contains(r.report, "status=ok") {
		t.Errorf("report = %q, want status=ok", r.report)
	}
	assertOnlyDisk(t, r.log, "/dev/disk/by-id/scsi-xyz")
}

// A by-id path that ends in a digit (Proxmox: …drive-scsi0) is resolved to the
// kernel's name, so the root partition is /dev/sda1, not "…drive-scsi0p1".
func TestInstallByIDEndingInDigit(t *testing.T) {
	const disk = "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_drive-scsi0"
	mut := func(in *InstallInput) { in.Seed.Profile.InstallDisk = disk }
	r := runInstall(t, renderInstall(t, mut), "STUB_NDISKS=2", "STUB_LINKS="+disk+"=/dev/sda")
	if r.err != nil || !strings.Contains(r.report, "status=ok") {
		t.Fatalf("install failed: %v, report %q\n%s", r.err, r.report, r.out)
	}
	mounted := false
	for _, l := range r.log {
		if strings.HasPrefix(l, "mount /dev/sda1 ") {
			mounted = true
		}
		if strings.Contains(l, "drive-scsi0p1") {
			t.Errorf("partition name built from the link: %q", l)
		}
	}
	if !mounted {
		t.Errorf("root partition /dev/sda1 not mounted; log:\n%s", strings.Join(r.log, "\n"))
	}
}

// dataInstall renders an install with the data disk enabled; dataDisk is the
// machine's data-disk path (a real file so the preflight's [ -e ] passes),
// wipe sets the one-shot wipe flag.
func dataInstall(t *testing.T, dataDisk string, wipe bool, mut func(*InstallInput)) string {
	t.Helper()
	return renderInstall(t, func(in *InstallInput) {
		in.Seed.Profile.DataDiskEnabled = true
		in.Seed.Profile.DataFS = biz.DataFSExt4
		in.Seed.Machine.DataDisk = dataDisk
		in.DataWipe = wipe
		if mut != nil {
			mut(in)
		}
	})
}

// A kept netbootd data disk and a blank one pass the preflight; a foreign one
// is refused unless this session wipes. The data disk is never written before
// the image is on the install disk.
func TestInstallDataDiskPreflight(t *testing.T) {
	disk := writeTempFile(t, "data", "x")
	const (
		kept  = `TYPE="disk" PTTYPE="gpt" FSTYPE="" LABEL=""` + "\n" + `TYPE="part" PARTLABEL="nb-data" FSTYPE="ext4" LABEL="nb-data"`
		foreign = `TYPE="disk" PTTYPE="dos" FSTYPE="" LABEL=""` + "\n" + `TYPE="part" PARTLABEL="other" FSTYPE="xfs" LABEL="stuff"`
		blank = `TYPE="disk" PTTYPE="" PARTLABEL="" FSTYPE="" LABEL=""`
	)
	// Cases that pass the preflight: the install continues and only then fails
	// at the (stubbed) image download, proving the preflight allowed the disk
	// and nothing touched the data disk.
	for _, c := range []struct {
		name string
		rows string
		wipe bool
	}{
		{"blank", blank, false},
		{"kept", kept, false},
		{"foreign with wipe", foreign, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runInstall(t, dataInstall(t, disk, c.wipe, nil),
				"STUB_DATA_ROWS="+c.rows, "STUB_CURL_RC=1")
			if !strings.Contains(r.report, "reason=image_write_failed") {
				t.Fatalf("expected to pass preflight and fail the download; report = %q", r.report)
			}
			assertDataDiskUntouched(t, r)
		})
	}

	// Cases the preflight refuses, before any disk is written.
	for _, c := range []struct {
		name, rows, reason string
		wipe               bool
		mut                func(*InstallInput)
		env                []string
	}{
		{name: "foreign", rows: foreign, reason: "data_disk_foreign"},
		{name: "probe error", rows: blank, reason: "data_disk_probe_failed", env: []string{"STUB_WIPEFS_RC=1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := append([]string{"STUB_DATA_ROWS=" + c.rows}, c.env...)
			r := runInstall(t, dataInstall(t, disk, c.wipe, c.mut), env...)
			if !strings.Contains(r.report, "reason="+c.reason) {
				t.Errorf("report = %q, want reason=%s", r.report, c.reason)
			}
			if r.ran("curl -fsSL") {
				t.Error("image was fetched despite a preflight failure")
			}
			assertDataDiskUntouched(t, r)
		})
	}

	t.Run("missing", func(t *testing.T) {
		r := runInstall(t, dataInstall(t, filepath.Join(t.TempDir(), "absent"), false, nil))
		if !strings.Contains(r.report, "reason=data_disk_missing") {
			t.Errorf("report = %q, want data_disk_missing", r.report)
		}
	})

	t.Run("same as install disk", func(t *testing.T) {
		r := runInstall(t, dataInstall(t, disk, false, func(in *InstallInput) {
			in.Seed.Profile.InstallDisk = disk
		}))
		if !strings.Contains(r.report, "reason=data_disk_same_as_install") {
			t.Errorf("report = %q, want data_disk_same_as_install", r.report)
		}
	})
}

// A failed image download with the wipe flag set must leave the data disk
// untouched: the format step is after the image write, which never happened.
func TestInstallDataDiskUntouchedOnDownloadFailure(t *testing.T) {
	disk := writeTempFile(t, "data", "x")
	r := runInstall(t, dataInstall(t, disk, true, nil), "STUB_DD_RC=1")
	if !strings.Contains(r.report, "reason=image_write_failed") {
		t.Fatalf("report = %q, want image_write_failed", r.report)
	}
	assertDataDiskUntouched(t, r)
}

// assertDataDiskUntouched fails if the data disk was partitioned or formatted.
func assertDataDiskUntouched(t *testing.T, r installRun) {
	t.Helper()
	if r.ran("mkfs.ext4") {
		t.Errorf("data disk was formatted: %v", r.log)
	}
	for _, l := range r.log {
		if strings.HasPrefix(l, "sgdisk --zap-all") || strings.HasPrefix(l, "sgdisk -n") {
			t.Errorf("data disk was partitioned: %q", l)
		}
	}
}

func assertOrder(t *testing.T, log, want []string) {
	t.Helper()
	i := 0
	for _, l := range log {
		if i < len(want) && strings.HasPrefix(l, want[i]+" ") || (i < len(want) && l == want[i]) {
			i++
		}
	}
	if i < len(want) {
		t.Errorf("steps out of order; reached %q of %v\nlog: %v", want[i], want, log)
	}
}

// _ keeps imports tidy if a helper is removed during iteration.

// assertOnlyDisk checks that every dd/mount/sgdisk/blockdev that names a /dev
// path names only disk (or a partition of it).
func assertOnlyDisk(t *testing.T, log []string, disk string) {
	t.Helper()
	for _, l := range log {
		for _, tok := range strings.Fields(l) {
			if strings.HasPrefix(tok, "/dev/") && tok != disk && !strings.HasPrefix(tok, disk) {
				t.Errorf("touched an unexpected disk %q in %q", tok, l)
			}
		}
	}
}


// TestRenderInstallValidation exercises each guard in InstallInput.validate.
func TestRenderInstallValidation(t *testing.T) {
	cases := map[string]func(*InstallInput){
		"bad boot url":    func(in *InstallInput) { in.BootURL = "ftp://x" },
		"bad verify url":  func(in *InstallInput) { in.VerifyURL = "notaurl" },
		"bad token":       func(in *InstallInput) { in.Token = "short" },
		"bad verifytoken": func(in *InstallInput) { in.VerifyToken = "short" },
		"bad version":     func(in *InstallInput) { in.ImageVersion = "nope" },
		"bad image sha":   func(in *InstallInput) { in.ImageSHA256 = "zz" },
		"support no sha":  func(in *InstallInput) { in.SupportID = "abc123def456"; in.SupportSHA256 = "" },
		"zero disk bytes": func(in *InstallInput) { in.DiskBytes = 0 },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			in := baseInstall()
			mut(&in)
			if _, err := RenderInstall(in); err == nil {
				t.Errorf("%s: expected an error", name)
			}
		})
	}
}

// A verify URL on a production base and a support set both render.
func TestRenderInstallVerifyURLAndSupport(t *testing.T) {
	in := baseInstall()
	in.VerifyURL = "http://10.9.0.1:8082"
	in.SupportID = "abc123def456"
	in.SupportSHA256 = strings.Repeat("a", 64)
	doc, err := RenderInstall(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(doc, "10.9.0.1") {
		t.Error("verify URL base not used")
	}
	script := decodeInstallScript(t, doc)
	if !strings.Contains(script, "/boot/cloud-image/support/abc123def456.tar") {
		t.Error("support URL not rendered")
	}
}

// Guest agent and an empty install disk take their render branches.
func TestRenderInstallOptionalBranches(t *testing.T) {
	in := baseInstall()
	in.Seed.Profile.GuestAgent = true
	in.Seed.Profile.InstallDisk = ""
	doc, err := RenderInstall(in)
	if err != nil {
		t.Fatal(err)
	}
	script := decodeInstallScript(t, doc)
	if !strings.Contains(doc, "qemu-guest-agent.service") {
		t.Error("guest agent unit not enabled")
	}
	if !strings.Contains(script, "DISK='/dev/sda'") {
		t.Errorf("empty install disk should default to /dev/sda")
	}
}
