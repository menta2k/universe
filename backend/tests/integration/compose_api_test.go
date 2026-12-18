package integration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/internal/netboot/bootfiles"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

const composeVersion = "5.8.1"

func hexSHA(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// composeUpstream serves SHA256SUMS and one image over TLS.
func composeUpstream(t *testing.T, image []byte) *httptest.Server {
	t.Helper()
	name := biz.ComposeImageName(composeVersion)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/compose/SHA256SUMS":
			_, _ = io.WriteString(w, hexSHA(image)+"  "+name+"\n")
		case "/compose/" + name:
			_, _ = w.Write(image)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func startComposeServer(t *testing.T, env *testenv.Env, upstream *httptest.Server) string {
	t.Helper()
	return startFullServer(t, env, fullServerOpts{
		lifecycle: func(store *data.ArtifactStore, pins *data.MediaPinRepo, ev *biz.EventRecorder) biz.ComposeFetchStarter {
			f, err := bootfiles.NewComposeFetcher(store, pins, ev, bootfiles.ComposeFetchConfig{
				BaseURL: upstream.URL + "/compose/", TempDir: t.TempDir(), Client: upstream.Client()}, testLog())
			if err != nil {
				t.Fatal(err)
			}
			return f
		},
	})
}

// T055: Compose fetch, pins, uploads and the in-use guards over HTTP.
func TestComposeAPI(t *testing.T) {
	env := testenv.Start(t)
	image := []byte("compose sysext image")
	base := startComposeServer(t, env, composeUpstream(t, image))
	ctx := context.Background()

	fetch := `{"version":"` + composeVersion + `"}`
	if code, _, _ := doJSON(t, &cookieJar{}, "POST", base+"/api/v1/artifacts/compose:fetch", fetch); code != 401 {
		t.Errorf("unauthenticated = %d", code)
	}
	if code, _, _ := doJSON(t, &cookieJar{}, "DELETE", base+"/api/v1/artifacts/compose-pins/"+composeVersion, ""); code != 401 {
		t.Errorf("unauthenticated unpin = %d", code)
	}
	jar := login(t, base)
	if code, body, _ := doJSON(t, jar, "POST", base+"/api/v1/artifacts/compose:fetch", `{"version":"latest"}`); code != 422 {
		t.Errorf("bad version = %d %s", code, body)
	}
	if code, body, _ := doJSON(t, jar, "POST", base+"/api/v1/artifacts/compose:fetch", `{"version":"9.9.9"}`); code != 502 ||
		!strings.Contains(body, "UPSTREAM_UNAVAILABLE") {
		t.Errorf("unlisted = %d %s", code, body)
	}
	code, body, _ := doJSON(t, jar, "POST", base+"/api/v1/artifacts/compose:fetch", fetch)
	if code != 200 || !strings.Contains(body, `"state":"accepted"`) {
		t.Fatalf("fetch = %d %s", code, body)
	}
	pins := data.NewMediaPinRepo(env.Data)
	var pin *biz.MediaPin
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if p, err := pins.Get(ctx, biz.ArtifactComposeSysext, composeVersion); err == nil {
			if v, _ := pins.Versions(ctx, biz.ArtifactComposeSysext); len(v) == 1 {
				pin = p
				break
			}
		}
	}
	if pin == nil || pin.SHA256 != hexSHA(image) || pin.Source != biz.PinFetched {
		t.Fatalf("pin = %+v", pin)
	}
	if _, body, _ := doJSON(t, jar, "POST", base+"/api/v1/artifacts/compose:fetch", fetch); !strings.Contains(body, `"already_present"`) {
		t.Errorf("second fetch = %s", body)
	}

	// Upload with a hash differing from the content / the pin: 400.
	up := func(content []byte, sum string) (int, string) {
		return postUpload(t, base, jar, uploadParts{filename: "x.raw", content: content, fields: map[string]string{
			"kind": "compose_sysext", "version": composeVersion, "sha256": sum}})
	}
	if code, body := up(image, strings.Repeat("0", 64)); code != 400 || !strings.Contains(body, "hash mismatch") {
		t.Errorf("wrong sha256 = %d %s", code, body)
	}
	if code, body := up([]byte("other"), hexSHA([]byte("other"))); code != 400 || !strings.Contains(body, "hash mismatch") {
		t.Errorf("differs from pin = %d %s", code, body)
	}

	// A profile referencing the version blocks unpinning and deletion.
	code, body, _ = doJSON(t, jar, "POST", base+"/api/v1/profiles", `{"name":"fc-compose","os_family":"flatcar",`+
		`"release":"stable","ssh_authorized_keys":["ssh-ed25519 AAAAC3Nz t@h"],"compose_version":"`+composeVersion+
		`","compose_stacks":["web"]}`)
	if code != 200 {
		t.Fatalf("profile = %d %s", code, body)
	}
	if code, _, _ := doJSON(t, jar, "DELETE", base+"/api/v1/artifacts/compose-pins/"+composeVersion, ""); code != 409 {
		t.Errorf("unpin while referenced = %d", code)
	}
	art, err := data.NewComposeMedia(mustStore(t, env), pins).ComposeImage(ctx, composeVersion)
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := doJSON(t, jar, "DELETE", base+"/api/v1/artifacts/"+art.ID, ""); code != 409 {
		t.Errorf("artifact delete while referenced = %d", code)
	}
	if _, err := env.Data.Pool.Exec(ctx, `DELETE FROM profiles WHERE name='fc-compose'`); err != nil {
		t.Fatal(err)
	}
	if code, body, _ := doJSON(t, jar, "DELETE", base+"/api/v1/artifacts/compose-pins/"+composeVersion, ""); code != 200 {
		t.Errorf("unpin = %d %s", code, body)
	}
	// With no pin, an upload creates one (source=uploaded).
	other := []byte("operator-built image")
	if code, body := up(other, hexSHA(other)); code != 200 {
		t.Fatalf("upload = %d %s", code, body)
	}
	if p, err := pins.Get(ctx, biz.ArtifactComposeSysext, composeVersion); err != nil || p.Source != biz.PinUploaded || p.SHA256 != hexSHA(other) {
		t.Errorf("uploaded pin = %+v %v", p, err)
	}
}

func mustStore(t *testing.T, env *testenv.Env) *data.ArtifactStore {
	t.Helper()
	s, err := data.NewArtifactStore(env.Data, t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
