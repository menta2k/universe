package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/internal/netboot/bootfiles"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// releaseWithUpdates serves the signed release under /stable and the update
// payload (+ .sha256) under /update.
func releaseWithUpdates(t *testing.T, signer *openpgp.Entity, payload []byte) *httptest.Server {
	t.Helper()
	release := signedRelease(t, signer)
	proxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel, ok := strings.CutPrefix(r.URL.Path, "/update/amd64-usr/"+fetchVersion+"/")
		if !ok {
			req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, release.URL+r.URL.Path, nil)
			resp, err := release.Client().Do(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, resp.Body)
			return
		}
		switch rel {
		case biz.FlatcarUpdatePayloadName:
			_, _ = w.Write(payload)
		case biz.FlatcarUpdatePayloadName + ".sha256":
			_, _ = io.WriteString(w, hexSHA(payload)+"  "+biz.FlatcarUpdatePayloadName+"\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(proxy.Close)
	return proxy
}

// T039: a Flatcar fetch also mirrors, pins and publishes the update
// payload; an upload with a wrong sha256 is refused.
func TestFlatcarFetchMirrorsUpdatePayload(t *testing.T) {
	env := testenv.Start(t)
	signer, kr := testKeyring(t)
	payload := []byte("omaha payload bytes")
	up := releaseWithUpdates(t, signer, payload)
	pkgDir := t.TempDir()
	base := startFullServer(t, env, fullServerOpts{
		fetcher: func(store *data.ArtifactStore, ev *biz.EventRecorder) biz.FlatcarFetchStarter {
			f, err := bootfiles.NewFlatcarFetcher(store, bootfiles.NewVerifier(kr), ev, bootfiles.FlatcarFetchConfig{
				BaseURL: up.URL + "/{channel}/amd64-usr", TempDir: t.TempDir(), Client: up.Client(),
				Updates: &bootfiles.UpdatePayloadConfig{BaseURL: up.URL + "/update/amd64-usr", PackageDir: pkgDir,
					Store: store, Pins: data.NewMediaPinRepo(env.Data)},
			}, testLog())
			if err != nil {
				t.Fatal(err)
			}
			return f
		},
		lifecycle: func(*data.ArtifactStore, *data.MediaPinRepo, *biz.EventRecorder) biz.ComposeFetchStarter { return nil },
	})
	ctx := context.Background()
	jar := login(t, base)
	if code, body, _ := doJSON(t, jar, "POST", base+"/api/v1/artifacts/flatcar:fetch", `{"channel":"stable"}`); code != 200 {
		t.Fatalf("fetch = %d %s", code, body)
	}
	pins := data.NewMediaPinRepo(env.Data)
	var pin *biz.MediaPin
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && pin == nil; time.Sleep(50 * time.Millisecond) {
		pin, _ = pins.Get(ctx, biz.ArtifactFlatcarUpdate, fetchVersion)
	}
	if pin == nil || pin.SHA256 != hexSHA(payload) {
		t.Fatalf("pin = %+v", pin)
	}
	var art string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && art == ""; time.Sleep(50 * time.Millisecond) {
		_ = env.Data.Pool.QueryRow(ctx, `SELECT filename FROM boot_artifacts WHERE kind='flatcar_update' AND version=$1`,
			fetchVersion).Scan(&art)
	}
	if art != "flatcar-"+fetchVersion+"-flatcar_production_update.gz" {
		t.Fatalf("artifact = %q", art)
	}
	raw, err := os.ReadFile(filepath.Join(pkgDir, "flatcar-amd64-"+fetchVersion+".json"))
	var pkg biz.UpdatePackage
	if err != nil || json.Unmarshal(raw, &pkg) != nil || pkg.Size != int64(len(payload)) {
		t.Errorf("package json = %s %v", raw, err)
	}
	code, body, _ := doJSON(t, jar, "GET", base+"/api/v1/artifacts/update-packages/"+fetchVersion, "")
	if code != 200 || !strings.Contains(body, `"filename":"flatcar-amd64-`+fetchVersion+`.gz"`) || !strings.Contains(body, pkg.SHA256) {
		t.Errorf("update package = %d %s", code, body)
	}

	// An upload whose content differs from the declared hash or the pin.
	upload := func(content []byte, sum string) (int, string) {
		return postUpload(t, base, jar, uploadParts{filename: "u.gz", content: content, fields: map[string]string{
			"kind": "flatcar_update", "os_family": "flatcar", "release": "stable", "version": fetchVersion, "sha256": sum}})
	}
	if code, body := upload(payload, strings.Repeat("0", 64)); code != 400 || !strings.Contains(body, "hash mismatch") {
		t.Errorf("wrong sha256 = %d %s", code, body)
	}
	if code, body := upload([]byte("x"), hexSHA([]byte("x"))); code != 400 || !strings.Contains(body, "hash mismatch") {
		t.Errorf("differs from pin = %d %s", code, body)
	}
	if code, body := upload(payload, hexSHA(payload)); code != 200 {
		t.Errorf("matching upload = %d %s", code, body)
	}
}

// Payloads mirrored before package_dir was configured are published by
// netbootd's startup backlog step (bootfiles.PublishMissing over ListByKind).
func TestPublishMissingBacklog(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	store := mustStore(t, env)
	for _, v := range []string{"4459.2.4", "4593.0.0"} {
		if _, err := store.Save(ctx, &biz.Artifact{Kind: biz.ArtifactFlatcarUpdate, OSFamily: biz.OSFlatcar,
			Release: "stable", Version: v, Filename: biz.FlatcarStoredName(v, "flatcar_production_update.gz")},
			strings.NewReader("payload-"+v)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.ListByKind(ctx, biz.ArtifactFlatcarUpdate)
	if err != nil || len(got) != 2 || got[0].Version != "4459.2.4" {
		t.Fatalf("ListByKind = %d %v", len(got), err)
	}
	dir := t.TempDir()
	if n, err := bootfiles.PublishMissing(ctx, store, dir); err != nil || n != 2 {
		t.Fatalf("PublishMissing = %d, %v", n, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "flatcar-amd64-4593.0.0.gz")) // #nosec G304 -- test temp dir
	if err != nil || string(b) != "payload-4593.0.0" || !bootfiles.PackagePublished(dir, "4459.2.4") {
		t.Errorf("published = %q %v", b, err)
	}
	if n, _ := bootfiles.PublishMissing(ctx, store, dir); n != 0 {
		t.Errorf("second run published %d", n)
	}
}
