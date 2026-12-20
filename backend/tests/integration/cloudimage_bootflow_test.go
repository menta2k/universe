package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/internal/netboot/bootsrv"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

const (
	ciVersion   = "20261211"
	ciNewer     = "20261212"
	ciSupportID = "abc123def456"
)

type cloudStack struct {
	env      *testenv.Env
	ts       *httptest.Server
	machines *biz.MachineUsecase
	sessions *data.SessionRepo
	images   *data.CloudImageRepo
	store    *data.ArtifactStore
	profile  string
}

// seedCloudImage stores a ready cloud image: its disk artifact and its state
// row (ReadyCloudImages needs both).
func (cs *cloudStack) seedCloudImage(t *testing.T, version string) {
	t.Helper()
	ctx := context.Background()
	name := "ubuntu-noble-" + version + ".disk.raw.zst"
	if _, err := cs.store.Save(ctx, &biz.Artifact{Kind: biz.ArtifactCloudImage, OSFamily: biz.OSUbuntuCloud,
		Release: "noble", Version: version, Filename: name}, strings.NewReader("disk bytes of "+version)); err != nil {
		t.Fatalf("seed image artifact: %v", err)
	}
	if err := cs.images.SaveCloudImage(ctx, biz.CloudImage{Release: "noble", Version: version,
		State: biz.CloudImageReady, Source: biz.PinFetched, SourceSHA256: strings.Repeat("a", 64),
		DiskBytes: 8 << 30}); err != nil {
		t.Fatalf("seed cloud_images row: %v", err)
	}
}

func newCloudStack(t *testing.T) *cloudStack {
	t.Helper()
	env := testenv.Start(t)
	ctx := context.Background()
	log := testLog()
	events := biz.NewEventRecorder(data.NewEventRepo(env.Data), data.NewEventPublisher(env.Data), log)
	machineRepo, sessionRepo, profileRepo := data.NewMachineRepo(env.Data), data.NewSessionRepo(env.Data), data.NewProfileRepo(env.Data)
	machines := biz.NewMachineUsecase(machineRepo, sessionRepo, profileRepo, alwaysEnabledGate{}, events, log)
	sessions := biz.NewSessionUsecase(sessionRepo, machineRepo, profileRepo, events, log)
	store, err := data.NewArtifactStore(env.Data, t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	cs := &cloudStack{env: env, machines: machines, sessions: sessionRepo,
		images: data.NewCloudImageRepo(env.Data), store: store}

	// Live system: a complete Flatcar stable set.
	for _, k := range biz.FlatcarArtifactKinds {
		name := biz.FlatcarStoredName(fcVersion, biz.FlatcarUpstreamName(k))
		if _, err := store.Save(ctx, &biz.Artifact{Kind: k, OSFamily: biz.OSFlatcar, Release: "stable",
			Version: fcVersion, Filename: name}, strings.NewReader("bytes of "+name)); err != nil {
			t.Fatalf("seed flatcar %s: %v", name, err)
		}
	}
	cs.seedCloudImage(t, ciVersion)
	// Support set.
	supName := biz.SupportSetName(ciSupportID)
	if _, err := store.Save(ctx, &biz.Artifact{Kind: biz.ArtifactSupportPackages, OSFamily: biz.OSUbuntuCloud,
		Release: "noble", Version: ciSupportID, Filename: supName}, strings.NewReader("support tar")); err != nil {
		t.Fatalf("seed support: %v", err)
	}

	if err := env.Data.Pool.QueryRow(ctx, `INSERT INTO profiles (name, os_family, release, install_disk, ssh_authorized_keys)
		VALUES ('ci-noble', 'ubuntu_cloud', 'noble', '/dev/sda', ARRAY['ssh-ed25519 AAAA test@example']) RETURNING id`).Scan(&cs.profile); err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	srv := bootsrv.NewServer("http://192.0.2.1:8082", biz.NewBootFacade(machines, sessions), store,
		cloudSource{images: cs.images, store: store},
		bootsrv.NewTokenStore(env.Data.Valkey, 30*time.Minute), bootsrv.NewOneTimeCredentialMinter(), events, log,
		bootsrv.BootOptions{FlatcarInstallTimeout: time.Hour, VerifyTimeout: 30 * time.Minute, Prober: okProber{}})
	cs.ts = httptest.NewServer(srv.Handler())
	t.Cleanup(cs.ts.Close)
	return cs
}

func (cs *cloudStack) arm(t *testing.T, name, mac string) (machineID, sessionID string) {
	t.Helper()
	m, err := cs.machines.Register(context.Background(), biz.RegisterInput{MAC: mac, Name: name, ProfileID: cs.profile,
		InstallNetwork: biz.InstallNetwork{Address: "192.0.2.50/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	armed, err := cs.machines.Provision(context.Background(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	return m.ID, armed.ActiveSessionID
}

var ciIgnitionTokRe = regexp.MustCompile(`/boot/ignition/([0-9a-f]+) `)

func TestCloudImageBootflowToVerifying(t *testing.T) {
	cs := newCloudStack(t)
	const mac = "52:54:00:ce:00:01"
	_, sessionID := cs.arm(t, "ci1", mac)

	script, code := get(t, cs.ts.URL+"/boot/ipxe/"+mac)
	tok := ciIgnitionTokRe.FindStringSubmatch(script)
	if code != 200 || tok == nil || !strings.Contains(script, "/boot/file/flatcar-"+fcVersion+"/kernel") {
		t.Fatalf("ipxe (%d): %s", code, script)
	}

	// The session pinned the three versions.
	sess, err := cs.sessions.GetByID(context.Background(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if sess.ImageVersion != ciVersion || sess.SupportID != ciSupportID || sess.LiveVersion != fcVersion {
		t.Errorf("pinned = %q/%q/%q, want %s/%s/%s", sess.ImageVersion, sess.SupportID, sess.LiveVersion, ciVersion, ciSupportID, fcVersion)
	}

	cfg, code := get(t, cs.ts.URL+"/boot/ignition/"+tok[1])
	if code != 200 || !strings.Contains(cfg, `"version": "3.4.0"`) {
		t.Fatalf("ignition (%d): %.300s", code, cfg)
	}
	decoded, _ := url.PathUnescape(cfg)
	if !strings.Contains(decoded, "/boot/cloud-image/"+ciVersion+"/disk.raw.zst") {
		t.Errorf("install.sh does not reference the pinned image %s", ciVersion)
	}

	// Install reports ok -> the session waits for verification, not completed.
	resp, err := http.PostForm(cs.ts.URL+"/boot/report/"+tok[1], url.Values{"status": {"ok"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("report status = %d, want 204", resp.StatusCode)
	}
	sess, _ = cs.sessions.GetByID(context.Background(), sessionID)
	if sess.State != biz.SessionVerifying {
		t.Errorf("session state = %s, want verifying", sess.State)
	}
}

// A newer image arriving after the boot script is served does not change the
// install: the version pinned in the token is still served.
func TestCloudImageVersionStaysPinned(t *testing.T) {
	cs := newCloudStack(t)
	const mac = "52:54:00:ce:00:02"
	cs.arm(t, "ci2", mac)

	script, _ := get(t, cs.ts.URL+"/boot/ipxe/"+mac)
	tok := ciIgnitionTokRe.FindStringSubmatch(script)
	if tok == nil {
		t.Fatalf("no ignition token in: %s", script)
	}

	// A newer ready image appears between boot script and install config.
	cs.seedCloudImage(t, ciNewer)

	cfg, code := get(t, cs.ts.URL+"/boot/ignition/"+tok[1])
	if code != 200 {
		t.Fatalf("ignition (%d)", code)
	}
	decoded, _ := url.PathUnescape(cfg)
	if !strings.Contains(decoded, "/boot/cloud-image/"+ciVersion+"/disk.raw.zst") {
		t.Error("install should still use the pinned image version")
	}
	if strings.Contains(decoded, ciNewer) {
		t.Errorf("install leaked the newer version %s", ciNewer)
	}
}
