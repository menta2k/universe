// Package bootfiles mirrors and verifies the files netbootd serves.
//
// Flatcar image signing key (embedded in flatcar_key.asc):
//
//	Flatcar Buildbot (Official Builds) <buildbot@flatcar-linux.org>
//	primary fingerprint F88CFEDEFF29A5B4D9523864E25D9AED0593B34A
//
// Signing subkeys rotate (the current one expires 2027-03-08); operators can
// override the keyring with boot_files.flatcar.signing_key_file without a
// release. The primary fingerprint is pinned, not a subkey.
package bootfiles

import (
	"bytes"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
)

//go:embed flatcar_key.asc
var flatcarSigningKey []byte

// Ubuntu's keys for cloud images and for the package archive (004).
var (
	//go:embed ubuntu_cloudimage_key.asc
	cloudImageKey []byte
	//go:embed ubuntu_archive_key.asc
	archiveKey []byte
)

// FlatcarKeyFingerprint is the pinned primary key of the embedded keyring.
const FlatcarKeyFingerprint = "F88CFEDEFF29A5B4D9523864E25D9AED0593B34A"

// Pinned primary keys of the embedded Ubuntu keyrings: "UEC Image Automatic
// Signing Key" and "Ubuntu Archive Automatic Signing Key (2018)".
const (
	CloudImageKeyFingerprint = "D2EB44626FDDC30B513D5BB71A5D6C4C7DB87C81"
	ArchiveKeyFingerprint    = "F6ECB3762474EDA9D21B7022871920D1991BC93C"
)

// LoadKeyring returns the embedded Flatcar keyring, or the armored keyring at
// overridePath when set. The embedded key is checked against the pinned
// fingerprint so a corrupted embed fails loudly.
func LoadKeyring(overridePath string) (openpgp.EntityList, error) {
	return loadKeyring(overridePath, flatcarSigningKey, FlatcarKeyFingerprint)
}

// LoadCloudImageKeyring is LoadKeyring for Ubuntu cloud images.
func LoadCloudImageKeyring(overridePath string) (openpgp.EntityList, error) {
	return loadKeyring(overridePath, cloudImageKey, CloudImageKeyFingerprint)
}

// LoadArchiveKeyring is LoadKeyring for the Ubuntu package archive.
func LoadArchiveKeyring(overridePath string) (openpgp.EntityList, error) {
	return loadKeyring(overridePath, archiveKey, ArchiveKeyFingerprint)
}

func loadKeyring(overridePath string, embedded []byte, fingerprint string) (openpgp.EntityList, error) {
	raw := embedded
	if overridePath != "" {
		b, err := os.ReadFile(overridePath) // #nosec G304 -- operator-configured key path
		if err != nil {
			return nil, fmt.Errorf("read signing key: %w", err)
		}
		raw = b
	}
	kr, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("parse signing key: %w", err)
	}
	if len(kr) == 0 {
		return nil, errors.New("signing key file contains no keys")
	}
	if overridePath == "" && PrimaryFingerprint(kr) != fingerprint {
		return nil, errors.New("embedded signing key fingerprint mismatch")
	}
	return kr, nil
}

// PrimaryFingerprint returns the upper-case hex fingerprint of the first key.
func PrimaryFingerprint(kr openpgp.EntityList) string {
	if len(kr) == 0 || kr[0].PrimaryKey == nil {
		return ""
	}
	return strings.ToUpper(hex.EncodeToString(kr[0].PrimaryKey.Fingerprint))
}

// VerifyDetached checks a binary or armored detached signature over data.
func VerifyDetached(kr openpgp.EntityList, data io.ReadSeeker, sig io.Reader) error {
	sigBytes, err := io.ReadAll(io.LimitReader(sig, 1<<20))
	if err != nil {
		return fmt.Errorf("read signature: %w", err)
	}
	if len(sigBytes) == 0 {
		return errors.New("empty signature")
	}
	if _, err := openpgp.CheckDetachedSignature(kr, data, bytes.NewReader(sigBytes), nil); err == nil {
		return nil
	}
	if _, err := data.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind payload: %w", err)
	}
	if _, err := openpgp.CheckArmoredDetachedSignature(kr, data, bytes.NewReader(sigBytes), nil); err != nil {
		return fmt.Errorf("signature verification failed: %w", err)
	}
	return nil
}

// Verifier adapts a keyring to biz.SignatureVerifier.
type Verifier struct{ keyring openpgp.EntityList }

// NewVerifier returns a verifier trusting keyring.
func NewVerifier(keyring openpgp.EntityList) *Verifier { return &Verifier{keyring: keyring} }

// Verify checks a detached signature over data.
func (v *Verifier) Verify(data io.ReadSeeker, sig io.Reader) error {
	return VerifyDetached(v.keyring, data, sig)
}
