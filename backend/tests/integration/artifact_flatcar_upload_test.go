package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/netboot/bootfiles"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// testKeyring makes a throwaway signing key standing in for Flatcar's.
func testKeyring(t *testing.T) (*openpgp.Entity, openpgp.EntityList) {
	t.Helper()
	e, err := openpgp.NewEntity("flatcar test", "", "test@example.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	return e, openpgp.EntityList{e}
}

func detachSign(t *testing.T, e *openpgp.Entity, data []byte) []byte {
	t.Helper()
	var sig bytes.Buffer
	if err := openpgp.DetachSign(&sig, e, bytes.NewReader(data), nil); err != nil {
		t.Fatal(err)
	}
	return sig.Bytes()
}

type uploadParts struct {
	fields    map[string]string
	filename  string
	content   []byte
	signature []byte // nil = no signature part
	sums      []byte // nil = no sums part
}

func postUpload(t *testing.T, base string, jar *cookieJar, p uploadParts) (int, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range p.fields {
		_ = w.WriteField(k, v)
	}
	fw, _ := w.CreateFormFile("file", p.filename)
	_, _ = fw.Write(p.content)
	if p.signature != nil {
		sw, _ := w.CreateFormFile("signature", p.filename+".sig")
		_, _ = sw.Write(p.signature)
	}
	if p.sums != nil {
		sw, _ := w.CreateFormFile("sums", "SHA256SUMS")
		_, _ = sw.Write(p.sums)
	}
	_ = w.Close()
	req, _ := http.NewRequest("POST", base+"/api/v1/artifacts", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Cookie", jar.cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp.StatusCode, out.String()
}

// TestFlatcarUploadRequiresSignature covers C3 / T009: every Flatcar file
// uploaded by an operator is signature-checked before it is stored.
func TestFlatcarUploadRequiresSignature(t *testing.T) {
	env := testenv.Start(t)
	signer, kr := testKeyring(t)
	root := t.TempDir()
	base := startFullServer(t, env, fullServerOpts{
		artifactRoot: root,
		artifacts: func(u *biz.ArtifactUsecase, ev *biz.EventRecorder) {
			u.EnableFlatcarUploads(bootfiles.NewVerifier(kr), ev)
		},
	})
	jar := login(t, base)
	flatcar := map[string]string{"os_family": "flatcar", "kind": "flatcar_image", "release": "stable", "version": "1.2.3"}
	image := []byte("flatcar-image-bytes")

	t.Run("missing signature", func(t *testing.T) {
		code, body := postUpload(t, base, jar, uploadParts{fields: flatcar, filename: "img.bin.bz2", content: image})
		if code != 400 || !strings.Contains(body, "SIGNATURE_INVALID") {
			t.Fatalf("status=%d body=%s", code, body)
		}
	})
	t.Run("tampered image", func(t *testing.T) {
		code, body := postUpload(t, base, jar, uploadParts{fields: flatcar, filename: "img.bin.bz2",
			content: []byte("tampered"), signature: detachSign(t, signer, image)})
		if code != 400 || !strings.Contains(body, "SIGNATURE_INVALID") {
			t.Fatalf("status=%d body=%s", code, body)
		}
		assertNoArtifacts(t, env, root)
	})
	t.Run("valid", func(t *testing.T) {
		code, body := postUpload(t, base, jar, uploadParts{fields: flatcar, filename: "img.bin.bz2",
			content: image, signature: detachSign(t, signer, image)})
		if code != 200 {
			t.Fatalf("status=%d body=%s", code, body)
		}
		var kinds []string
		rows, err := env.Data.Pool.Query(context.Background(),
			`SELECT kind::text || ':' || filename FROM boot_artifacts WHERE version = '1.2.3' ORDER BY kind`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var k string
			_ = rows.Scan(&k)
			kinds = append(kinds, k)
		}
		rows.Close()
		want := []string{
			"flatcar_image:flatcar-1.2.3-flatcar_production_image.bin.bz2",
			"signature:flatcar-1.2.3-flatcar_production_image.bin.bz2.sig",
		}
		if strings.Join(kinds, ",") != strings.Join(want, ",") {
			t.Fatalf("stored = %v, want %v", kinds, want)
		}
		var detail []byte
		err = env.Data.Pool.QueryRow(context.Background(),
			`SELECT detail FROM provisioning_events WHERE phase = 'media_verify' AND outcome = 'ok'
			 ORDER BY time DESC LIMIT 1`).Scan(&detail)
		if err != nil {
			t.Fatalf("media_verify event: %v", err)
		}
		var d map[string]any
		_ = json.Unmarshal(detail, &d)
		if tb, _ := d["triggered_by"].(string); !strings.HasPrefix(tb, "upload:") || len(tb) <= len("upload:") {
			t.Errorf("triggered_by = %v", d["triggered_by"])
		}
	})
	t.Run("unauthenticated upload rejected", func(t *testing.T) {
		code, body := postUpload(t, base, &cookieJar{}, uploadParts{
			fields:   map[string]string{"kind": "other"},
			filename: "anon.txt", content: []byte("x")})
		if code != 401 {
			t.Fatalf("status=%d body=%s", code, body)
		}
	})
	t.Run("ubuntu needs no signature", func(t *testing.T) {
		code, body := postUpload(t, base, jar, uploadParts{
			fields:   map[string]string{"kind": "kernel", "ubuntu_release": "noble"},
			filename: "vmlinuz-noble", content: []byte("k")})
		if code != 200 {
			t.Fatalf("status=%d body=%s", code, body)
		}
	})
}

func assertNoArtifacts(t *testing.T, env *testenv.Env, root string) {
	t.Helper()
	var n int
	_ = env.Data.Pool.QueryRow(context.Background(), `SELECT count(*) FROM boot_artifacts`).Scan(&n)
	if n != 0 {
		t.Errorf("%d artifacts stored after a rejected upload", n)
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if !e.IsDir() {
			t.Errorf("file left on disk: %s", e.Name())
		}
	}
}
