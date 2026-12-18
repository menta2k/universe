package bootfiles

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
)

// testSigner is a throwaway key used to sign fixtures in tests.
type testSigner struct{ entity *openpgp.Entity }

func newTestSigner(t *testing.T, name string) *testSigner {
	t.Helper()
	e, err := openpgp.NewEntity(name, "test", name+"@example.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	return &testSigner{entity: e}
}

func (s *testSigner) sign(t *testing.T, data []byte) []byte {
	t.Helper()
	var sig bytes.Buffer
	if err := openpgp.DetachSign(&sig, s.entity, bytes.NewReader(data), nil); err != nil {
		t.Fatal(err)
	}
	return sig.Bytes()
}

func (s *testSigner) armoredPublic(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := armor.Encode(&buf, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.entity.Serialize(w); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	return buf.Bytes()
}

func (s *testSigner) keyFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "key.asc")
	if err := os.WriteFile(p, s.armoredPublic(t), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEmbeddedFlatcarKey(t *testing.T) {
	kr, err := LoadKeyring("")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ToUpper(PrimaryFingerprint(kr)); got != FlatcarKeyFingerprint {
		t.Fatalf("fingerprint %s, want %s", got, FlatcarKeyFingerprint)
	}
}

func TestVerifyDetached(t *testing.T) {
	good := newTestSigner(t, "good")
	other := newTestSigner(t, "other")
	kr, err := LoadKeyring(good.keyFile(t))
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("flatcar image bytes")
	if err := VerifyDetached(kr, bytes.NewReader(data), bytes.NewReader(good.sign(t, data))); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := VerifyDetached(kr, bytes.NewReader([]byte("tampered")), bytes.NewReader(good.sign(t, data))); err == nil {
		t.Fatal("tampered payload accepted")
	}
	if err := VerifyDetached(kr, bytes.NewReader(data), bytes.NewReader(other.sign(t, data))); err == nil {
		t.Fatal("foreign signature accepted")
	}
	if err := VerifyDetached(kr, bytes.NewReader(data), bytes.NewReader(nil)); err == nil {
		t.Fatal("empty signature accepted")
	}
}

func TestLoadKeyringOverrideAndErrors(t *testing.T) {
	s := newTestSigner(t, "override")
	kr, err := LoadKeyring(s.keyFile(t))
	if err != nil {
		t.Fatal(err)
	}
	if PrimaryFingerprint(kr) == FlatcarKeyFingerprint {
		t.Fatal("override not applied")
	}
	if _, err := LoadKeyring(filepath.Join(t.TempDir(), "missing.asc")); err == nil {
		t.Fatal("missing key file accepted")
	}
	bad := filepath.Join(t.TempDir(), "bad.asc")
	_ = os.WriteFile(bad, []byte("not a key"), 0o600)
	if _, err := LoadKeyring(bad); err == nil {
		t.Fatal("garbage key accepted")
	}
}
