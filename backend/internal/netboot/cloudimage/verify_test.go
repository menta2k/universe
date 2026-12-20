package cloudimage

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

// renderVerify renders verify.sh and fills in the root-disk identity the way
// install.sh would (install.sh substitutes __ROOT_DISK_ID__ before staging).
func renderVerify(t *testing.T, diskID string, mut func(*InstallInput)) string {
	t.Helper()
	in := baseInstall()
	in.Seed.Machine.Name = "ci-host"
	if mut != nil {
		mut(&in)
	}
	s, err := execScript("verify.sh.tmpl", in.verifyVars())
	if err != nil {
		t.Fatalf("render verify.sh: %v", err)
	}
	return strings.ReplaceAll(s, "__ROOT_DISK_ID__", diskID)
}

type verifyRun struct {
	err    error
	out    string
	log    []string
	report string // the JSON body posted to the verify URL
}

func (r verifyRun) ran(name string) bool {
	for _, l := range r.log {
		if l == name || strings.HasPrefix(l, name+" ") {
			return true
		}
	}
	return false
}

// checks parses the posted report into name -> ok.
func (r verifyRun) checks(t *testing.T) map[string]bool {
	t.Helper()
	var body struct {
		Checks []struct {
			Name string `json:"name"`
			OK   bool   `json:"ok"`
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(r.report), &body); err != nil {
		t.Fatalf("report is not valid JSON: %v\n%s", err, r.report)
	}
	m := map[string]bool{}
	for _, c := range body.Checks {
		m[c.Name] = c.OK
	}
	return m
}

func runVerify(t *testing.T, script string, env ...string) verifyRun {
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

	// Each tool is driven by an env var so a test can flip one check.
	stub(t, bin, "ss", `[ -n "${STUB_SSH-x}" ] && echo "LISTEN 0 128 *:22 *:*"; exit 0`)
	// systemctl is-active --quiet SVC: inactive when SVC is listed in STUB_INACTIVE.
	stub(t, bin, "systemctl", `if [ "$1" = is-active ]; then
	for s in $STUB_INACTIVE; do [ "$3" = "$s" ] && exit 1; done
	exit 0
fi
exit 0`)
	stub(t, bin, "nft", `exit "${STUB_NFT_RC:-0}"`)
	// findmnt -no SOURCE PATH: root resolves to the root fs source; any other
	// path is the data mount (fails when no data source is configured).
	stub(t, bin, "findmnt", `path=${@: -1}
if [ "$path" = / ]; then echo "${STUB_FINDMNT_ROOT:-/dev/sda1}"; exit 0; fi
[ -n "${STUB_FINDMNT_DATA-}" ] && { echo "$STUB_FINDMNT_DATA"; exit 0; }
exit 1`)
	// lsblk -no LABEL SRC / -no PKNAME SRC: the data source maps to its label
	// and parent disk, everything else to root's parent.
	stub(t, bin, "lsblk", `if [ "$2" = LABEL ]; then echo "${STUB_LABEL:-}"; exit 0; fi
if [ "$2" = PKNAME ]; then
	if [ "$3" = "${STUB_FINDMNT_DATA:-__none__}" ]; then echo "${STUB_PK_DATA:-sdb}"; else echo "${STUB_PK_ROOT:-sda}"; fi
	exit 0
fi
echo sda`)
	stub(t, bin, "udevadm", `[ "$1" = info ] && echo "ID_SERIAL=${STUB_DISK_SERIAL:-testserial}"; exit 0`)
	stub(t, bin, "hostname", `echo "${STUB_HOSTNAME:-ci-host}"`)
	stub(t, bin, "cloud-init", `echo "status: ${STUB_CI_STATUS:-done}"`)
	// dpkg-query: a package is installed unless it is listed in STUB_MISSING.
	stub(t, bin, "dpkg-query", `pkg=${@: -1}
for m in $STUB_MISSING; do [ "$pkg" = "$m" ] && exit 1; done
echo "install ok installed"`)
	// cat: the commands result comes from STUB_CMD_RESULT; other files are real.
	stub(t, bin, "cat", `case "$1" in
*/commands-result) printf '%s\n' "${STUB_CMD_RESULT:-ok}";;
*) exec /bin/cat "$@";;
esac`)
	stub(t, bin, "ip", `echo "${STUB_IP_OUT:-}"`)
	stub(t, bin, "mkdir", `exit 0`)
	stub(t, bin, "touch", `exit 0`)
	stub(t, bin, "rm", `exit 0`)
	// curl captures the posted body; STUB_CURL_RC can make delivery fail.
	stub(t, bin, "curl", `prev=; body=
for a in "$@"; do [ "$prev" = --data-binary ] && body=$a; prev=$a; done
printf '%s' "$body" >>"$NB_REPORT"
exit "${STUB_CURL_RC:-0}"`)

	if err := os.WriteFile(filepath.Join(dir, "verify.sh"), []byte(script), 0o700); err != nil { // #nosec G306
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(dir, "verify.sh")) // #nosec G204
	cmd.Env = append(os.Environ(),
		"PATH="+bin+":/usr/bin:/bin",
		"NB_LOG="+logf, "NB_REPORT="+report,
		"NETBOOTD_VERIFY_URL=http://10.0.0.1:8082/boot/verify/vtok0123456789abcdef0123")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	logBytes, _ := os.ReadFile(logf)   // #nosec G304
	repBytes, _ := os.ReadFile(report) // #nosec G304
	var lines []string
	for _, l := range strings.Split(strings.TrimRight(string(logBytes), "\n"), "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return verifyRun{err: err, out: string(out), log: lines, report: string(repBytes)}
}

func TestVerifySyntax(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	cmd := exec.Command("bash", "-n") // #nosec G204
	cmd.Stdin = strings.NewReader(renderVerify(t, "serial:testserial", nil))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
}

func TestVerifyHappyPath(t *testing.T) {
	noProd := func(in *InstallInput) { in.Seed.Machine.InstallNetwork = biz.InstallNetwork{} }
	r := runVerify(t, renderVerify(t, "serial:testserial", noProd))
	if r.err != nil {
		t.Fatalf("verify failed: %v\n%s", r.err, r.out)
	}
	got := r.checks(t)
	for _, name := range []string{"ssh_listening", "firewall_active", "networkd_active", "root_disk", "hostname", "cloud_init_done"} {
		if !got[name] {
			t.Errorf("check %q = false, want true (checks: %v)", name, got)
		}
	}
	// No production address on this machine, so no prod_address check.
	if _, ok := got["prod_address"]; ok {
		t.Error("prod_address reported without a production network")
	}
}

func TestVerifyEachCheckFails(t *testing.T) {
	cases := []struct {
		name  string
		env   []string
		check string
	}{
		{"ssh down", []string{"STUB_SSH="}, "ssh_listening"},
		{"firewall inactive", []string{"STUB_INACTIVE=nftables"}, "firewall_active"},
		{"firewall table missing", []string{"STUB_NFT_RC=1"}, "firewall_active"},
		{"networkd inactive", []string{"STUB_INACTIVE=systemd-networkd"}, "networkd_active"},
		{"wrong disk", []string{"STUB_DISK_SERIAL=other"}, "root_disk"},
		{"wrong hostname", []string{"STUB_HOSTNAME=other"}, "hostname"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := runVerify(t, renderVerify(t, "serial:testserial", nil), c.env...)
			got := r.checks(t)
			if got[c.check] {
				t.Errorf("check %q = true, want false (checks: %v)", c.check, got)
			}
		})
	}
}

// cloud-init warnings (status: degraded) are recoverable and must not fail
// verification.
func TestVerifyCloudInitWarningsPass(t *testing.T) {
	r := runVerify(t, renderVerify(t, "serial:testserial", nil), "STUB_CI_STATUS=degraded")
	if !r.checks(t)["cloud_init_done"] {
		t.Error("cloud_init_done should pass on a degraded (warnings) status")
	}
	// A genuine error status does fail it.
	r = runVerify(t, renderVerify(t, "serial:testserial", nil), "STUB_CI_STATUS=error")
	if r.checks(t)["cloud_init_done"] {
		t.Error("cloud_init_done should fail on an error status")
	}
}

func TestVerifyProdAddress(t *testing.T) {
	mut := func(in *InstallInput) {
		in.Seed.Machine.InstallNetwork.Address = "10.0.0.10/24"
		in.Seed.Machine.InstallNetwork.Gateway = "10.0.0.1"
	}
	script := renderVerify(t, "serial:testserial", mut)
	// The address and default route are present.
	ok := runVerify(t, script, "STUB_IP_OUT=inet 10.0.0.10/24 scope global ; default via 10.0.0.1 dev eth0")
	if !ok.checks(t)["prod_address"] {
		t.Errorf("prod_address should pass when the address and route match: %v", ok.checks(t))
	}
	// Missing address fails it.
	bad := runVerify(t, script, "STUB_IP_OUT=inet 192.168.1.5/24")
	if bad.checks(t)["prod_address"] {
		t.Error("prod_address should fail when the address is absent")
	}
}

// With a data disk, verify.sh reports data_disk_mounted: true when the nb-data
// filesystem is mounted at its folder on a different disk than the root.
func TestVerifyDataDiskMounted(t *testing.T) {
	withData := func(in *InstallInput) {
		in.Seed.Machine.InstallNetwork = biz.InstallNetwork{}
		in.Seed.Profile.DataDiskEnabled = true
		in.Seed.Profile.DataFS = biz.DataFSExt4
		in.Seed.Machine.DataDisk = "/dev/disk/by-id/scsi-data"
	}
	script := renderVerify(t, "serial:testserial", withData)
	// findmnt returns /dev/sdb1 for the data mount and /dev/sda1 for root; lsblk
	// maps the data source to label nb-data and a parent disk unlike root's.
	ok := runVerify(t, script,
		"STUB_FINDMNT_DATA=/dev/sdb1", "STUB_LABEL=nb-data", "STUB_PK_DATA=sdb", "STUB_PK_ROOT=sda")
	if !ok.checks(t)["data_disk_mounted"] {
		t.Errorf("data_disk_mounted should pass: %v", ok.checks(t))
	}
	// Same parent disk as root (not actually a second disk) fails it.
	bad := runVerify(t, script,
		"STUB_FINDMNT_DATA=/dev/sda2", "STUB_LABEL=nb-data", "STUB_PK_DATA=sda", "STUB_PK_ROOT=sda")
	if bad.checks(t)["data_disk_mounted"] {
		t.Error("data_disk_mounted should fail when the data source shares root's disk")
	}
}

// US6: the packages check is true when every requested package is installed
// and false (naming the missing ones) otherwise.
func TestVerifyPackages(t *testing.T) {
	withPkgs := func(in *InstallInput) {
		in.Seed.Machine.InstallNetwork = biz.InstallNetwork{}
		in.Seed.Profile.Packages = []string{"htop", "jq"}
	}
	script := renderVerify(t, "serial:testserial", withPkgs)
	if !runVerify(t, script).checks(t)["packages"] {
		t.Error("packages should pass when all are installed")
	}
	bad := runVerify(t, script, "STUB_MISSING=jq")
	if bad.checks(t)["packages"] {
		t.Error("packages should fail when one is missing")
	}
	if !strings.Contains(bad.report, "missing=jq") {
		t.Errorf("report should name the missing package: %s", bad.report)
	}
}

// US6: the commands check mirrors commands.sh's result and names the command
// that stopped the run.
func TestVerifyCommands(t *testing.T) {
	withCmds := func(in *InstallInput) {
		in.Seed.Machine.InstallNetwork = biz.InstallNetwork{}
		in.Seed.Profile.LateCommands = []string{"echo one", "false"}
	}
	script := renderVerify(t, "serial:testserial", withCmds)
	if !runVerify(t, script, "STUB_CMD_RESULT=ok").checks(t)["commands"] {
		t.Error("commands should pass when the result is ok")
	}
	bad := runVerify(t, script, "STUB_CMD_RESULT=failed at 2")
	if bad.checks(t)["commands"] {
		t.Error("commands should fail when a command failed")
	}
	if !strings.Contains(bad.report, "failed at 2") {
		t.Errorf("report should name the failing command number: %s", bad.report)
	}
}

// The one-time token file and the script are removed only after the report is
// delivered; a failed delivery leaves them for the next boot.
func TestVerifyTokenRemovedOnlyAfterDelivery(t *testing.T) {
	ok := runVerify(t, renderVerify(t, "serial:testserial", nil))
	if ok.err != nil {
		t.Fatalf("verify failed: %v\n%s", ok.err, ok.out)
	}
	if !ok.ran("rm") {
		t.Error("token/script not removed after a successful report")
	}
	fail := runVerify(t, renderVerify(t, "serial:testserial", nil), "STUB_CURL_RC=1")
	if fail.err == nil {
		t.Error("verify should exit non-zero when delivery fails")
	}
	if fail.ran("rm") {
		t.Error("token/script removed despite a failed report")
	}
}

// The report stays valid JSON even when a value carries quotes, backslashes
// and control characters.
func TestVerifyReportJSONWithOddCharacters(t *testing.T) {
	mut := func(in *InstallInput) { in.Seed.Machine.Name = "he\"llo\\\tworld" }
	r := runVerify(t, renderVerify(t, "serial:testserial", mut))
	got := r.checks(t) // fails the test if the body is not valid JSON
	if _, ok := got["hostname"]; !ok {
		t.Errorf("hostname check missing from report: %v", got)
	}
	// add() strips quotes, backslashes and control characters from details, so
	// a raw tab never reaches the JSON body.
	if strings.Contains(r.report, "\t") {
		t.Errorf("report carries an unsanitized control character: %q", r.report)
	}
}
