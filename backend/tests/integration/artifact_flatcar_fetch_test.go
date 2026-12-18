package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/internal/netboot/bootfiles"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

const fetchVersion = "4459.2.4"

// signedRelease serves a signed Flatcar amd64 release for /stable.
func signedRelease(t *testing.T, signer *openpgp.Entity) *httptest.Server {
	t.Helper()
	files := map[string][]byte{"current/version.txt": []byte("FLATCAR_VERSION=" + fetchVersion + "\n")}
	files[fetchVersion+"/version.txt"] = files["current/version.txt"]
	for _, n := range []string{"flatcar_production_pxe.vmlinuz", "flatcar_production_pxe_image.cpio.gz", "flatcar_production_image.bin.bz2"} {
		body := []byte("bytes of " + n)
		files[fetchVersion+"/"+n], files[fetchVersion+"/"+n+".sig"] = body, detachSign(t, signer, body)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[strings.TrimPrefix(r.URL.Path, "/stable/amd64-usr/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFlatcarFetchAPI(t *testing.T) {
	env := testenv.Start(t)
	signer, kr := testKeyring(t)
	release := signedRelease(t, signer)
	base := startFullServer(t, env, fullServerOpts{
		fetcher: func(store *data.ArtifactStore, ev *biz.EventRecorder) biz.FlatcarFetchStarter {
			f, err := bootfiles.NewFlatcarFetcher(store, bootfiles.NewVerifier(kr), ev, bootfiles.FlatcarFetchConfig{
				BaseURL: release.URL + "/{channel}/amd64-usr", TempDir: t.TempDir(), Client: release.Client(),
			}, testLog())
			if err != nil {
				t.Fatal(err)
			}
			return f
		},
	})
	ctx := context.Background()

	if code, _, _ := doJSON(t, &cookieJar{}, "POST", base+"/api/v1/artifacts/flatcar:fetch", `{"channel":"stable"}`); code != 401 {
		t.Errorf("unauthenticated fetch = %d, want 401", code)
	}
	jar := login(t, base)
	if code, body, _ := doJSON(t, jar, "POST", base+"/api/v1/artifacts/flatcar:fetch", `{"channel":"edge"}`); code != 422 ||
		!strings.Contains(body, "VALIDATION_FAILED") {
		t.Errorf("bad channel = %d %s", code, body)
	}
	if code, body, _ := doJSON(t, jar, "POST", base+"/api/v1/artifacts/flatcar:fetch", `{"channel":"stable","version":"1.2.3"}`); code != 502 ||
		!strings.Contains(body, "UPSTREAM_UNAVAILABLE") {
		t.Errorf("missing version = %d %s", code, body)
	}
	code, body, _ := doJSON(t, jar, "POST", base+"/api/v1/artifacts/flatcar:fetch", `{"channel":"stable"}`)
	if code != 200 || !strings.Contains(body, `"version":"`+fetchVersion+`"`) || !strings.Contains(body, `"state":"accepted"`) {
		t.Fatalf("fetch = %d %s", code, body)
	}

	// The background fetch stores the 4-artifact set.
	var n int
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_ = env.Data.Pool.QueryRow(ctx, `SELECT count(*) FROM boot_artifacts
			WHERE os_family = 'flatcar' AND release = 'stable' AND version = $1`, fetchVersion).Scan(&n)
		if n == 4 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if n != 4 {
		t.Fatalf("stored %d flatcar artifacts, want 4", n)
	}
	_, list, _ := doJSON(t, jar, "GET", base+"/api/v1/artifacts?page_size=50", "")
	if !strings.Contains(list, `"os_family":"flatcar"`) || !strings.Contains(list, `"version":"`+fetchVersion+`"`) {
		t.Errorf("artifact list lacks flatcar metadata: %.400s", list)
	}
	var opID string
	if err := env.Data.Pool.QueryRow(ctx, `SELECT id FROM operators WHERE username = 'admin'`).Scan(&opID); err != nil {
		t.Fatal(err)
	}
	var verified int
	_ = env.Data.Pool.QueryRow(ctx, `SELECT count(*) FROM provisioning_events
		WHERE phase = 'media_verify' AND outcome = 'ok' AND detail->>'triggered_by' = $1`, opID).Scan(&verified)
	if verified != 3 {
		t.Errorf("media_verify ok events by the operator = %d, want 3", verified)
	}
	if code, body, _ := doJSON(t, jar, "POST", base+"/api/v1/artifacts/flatcar:fetch", `{"channel":"stable"}`); code != 200 ||
		!strings.Contains(body, `"state":"already_present"`) {
		t.Errorf("refetch = %d %s", code, body)
	}

	// A profile pinning the version (under another channel, U1) blocks delete.
	if _, err := env.Data.Pool.Exec(ctx, `INSERT INTO profiles (name, os_family, release, flatcar_version, ssh_authorized_keys)
		VALUES ('pinned', 'flatcar', 'beta', $1, ARRAY['ssh-ed25519 AAAA k'])`, fetchVersion); err != nil {
		t.Fatal(err)
	}
	var imageID string
	if err := env.Data.Pool.QueryRow(ctx, `SELECT id FROM boot_artifacts WHERE kind = 'flatcar_image' AND version = $1`,
		fetchVersion).Scan(&imageID); err != nil {
		t.Fatal(err)
	}
	if code, body, _ := doJSON(t, jar, "DELETE", fmt.Sprintf("%s/api/v1/artifacts/%s", base, imageID), ""); code != 409 {
		t.Errorf("delete pinned image = %d %s", code, body)
	}
}
