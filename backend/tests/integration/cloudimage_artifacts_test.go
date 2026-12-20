package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/internal/netboot/bootfiles"
	"github.com/menta2k/universe/backend/tests/fakeubuntu"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

const cloudOld, cloudNew = "20250220.1", "20261211"

type cloudServer struct {
	env   *testenv.Env
	up    *fakeubuntu.Server
	store *data.ArtifactStore
	base  string
	jar   *cookieJar
}

func startCloudServer(t *testing.T) *cloudServer {
	t.Helper()
	s := &cloudServer{env: testenv.Start(t), up: fakeubuntu.New(t, cloudOld, cloudNew)}
	tmp := t.TempDir()
	s.base = startFullServer(t, s.env, fullServerOpts{
		cloud: func(store *data.ArtifactStore, repo *data.CloudImageRepo, ev *biz.EventRecorder) biz.CloudImageFetcher {
			s.store = store
			mirror, err := bootfiles.NewAptMirror(store, openpgp.EntityList{s.up.ArchiveKey}, ev,
				bootfiles.AptMirrorConfig{BaseURL: s.up.ArchiveBase(), TempDir: tmp, Client: s.up.Client()}, testLog())
			if err != nil {
				t.Fatal(err)
			}
			f, err := bootfiles.NewCloudImageFetcher(store, repo, bootfiles.NewVerifier(openpgp.EntityList{s.up.ImageKey}),
				mirror, ev, bootfiles.CloudImageConfig{BaseURL: s.up.ImageBase(), TempDir: tmp, Client: s.up.Client()}, testLog())
			if err != nil {
				t.Fatal(err)
			}
			return f
		},
	})
	s.jar = login(t, s.base)
	return s
}

func (s *cloudServer) call(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	code, out, _ := doJSON(t, s.jar, method, s.base+"/api/v1"+path, body)
	return code, out
}

type cloudImageRow struct {
	Version   string `json:"version"`
	State     string `json:"state"`
	Error     string `json:"error"`
	SizeBytes string `json:"size_bytes"`
	DiskBytes string `json:"disk_bytes"`
	Source    string `json:"source"`
	InUse     bool   `json:"in_use"`
}

func (s *cloudServer) images(t *testing.T) []cloudImageRow {
	t.Helper()
	code, body := s.call(t, "GET", "/artifacts/cloud-images", "")
	var reply struct {
		Data struct {
			Images []cloudImageRow `json:"images"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &reply); err != nil || code != 200 {
		t.Fatalf("list = %d %s (%v)", code, body, err)
	}
	return reply.Data.Images
}

// waitReady returns once version is ready and its support packages are stored.
func (s *cloudServer) waitReady(t *testing.T, version string) cloudImageRow {
	t.Helper()
	var last []cloudImageRow
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		last = s.images(t)
		for _, img := range last {
			if img.Version == version && img.State == "ready" {
				return img
			}
		}
	}
	t.Fatalf("%s is not ready: %+v", version, last)
	return cloudImageRow{}
}

func (s *cloudServer) supportSet(t *testing.T) *biz.Artifact {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if a, err := s.store.NewestSupportSet(context.Background()); err == nil {
			return a
		}
	}
	t.Fatal("no support packages were stored")
	return nil
}

// T027: fetch and list.
func TestCloudImageFetchAPI(t *testing.T) {
	s := startCloudServer(t)
	const fetch = "/artifacts/cloud-image:fetch"
	for _, r := range [][2]string{{"POST", fetch}, {"GET", "/artifacts/cloud-images"}} {
		if code, _, _ := doJSON(t, &cookieJar{}, r[0], s.base+"/api/v1"+r[1], "{}"); code != 401 {
			t.Errorf("unauthenticated %s = %d", r[1], code)
		}
	}
	if code, body := s.call(t, "POST", fetch, `{"version":"latest"}`); code != 422 || !strings.Contains(body, "must look like") {
		t.Errorf("bad version = %d %s", code, body)
	}
	if code, body := s.call(t, "POST", fetch, `{"version":"20200101"}`); code != 502 || !strings.Contains(body, "UPSTREAM_UNAVAILABLE") {
		t.Errorf("unpublished = %d %s", code, body)
	}
	if got := s.images(t); len(got) != 0 {
		t.Errorf("images = %+v", got)
	}
	if code, body := s.call(t, "POST", fetch, `{"version":"`+cloudOld+`"}`); code != 200 || !strings.Contains(body, `"accepted"`) {
		t.Fatalf("pinned = %d %s", code, body)
	}
	s.waitReady(t, cloudOld)
	code, body := s.call(t, "POST", fetch, `{}`)
	if code != 200 || !strings.Contains(body, `"accepted"`) || !strings.Contains(body, cloudNew) {
		t.Fatalf("newest = %d %s", code, body)
	}
	img := s.waitReady(t, cloudNew)
	if img.DiskBytes != fmt.Sprint(len(s.up.Raw)) || img.SizeBytes == "" || img.SizeBytes == "0" || img.Source != "fetched" || img.InUse {
		t.Errorf("image = %+v", img)
	}
	if all := s.images(t); len(all) != 2 || all[0].Version != cloudNew {
		t.Errorf("not newest first: %+v", all)
	}
	if a := s.supportSet(t); a.OSFamily != biz.OSUbuntuCloud || len(a.Version) != 12 {
		t.Errorf("support set = %+v", a)
	}
	if code, body = s.call(t, "POST", fetch, `{}`); code != 200 || !strings.Contains(body, "already_present") && !strings.Contains(body, "in_progress") {
		t.Errorf("again = %d %s", code, body)
	}
	var verified, prepared int
	if err := s.env.Data.Pool.QueryRow(context.Background(), `SELECT
		count(*) FILTER (WHERE phase = 'media_verify' AND detail->>'kind' = 'cloud_image'),
		count(*) FILTER (WHERE phase = 'media_prepare') FROM provisioning_events WHERE outcome = 'ok'`).Scan(&verified, &prepared); err != nil ||
		verified != 2 || prepared != 2 {
		t.Errorf("events: %d verified, %d prepared, %v", verified, prepared, err)
	}

	// A pinned version must be ready; the preview no longer warns.
	const profile = `{"name":"%s","os_family":"ubuntu_cloud","release":"noble","cloud_image_version":"%s","ssh_authorized_keys":["ssh-ed25519 AAAA k"]}`
	if code, body = s.call(t, "POST", "/profiles", fmt.Sprintf(profile, "a", "20240101")); code != 422 ||
		!strings.Contains(body, "not stored; available: "+cloudNew+", "+cloudOld) {
		t.Errorf("unknown pin = %d %s", code, body)
	}
	if code, body = s.call(t, "POST", "/profiles", fmt.Sprintf(profile, "a", cloudOld)); code != 200 {
		t.Fatalf("pin = %d %s", code, body)
	}
	if code, body = s.call(t, "POST", "/profiles/"+idOf(t, body)+"/preview", `{}`); code != 200 || strings.Contains(body, "not ready") {
		t.Errorf("preview = %d %s", code, body)
	}
}

func idOf(t *testing.T, body string) string {
	t.Helper()
	var r struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &r); err != nil || r.Data.ID == "" {
		t.Fatalf("no id in %s", body)
	}
	return r.Data.ID
}

// T027: an upload passes the same checks and needs no connection to Ubuntu.
func TestCloudImageUploadAPI(t *testing.T) {
	s := startCloudServer(t)
	file := func(name string) []byte { return s.up.Get(fakeubuntu.ImagePath(cloudOld, name)) }
	good := uploadParts{fields: map[string]string{"kind": "cloud_image", "version": cloudOld}, filename: "x.img",
		content: file(fakeubuntu.ImageName), sums: file("SHA256SUMS"), signature: file("SHA256SUMS.gpg")}
	for name, mut := range map[string]func(p *uploadParts){
		"no signature":    func(p *uploadParts) { p.signature = nil },
		"no sums":         func(p *uploadParts) { p.sums = nil },
		"wrong signature": func(p *uploadParts) { p.signature = fakeubuntu.Sign(t, s.up.ArchiveKey, p.sums) },
		"another file":    func(p *uploadParts) { p.content = []byte("other") },
	} {
		p := good
		mut(&p)
		if code, body := postUpload(t, s.base, s.jar, p); code != 400 || !strings.Contains(body, "SIGNATURE_INVALID") {
			t.Errorf("%s = %d %s", name, code, body)
		}
	}
	if got := s.images(t); len(got) != 0 {
		t.Errorf("refused uploads left %+v", got)
	}
	if code, body := postUpload(t, s.base, s.jar, good); code != http.StatusOK || !strings.Contains(body, "accepted") {
		t.Fatalf("upload = %d %s", code, body)
	}
	if img := s.waitReady(t, cloudOld); img.Source != "uploaded" {
		t.Errorf("image = %+v", img)
	}
	if n := s.up.Hits("/"); n != 0 {
		t.Errorf("an upload made %d requests to Ubuntu", n)
	}
}

// T027: every reason to refuse a deletion (data-model.md), and that the files
// can be deleted once the reason is gone.
func TestCloudImageDeleteRules(t *testing.T) {
	s := startCloudServer(t)
	ctx := context.Background()
	for _, v := range []string{cloudOld, cloudNew} {
		if code, body := s.call(t, "POST", "/artifacts/cloud-image:fetch", `{"version":"`+v+`"}`); code != 200 {
			t.Fatalf("fetch = %d %s", code, body)
		}
		s.waitReady(t, v)
	}
	byName := func(name string) string {
		a, err := s.store.GetByFilename(ctx, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return a.ID
	}
	oldImage, newImage := byName(biz.CloudImageStoredName(cloudOld)), byName(biz.CloudImageStoredName(cloudNew))
	newSupport := s.supportSet(t).ID
	save := func(a biz.Artifact) string {
		saved, err := s.store.Save(ctx, &a, strings.NewReader("x"))
		if err != nil {
			t.Fatal(err)
		}
		return saved.ID
	}
	live := map[string]string{}
	for _, v := range []string{"4000.1.0", "4000.2.0"} {
		for _, k := range biz.FlatcarArtifactKinds {
			live[v] = save(biz.Artifact{Kind: k, OSFamily: biz.OSFlatcar, Release: "stable", Version: v,
				Filename: biz.FlatcarStoredName(v, string(k))})
		}
	}
	oldSupport := save(biz.Artifact{Kind: biz.ArtifactSupportPackages, OSFamily: biz.OSUbuntuCloud, Release: "noble",
		Version: "aaaaaaaaaaaa", Filename: biz.SupportSetName("aaaaaaaaaaaa")})
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.env.Data.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE boot_artifacts SET updated_at = now() - interval '1 day' WHERE id = $1::uuid`, oldSupport)
	refused := func(why string, want map[string]bool) {
		t.Helper()
		ids := map[string]string{"old image": oldImage, "new image": newImage, "old support": oldSupport,
			"new support": newSupport, "old live": live["4000.1.0"], "new live": live["4000.2.0"]}
		for name, id := range ids {
			a, err := s.store.GetByID(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.store.ReferencedBy(ctx, biz.ArtifactKey{OSFamily: a.OSFamily, Release: a.Release, Version: a.Version}, a.Kind)
			if err != nil || got != want[name] {
				t.Errorf("%s: %s needed = %v, %v", why, name, got, err)
			}
			if want[name] {
				if code, body := s.call(t, "DELETE", "/artifacts/"+id, ""); code != 409 {
					t.Errorf("%s: delete %s = %d %s", why, name, code, body)
				}
			}
		}
	}
	refused("nothing uses them", nil)

	const profile = `{"name":"%s","os_family":"ubuntu_cloud","release":"noble","cloud_image_version":"%s","ssh_authorized_keys":["ssh-ed25519 AAAA k"]}`
	create := func(name, version string) string {
		code, body := s.call(t, "POST", "/profiles", fmt.Sprintf(profile, name, version))
		if code != 200 {
			t.Fatalf("profile = %d %s", code, body)
		}
		return idOf(t, body)
	}
	remove := func(id string) {
		if code, body := s.call(t, "DELETE", "/profiles/"+id, ""); code != 200 {
			t.Fatalf("delete profile = %d %s", code, body)
		}
	}
	pinned := create("pinned", cloudOld)
	refused("pinned profile", map[string]bool{"old image": true, "new support": true, "new live": true})
	remove(pinned)
	unpinned := create("unpinned", "")
	refused("unpinned profile", map[string]bool{"new image": true, "new support": true, "new live": true})
	if all := s.images(t); !all[0].InUse || all[1].InUse {
		t.Errorf("in use = %+v", all)
	}

	code, body := s.call(t, "POST", "/machines", `{"mac":"bc:24:11:00:00:01","name":"vm1","profile_id":"`+unpinned+`"}`)
	if code != 200 {
		t.Fatalf("machine = %d %s", code, body)
	}
	exec(`INSERT INTO provisioning_sessions (machine_id, profile_id, profile_version, state, image_version, support_id, live_version)
		VALUES ($1::uuid, $2::uuid, 1, 'active', $3, 'aaaaaaaaaaaa', '4000.1.0')`, idOf(t, body), unpinned, cloudOld)
	all := map[string]bool{"old image": true, "new image": true, "old support": true, "new support": true, "old live": true, "new live": true}
	refused("open session", all)
	exec(`UPDATE provisioning_sessions SET state = 'verifying'`)
	refused("session being verified", all)
	exec(`UPDATE provisioning_sessions SET state = 'completed', ended_at = now()`)
	refused("finished session", map[string]bool{"new image": true, "new support": true, "new live": true})

	if code, body = s.call(t, "DELETE", "/artifacts/"+oldImage, ""); code != 200 {
		t.Fatalf("delete = %d %s", code, body)
	}
	if got := s.images(t); len(got) != 1 || got[0].Version != cloudNew {
		t.Errorf("after the deletion: %+v", got)
	}
	// The hash of a deleted version is still known.
	s.up.AddImage(t, cloudOld, fakeubuntu.QCOW2(make([]byte, 4<<16)))
	if code, body = s.call(t, "POST", "/artifacts/cloud-image:fetch", `{"version":"`+cloudOld+`"}`); code != 400 || !strings.Contains(body, "SIGNATURE_INVALID") {
		t.Errorf("changed content = %d %s", code, body)
	}
}

func TestCloudImageRepoRestart(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	repo := data.NewCloudImageRepo(env.Data)
	hash := strings.Repeat("a", 64)
	for v, st := range map[string]biz.CloudImageState{"20260101": biz.CloudImageDownloading, "20260102": biz.CloudImagePreparing, "20260103": biz.CloudImageReady} {
		if err := repo.SaveCloudImage(ctx, biz.CloudImage{Release: "noble", Version: v, State: st, Source: biz.PinFetched, SourceSHA256: hash}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := repo.FailInterrupted(ctx); err != nil || n != 2 {
		t.Fatalf("%d, %v", n, err)
	}
	if img, err := repo.GetCloudImage(ctx, "noble", "20260102"); err != nil || img.State != biz.CloudImageFailed ||
		img.Error != "interrupted by a restart" || img.SourceSHA256 != hash {
		t.Errorf("%+v, %v", img, err)
	}
	// Ready, but its file is missing: not listed and not offered.
	if ready, err := repo.ReadyCloudImages(ctx, "noble"); err != nil || len(ready) != 0 {
		t.Errorf("ready = %v, %v", ready, err)
	}
	if all, err := repo.ListCloudImages(ctx); err != nil || len(all) != 2 {
		t.Errorf("listed = %d, %v", len(all), err)
	}
}
