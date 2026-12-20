package integration

import (
	"context"
	"io"
	"log/slog"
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

const fcVersion = "4757.2.5"

type okProber struct{}

func (okProber) Probe(_ context.Context, addr string) biz.ProbeResult {
	return biz.ProbeResult{Target: addr, OK: true}
}

type flatcarStack struct {
	env      *testenv.Env
	ts       *httptest.Server
	machines *biz.MachineUsecase
	sessions *data.SessionRepo
	sweeper  func(stale, install, verify time.Duration) *biz.SessionSweeper
	profile  string
}

func newFlatcarStack(t *testing.T) *flatcarStack {
	t.Helper()
	env := testenv.Start(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	events := biz.NewEventRecorder(data.NewEventRepo(env.Data), data.NewEventPublisher(env.Data), log)
	machineRepo, sessionRepo, profileRepo := data.NewMachineRepo(env.Data), data.NewSessionRepo(env.Data), data.NewProfileRepo(env.Data)
	machines := biz.NewMachineUsecase(machineRepo, sessionRepo, profileRepo, alwaysEnabledGate{}, events, log)
	sessions := biz.NewSessionUsecase(sessionRepo, machineRepo, profileRepo, events, log)

	store, err := data.NewArtifactStore(env.Data, t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range biz.FlatcarArtifactKinds {
		name := biz.FlatcarStoredName(fcVersion, biz.FlatcarUpstreamName(k))
		if _, err := store.Save(ctx, &biz.Artifact{Kind: k, OSFamily: biz.OSFlatcar, Release: "stable",
			Version: fcVersion, Filename: name}, strings.NewReader("bytes of "+name)); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	var profileID string
	if err := env.Data.Pool.QueryRow(ctx, `INSERT INTO profiles (name, os_family, release, ssh_authorized_keys)
		VALUES ('fc-stable', 'flatcar', 'stable', ARRAY['ssh-ed25519 AAAA test@example']) RETURNING id`).Scan(&profileID); err != nil {
		t.Fatalf("seed profile: %v", err)
	}
	srv := bootsrv.NewServer("http://192.0.2.1:8082", biz.NewBootFacade(machines, sessions), store,
		cloudSource{images: data.NewCloudImageRepo(env.Data), store: store},
		bootsrv.NewTokenStore(env.Data.Valkey, 30*time.Minute), bootsrv.NewOneTimeCredentialMinter(), events, log,
		bootsrv.BootOptions{FlatcarInstallTimeout: time.Hour, VerifyTimeout: 30 * time.Minute, Prober: okProber{}})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &flatcarStack{
		env: env, ts: ts, machines: machines, sessions: sessionRepo, profile: profileID,
		sweeper: func(stale, install, verify time.Duration) *biz.SessionSweeper {
			return biz.NewSessionSweeper(sessionRepo, machineRepo, events, stale, log).WithFlatcarTimeouts(install, verify)
		},
	}
}

// arm registers and provisions a machine with a production network.
func (fs *flatcarStack) arm(t *testing.T, name, mac string) (machineID, sessionID string) {
	t.Helper()
	m, err := fs.machines.Register(context.Background(), biz.RegisterInput{MAC: mac, Name: name, ProfileID: fs.profile,
		InstallNetwork: biz.InstallNetwork{Address: "192.0.2.50/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	armed, err := fs.machines.Provision(context.Background(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	return m.ID, armed.ActiveSessionID
}

var (
	ignitionTokRe = regexp.MustCompile(`/boot/ignition/([0-9a-f]+) `)
	verifyTokRe   = regexp.MustCompile(`boot(?:/|%2F)verify(?:/|%2F)([0-9a-f]+)`)
)

// boot walks iPXE + Ignition and returns the install and verify tokens.
func (fs *flatcarStack) boot(t *testing.T, mac string) (install, verify string) {
	t.Helper()
	script, code := get(t, fs.ts.URL+"/boot/ipxe/"+mac)
	m := ignitionTokRe.FindStringSubmatch(script)
	if code != 200 || m == nil || !strings.Contains(script, "/boot/file/flatcar-"+fcVersion+"/kernel") {
		t.Fatalf("ipxe (%d): %s", code, script)
	}
	cfg, code := get(t, fs.ts.URL+"/boot/ignition/"+m[1])
	if code != 200 || !strings.Contains(cfg, `"version": "3.4.0"`) {
		t.Fatalf("ignition (%d): %.200s", code, cfg)
	}
	// The token sits in a file of target.ign, itself a data URL inside the
	// served config, so its slashes stay percent-encoded after one unescape.
	decoded, err := url.PathUnescape(cfg)
	if err != nil {
		t.Fatal(err)
	}
	v := verifyTokRe.FindStringSubmatch(decoded)
	if v == nil {
		t.Fatal("verify token not found in the rendered config")
	}
	return m[1], v[1]
}

func (fs *flatcarStack) report(t *testing.T, token string, form url.Values) int {
	t.Helper()
	resp, err := http.PostForm(fs.ts.URL+"/boot/report/"+token, form)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func (fs *flatcarStack) verify(t *testing.T, token string, failCheck string) int {
	t.Helper()
	var checks []string
	for _, n := range []string{"ssh_listening", "firewall_active", "networkd_active", "root_disk", "hostname", "prod_address", "update_conf"} {
		ok := "true"
		if n == failCheck {
			ok = "false"
		}
		checks = append(checks, `{"name":"`+n+`","ok":`+ok+`,"detail":""}`)
	}
	resp, err := http.Post(fs.ts.URL+"/boot/verify/"+token, "application/json",
		strings.NewReader(`{"checks":[`+strings.Join(checks, ",")+`]}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func (fs *flatcarStack) session(t *testing.T, id string) *biz.Session {
	t.Helper()
	s, err := fs.sessions.GetByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFlatcarBootFlowHappyPath(t *testing.T) {
	fs := newFlatcarStack(t)
	ctx := context.Background()
	const mac = "52:54:00:fc:01:01"
	machineID, sessionID := fs.arm(t, "fc-happy", mac)
	install, verify := fs.boot(t, mac)

	for _, f := range []string{"flatcar_production_image.bin.bz2", "flatcar_production_image.bin.bz2.sig"} {
		resp, err := http.Head(fs.ts.URL + "/boot/flatcar/" + fcVersion + "/" + f)
		if err != nil || resp.StatusCode != 200 || resp.ContentLength <= 0 {
			t.Fatalf("mirror HEAD %s: %v %v", f, err, resp)
		}
		if body, code := get(t, fs.ts.URL+"/boot/flatcar/"+fcVersion+"/"+f); code != 200 || body == "" {
			t.Fatalf("mirror GET %s: %d", f, code)
		}
	}
	if s := fs.session(t, sessionID); s.InstallStartedAt == nil {
		t.Error("install_started_at not set by the Ignition fetch")
	}
	if code := fs.report(t, install, url.Values{"status": {"ok"}}); code != 204 {
		t.Fatalf("report: %d", code)
	}
	if s := fs.session(t, sessionID); s.State != biz.SessionVerifying {
		t.Fatalf("after report: %s", s.State)
	}
	if script, _ := get(t, fs.ts.URL+"/boot/ipxe/"+mac); script != "#!ipxe\nexit\n" {
		t.Errorf("netboot while verifying: %q", script)
	}
	if code := fs.verify(t, verify, ""); code != 204 {
		t.Fatalf("verify: %d", code)
	}
	if s := fs.session(t, sessionID); s.State != biz.SessionCompleted {
		t.Errorf("after verify: %s", s.State)
	}
	if m, _ := fs.machines.Get(ctx, machineID); m.State != biz.StateInstalled {
		t.Errorf("machine: %s", m.State)
	}
	if _, code := get(t, fs.ts.URL+"/boot/ignition/"+install); code != 403 {
		t.Errorf("install token still live: %d", code)
	}
	if code := fs.verify(t, verify, ""); code != 403 {
		t.Errorf("verify token still live: %d", code)
	}
	assertEventOrder(t, fs.env, sessionID)
}

func assertEventOrder(t *testing.T, env *testenv.Env, sessionID string) {
	t.Helper()
	rows, err := env.Data.Pool.Query(context.Background(),
		`SELECT phase::text, coalesce(detail->>'os_family',''), coalesce(detail->>'flatcar_version','')
		 FROM provisioning_events WHERE session_id = $1 ORDER BY time`, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var phases []string
	for rows.Next() {
		var phase, fam, ver string
		_ = rows.Scan(&phase, &fam, &ver)
		if phase == "ipxe_script" && (fam != "flatcar" || ver != fcVersion) {
			t.Errorf("ipxe_script detail: %s %s", fam, ver)
		}
		phases = append(phases, phase)
	}
	want := []string{"ipxe_script", "seed_served", "install_report", "verify_report", "session_completed"}
	got := strings.Join(phases, ",")
	idx := 0
	for _, p := range phases {
		if idx < len(want) && p == want[idx] {
			idx++
		}
	}
	if idx != len(want) {
		t.Errorf("events %s do not contain %v in order", got, want)
	}
}

func TestFlatcarBootFlowFailures(t *testing.T) {
	fs := newFlatcarStack(t)
	ctx := context.Background()

	t.Run("install failed", func(t *testing.T) {
		_, sid := fs.arm(t, "fc-instfail", "52:54:00:fc:02:01")
		install, _ := fs.boot(t, "52:54:00:fc:02:01")
		fs.report(t, install, url.Values{"status": {"failed"}, "log_tail": {"flatcar-install: no such disk"}})
		s := fs.session(t, sid)
		if s.State != biz.SessionFailed || s.Evidence["log_tail"] != "flatcar-install: no such disk" {
			t.Errorf("state=%s evidence=%v", s.State, s.Evidence)
		}
	})
	t.Run("verify check fails", func(t *testing.T) {
		_, sid := fs.arm(t, "fc-verfail", "52:54:00:fc:02:02")
		install, verify := fs.boot(t, "52:54:00:fc:02:02")
		fs.report(t, install, url.Values{"status": {"ok"}})
		if code := fs.verify(t, verify, "firewall_active"); code != 204 {
			t.Fatalf("verify: %d", code)
		}
		if s := fs.session(t, sid); s.State != biz.SessionFailed {
			t.Errorf("state=%s", s.State)
		}
	})
	t.Run("verify timeout", func(t *testing.T) {
		_, sid := fs.arm(t, "fc-vertime", "52:54:00:fc:02:03")
		install, _ := fs.boot(t, "52:54:00:fc:02:03")
		fs.report(t, install, url.Values{"status": {"ok"}})
		time.Sleep(2100 * time.Millisecond)
		fs.sweeper(time.Hour, time.Hour, 2*time.Second).SweepOnce(ctx)
		if s := fs.session(t, sid); s.State != biz.SessionFailed || s.Evidence["reason"] != "verify_timeout" {
			t.Errorf("state=%s evidence=%v", s.State, s.Evidence)
		}
	})
	t.Run("install clock replaces stale clock (F1)", func(t *testing.T) {
		_, sid := fs.arm(t, "fc-f1", "52:54:00:fc:02:04")
		fs.boot(t, "52:54:00:fc:02:04")
		time.Sleep(2100 * time.Millisecond)
		fs.sweeper(time.Second, time.Hour, time.Hour).SweepOnce(ctx)
		if s := fs.session(t, sid); s.State != biz.SessionActive {
			t.Fatalf("installing session swept as stale: %s", s.State)
		}
		fs.sweeper(time.Second, time.Second, time.Hour).SweepOnce(ctx)
		if s := fs.session(t, sid); s.State != biz.SessionFailed || s.Evidence["reason"] != "install_timeout" {
			t.Errorf("state=%s evidence=%v", s.State, s.Evidence)
		}
	})
}
