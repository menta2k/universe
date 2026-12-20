package netboot_test

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/bootsrv"
)

var updateBaseline = flag.Bool("update-baseline", false, "rewrite the baseline documents (only on code whose output is the reference)")

const (
	baselineMAC     = "52:54:00:aa:bb:cc"
	baselineToken   = "install-token-AAAAAAAAAAAAAAAA"
	baselineVerify  = "verify-token-BBBBBBBBBBBBBBBBB"
	baselineVersion = "4757.2.5"
	baselinePin     = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	baselineKey     = "ssh-ed25519 AAAAC3Nza test@host"
	baselineOSDisk  = "/dev/disk/by-id/virtio-OS0"
	baselineData    = "/dev/disk/by-id/virtio-DATA0"
)

// The fakes embed the interface, so a call the test does not expect panics.
type baselineBoot struct {
	bootsrv.BootUsecase
	dec *biz.BootDecision
}

func (b baselineBoot) BootInfo(context.Context, string) (*biz.BootDecision, error) { return b.dec, nil }
func (b baselineBoot) BootInfoBySession(context.Context, string) (*biz.BootDecision, error) {
	return b.dec, nil
}
func (baselineBoot) MarkInstallStarted(context.Context, string) error { return nil }

// baselineTokens hands out fixed tokens and remembers the install payload.
type baselineTokens struct {
	bootsrv.Tokens
	payload bootsrv.SeedPayload
}

func (b *baselineTokens) Issue(_ context.Context, p bootsrv.SeedPayload) (string, error) {
	b.payload = p
	return baselineToken, nil
}
func (*baselineTokens) IssueTTL(context.Context, bootsrv.SeedPayload, time.Duration) (string, error) {
	return baselineVerify, nil
}
func (b *baselineTokens) Resolve(context.Context, string) (*bootsrv.SeedPayload, error) {
	p := b.payload
	return &p, nil
}
func (*baselineTokens) Extend(context.Context, string, time.Duration) error { return nil }
func (b *baselineTokens) Update(_ context.Context, _ string, p bootsrv.SeedPayload) error {
	b.payload = p
	return nil
}

// baselineCloud is never exercised (baseline covers only flatcar and ubuntu).
type baselineCloud struct{}

func (baselineCloud) ReadyCloudImages(context.Context, string) ([]string, error) {
	return nil, biz.ErrEntityNotFound
}
func (baselineCloud) GetCloudImage(context.Context, string, string) (*biz.CloudImage, error) {
	return nil, biz.ErrEntityNotFound
}
func (baselineCloud) NewestSupportSet(context.Context) (*biz.Artifact, error) {
	return nil, biz.ErrEntityNotFound
}

type baselineArtifacts struct{ bootsrv.ArtifactSource }

func (baselineArtifacts) ListFlatcarVersions(context.Context, string) ([]string, error) {
	return []string{baselineVersion}, nil
}
func (baselineArtifacts) FlatcarVersionComplete(context.Context, string) (bool, error) {
	return true, nil
}

type baselineCreds struct{}

func (baselineCreds) MintOneTime() (string, error) { return "$6$rounds=4096$salt$hashedpw", nil }

type baselineCompose struct{ bootsrv.ComposeSource }

func (baselineCompose) ComposePin(context.Context, string) (string, error) { return baselinePin, nil }

type baselineCase struct {
	opts    bootsrv.BootOptions
	machine func(*biz.Machine)
	profile func(*biz.Profile)
	wipe    bool
}

func ubuntuBaseline(p *biz.Profile) {
	p.OSFamily, p.Release, p.UbuntuRelease = biz.OSUbuntu, "noble", biz.ReleaseNoble
	p.StorageLayout = biz.StorageLayout{Mode: "lvm"}
	p.KeyboardLayout, p.Locale, p.Timezone = "gb", "en_GB.UTF-8", "Europe/London"
	p.Packages = []string{"curl", "openssh-server"}
	p.LateCommands = []string{"systemctl enable foo", "touch /done"}
}

func flatcarBaseline(p *biz.Profile) {
	p.OSFamily, p.Release, p.InstallDisk = biz.OSFlatcar, "stable", baselineOSDisk
	p.FirewallAllow = []string{"tcp/443"}
}

func production(m *biz.Machine) {
	m.InstallNetwork = biz.InstallNetwork{Address: "10.0.0.10/24", Gateway: "10.0.0.1", DNS: []string{"9.9.9.9", "1.1.1.1"}}
}

func withDataDisk(p *biz.Profile) {
	flatcarBaseline(p)
	p.DataDiskEnabled, p.DataFS = true, "ext4"
}

func dataDiskMachine(m *biz.Machine) { production(m); m.DataDisk = baselineData }

func baselineCases() map[string]baselineCase {
	return map[string]baselineCase{
		"ubuntu_dhcp":       {profile: ubuntuBaseline},
		"ubuntu_production": {profile: ubuntuBaseline, machine: production},
		"ubuntu_nfs":        {profile: ubuntuBaseline, opts: bootsrv.BootOptions{NFSRoot: true, NFSServerIP: "10.0.0.1", NFSExportRoot: "/srv/nfs"}},
		"ubuntu_iso":        {profile: ubuntuBaseline, opts: bootsrv.BootOptions{ServeISO: true}},
		"ubuntu_password": {profile: func(p *biz.Profile) {
			ubuntuBaseline(p)
			p.InstallUsername, p.InstallPasswordHash = "ops", "$6$salt$stored"
			p.StorageLayout = biz.StorageLayout{Mode: "direct"}
		}},
		"flatcar_dhcp":       {profile: flatcarBaseline},
		"flatcar_production": {profile: flatcarBaseline, machine: production},
		"flatcar_password_debug": {opts: bootsrv.BootOptions{Debug: true}, profile: func(p *biz.Profile) {
			flatcarBaseline(p)
			p.InstallUsername, p.InstallPasswordHash = "ops", "$6$salt$stored"
			p.KernelCmdlineExtra = "quiet"
		}},
		"flatcar_datadisk_keep": {profile: withDataDisk, machine: dataDiskMachine},
		"flatcar_datadisk_wipe": {profile: withDataDisk, machine: dataDiskMachine, wipe: true},
		"flatcar_datadisk_xfs": {machine: dataDiskMachine, profile: func(p *biz.Profile) {
			withDataDisk(p)
			p.DataFS = "xfs"
		}},
		"flatcar_compose_window": {machine: production,
			opts: bootsrv.BootOptions{UpdateServerURL: "http://10.0.0.1:8000/v1/update/", Compose: baselineCompose{}},
			profile: func(p *biz.Profile) {
				flatcarBaseline(p)
				p.ComposeVersion, p.ComposeStacks = "5.8.1", []string{"web", "db"}
				p.UpdateSource, p.RebootStrategy = "internal", "reboot"
				p.WindowStart, p.WindowLength = "Thu 04:00", "1h"
			}},
	}
}

// TestBaselineDocuments pins every document that Ubuntu and Flatcar machines
// received before 004-ubuntu-cloud-image, byte for byte (SC-005). It goes
// through the HTTP handlers, so it covers what a machine really gets.
func TestBaselineDocuments(t *testing.T) {
	for name, c := range baselineCases() {
		t.Run(name, func(t *testing.T) {
			dec := &biz.BootDecision{
				Machine: &biz.Machine{ID: "machine-1", MAC: baselineMAC, Name: "node1"},
				Session: &biz.Session{ID: "sess-42", MachineID: "machine-1", ProfileID: "profile-1",
					State: biz.SessionActive, DataWipeRequested: c.wipe},
				Profile: &biz.Profile{ID: "profile-1", Name: "base", Version: 3, SSHAuthorizedKeys: []string{baselineKey}},
			}
			c.profile(dec.Profile)
			if c.machine != nil {
				c.machine(dec.Machine)
			}
			c.opts.VerifyURL = "http://10.0.0.1:8082"
			h := bootsrv.NewServer("http://boot:8082", baselineBoot{dec: dec}, baselineArtifacts{}, baselineCloud{}, &baselineTokens{},
				baselineCreds{}, nil, slog.New(slog.NewTextHandler(t.Output(), nil)), c.opts).Handler()

			got := "--- boot script ---\n" + baselineGet(t, h, "/boot/ipxe/"+baselineMAC)
			if dec.Profile.OSFamily == biz.OSFlatcar {
				got += "\n--- ignition ---\n" + baselineGet(t, h, "/boot/ignition/"+baselineToken)
			} else {
				got += "\n--- user-data ---\n" + baselineGet(t, h, "/boot/seed/"+baselineToken+"/user-data")
				got += "\n--- meta-data ---\n" + baselineGet(t, h, "/boot/seed/"+baselineToken+"/meta-data")
			}
			compareBaseline(t, name, got)
		})
	}
}

func baselineGet(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, w.Code, w.Body)
	}
	return w.Body.String()
}

func compareBaseline(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("..", "..", "tests", "testdata", "baseline_003", name+".golden")
	if *updateBaseline {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path) // #nosec G304 -- fixed test path
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("output differs from before 004 (SC-005)\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}
