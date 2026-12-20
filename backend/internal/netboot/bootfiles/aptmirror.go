package bootfiles

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"

	"github.com/menta2k/universe/backend/internal/biz"
)

// Mirror of the packages the Ubuntu cloud image lacks (004, research R6).
const (
	defaultArchiveBase = "https://archive.ubuntu.com/ubuntu"
	maxInRelease       = 8 << 20
	maxIndex           = 128 << 20
	maxIndexUnpacked   = 1 << 30
	maxDeb             = 32 << 20
)

var (
	// supportPackages are sorted by name.
	supportPackages = []string{"libjansson4", "libnftables1", "libnftnl11", "libnuma1", "liburing2",
		"nftables", "qemu-guest-agent"}
	archiveSuites     = []string{"noble", "noble-updates", "noble-security"}
	archiveComponents = []string{"main", "universe"}
	debPathRe         = regexp.MustCompile(`^pool/[A-Za-z0-9+._~/-]+_(amd64|all)\.deb$`)
)

// SupportStore is the artifact store view of the package mirror.
type SupportStore interface {
	Save(ctx context.Context, meta *biz.Artifact, content io.Reader) (*biz.Artifact, error)
	GetByFilename(ctx context.Context, filename string) (*biz.Artifact, error)
}

// AptMirrorConfig configures the package mirror.
type AptMirrorConfig struct {
	// BaseURL is the archive; plain http is allowed, since every file is
	// covered by the signature of InRelease.
	BaseURL string
	TempDir string
	Client  *http.Client
}

// AptMirror keeps a verified set of the support packages.
type AptMirror struct {
	httpFetch
	store   SupportStore
	keyring openpgp.EntityList
	events  *biz.EventRecorder
	base    string
	tmp     string
	log     *slog.Logger
}

type debPackage struct{ name, version, arch, depends, path, sha256 string }

// NewAptMirror validates cfg and returns a mirror.
func NewAptMirror(store SupportStore, keyring openpgp.EntityList, events *biz.EventRecorder,
	cfg AptMirrorConfig, log *slog.Logger,
) (*AptMirror, error) {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = defaultArchiveBase
	}
	if u, err := url.Parse(base); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("archive url must be http or https: %q", base)
	}
	if len(keyring) == 0 {
		return nil, errors.New("package mirror needs a keyring")
	}
	fetch := newHTTPFetch(cfg.Client)
	fetch.client.CheckRedirect = limitRedirects
	return &AptMirror{httpFetch: fetch, store: store, keyring: keyring, events: events,
		base: base, tmp: cfg.TempDir, log: log}, nil
}

func limitRedirects(_ *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	return nil
}

// Refresh stores the newest support packages that fit an image with the given
// packages (name to version), and returns the ID of the set. After an error
// the previous set stays in use.
func (m *AptMirror) Refresh(ctx context.Context, image map[string]string, by string) (string, error) {
	id, stored, err := m.refresh(ctx, image, by)
	if m.events != nil && (stored || err != nil) {
		detail := map[string]any{"kind": string(biz.ArtifactSupportPackages), "version": id,
			"os_family": string(biz.OSUbuntuCloud), "triggered_by": by}
		outcome := biz.OutcomeOK
		if err != nil {
			outcome, detail["error"] = biz.OutcomeError, err.Error()
		}
		m.events.Record(context.WithoutCancel(ctx), biz.Event{Phase: biz.PhaseMediaVerify, Outcome: outcome, Detail: detail})
	}
	return id, err
}

func (m *AptMirror) refresh(ctx context.Context, image map[string]string, by string) (string, bool, error) {
	found, err := m.findPackages(ctx)
	if err != nil {
		return "", false, err
	}
	set, err := checkSet(found, image)
	if err != nil {
		return "", false, err
	}
	id := setID(set)
	name := biz.SupportSetName(id)
	if _, err := m.store.GetByFilename(ctx, name); err == nil {
		return id, false, nil
	} else if !errors.Is(err, biz.ErrEntityNotFound) {
		return id, false, err
	}
	content, err := m.buildTar(ctx, set)
	if err != nil {
		return id, false, err
	}
	if _, err := m.store.Save(ctx, &biz.Artifact{Kind: biz.ArtifactSupportPackages, OSFamily: biz.OSUbuntuCloud,
		Release: string(biz.ReleaseNoble), Version: id, Filename: name, UploadedBy: by}, bytes.NewReader(content)); err != nil {
		return id, false, fmt.Errorf("store support packages: %w", err)
	}
	m.log.Info("support packages stored", "id", id, "packages", len(set))
	return id, true, nil
}

// findPackages returns the newest version of each package in all indexes.
func (m *AptMirror) findPackages(ctx context.Context) (map[string]debPackage, error) {
	dir, err := os.MkdirTemp(m.tmp, "support-")
	if err != nil {
		return nil, fmt.Errorf("support temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	found := map[string]debPackage{}
	for _, suite := range archiveSuites {
		release, err := m.signedRelease(ctx, suite)
		if err != nil {
			return nil, err
		}
		for _, comp := range archiveComponents {
			file := filepath.Join(dir, suite+"-"+comp)
			if err := m.fetchIndex(ctx, suite, comp, release, file); err != nil {
				return nil, err
			}
			if err := readIndex(file, found); err != nil {
				return nil, fmt.Errorf("%s/%s package index: %w", suite, comp, err)
			}
		}
	}
	return found, nil
}

// signedRelease returns the signed text of a suite's InRelease.
func (m *AptMirror) signedRelease(ctx context.Context, suite string) ([]byte, error) {
	raw, err := m.get(ctx, m.base+"/dists/"+suite+"/InRelease", maxInRelease)
	if err != nil {
		return nil, err
	}
	block, _ := clearsign.Decode(raw)
	if block == nil {
		return nil, fmt.Errorf("%s InRelease: %w: not a signed file", suite, biz.ErrSignatureInvalid)
	}
	if _, err := block.VerifySignature(m.keyring, nil); err != nil {
		return nil, fmt.Errorf("%s InRelease: %w: %v", suite, biz.ErrSignatureInvalid, err)
	}
	// A mirror must not answer with another suite's (validly signed) file.
	for _, line := range strings.Split(string(block.Plaintext), "\n") {
		if got, ok := strings.CutPrefix(line, "Suite:"); ok && strings.TrimSpace(got) == suite {
			return block.Plaintext, nil
		}
	}
	return nil, fmt.Errorf("%s InRelease: %w: it is for another suite", suite, biz.ErrSignatureInvalid)
}

func (m *AptMirror) fetchIndex(ctx context.Context, suite, comp string, release []byte, file string) error {
	dir := comp + "/binary-amd64/"
	want, err := releaseSHA256(release, dir+"Packages.gz")
	if err != nil {
		return fmt.Errorf("%s: %w", suite, err)
	}
	// By hash, so that an update of the archive between the two requests
	// does not look like a wrong file.
	got, err := m.downloadHashed(ctx, m.base+"/dists/"+suite+"/"+dir+"by-hash/SHA256/"+want, file, maxIndex)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s/%s package index: %w", suite, comp, biz.ErrPinMismatch)
	}
	return nil
}

// releaseSHA256 finds name in the SHA256 section of a release file.
func releaseSHA256(release []byte, name string) (string, error) {
	in := false
	for _, line := range strings.Split(string(release), "\n") {
		if !strings.HasPrefix(line, " ") {
			in = strings.TrimSpace(line) == "SHA256:"
			continue
		}
		if f := strings.Fields(line); in && len(f) == 3 && f[2] == name && validHex256(f[0]) {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("%w: no SHA-256 listed for %s", biz.ErrUpstreamUnavailable, name)
}

// readIndex adds the support packages of a Packages.gz file to found, unless
// a newer version is already there.
func readIndex(file string, found map[string]debPackage) error {
	f, err := os.Open(file) // #nosec G304 -- our temp file
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	limited := &io.LimitedReader{R: gz, N: maxIndexUnpacked}
	sc := bufio.NewScanner(limited)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	fields := map[string]string{}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			addPackage(fields, found)
			clear(fields)
			continue
		}
		if k, v, ok := strings.Cut(line, ":"); ok && line[0] != ' ' && line[0] != '\t' {
			fields[k] = strings.TrimSpace(v)
		}
	}
	addPackage(fields, found)
	if err := sc.Err(); err != nil {
		return err
	}
	if limited.N == 0 {
		return errors.New("index is too large")
	}
	return nil
}

func addPackage(fields map[string]string, found map[string]debPackage) {
	p := debPackage{name: fields["Package"], version: fields["Version"], arch: fields["Architecture"],
		depends: fields["Pre-Depends"] + "," + fields["Depends"], path: fields["Filename"], sha256: fields["SHA256"]}
	wanted := false
	for _, n := range supportPackages {
		wanted = wanted || n == p.name
	}
	if !wanted {
		return
	}
	if old, ok := found[p.name]; !ok || compareDebVersions(p.version, old.version) > 0 {
		found[p.name] = p
	}
}

// checkSet returns the complete set, or an error naming what is missing from
// the set and the image together.
func checkSet(found map[string]debPackage, image map[string]string) ([]debPackage, error) {
	installed := map[string]string{}
	for n, v := range image {
		installed[n] = v
	}
	set := make([]debPackage, 0, len(supportPackages))
	for _, n := range supportPackages {
		p, ok := found[n]
		if !ok {
			return nil, fmt.Errorf("package %s is not in the archive", n)
		}
		if !debPathRe.MatchString(p.path) || path.Clean(p.path) != p.path || !validHex256(p.sha256) {
			return nil, fmt.Errorf("package %s has an invalid entry in the index", n)
		}
		installed[n] = p.version
		set = append(set, p)
	}
	for _, p := range set {
		missing, err := missingDependency(p.depends, installed)
		if err != nil {
			return nil, fmt.Errorf("package %s: %w", p.name, err)
		}
		if missing != "" {
			return nil, fmt.Errorf("package %s needs %s, which the image does not have", p.name, missing)
		}
	}
	return set, nil
}

func setID(set []debPackage) string {
	h := sha256.New()
	for _, p := range set {
		_, _ = fmt.Fprintf(h, "%s %s %s\n", p.name, p.version, strings.ToLower(p.sha256))
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// buildTar downloads and checks each package, and packs them in a fixed order
// with fixed times.
func (m *AptMirror) buildTar(ctx context.Context, set []debPackage) ([]byte, error) {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, p := range set {
		deb, err := m.get(ctx, m.base+"/"+p.path, maxDeb)
		if err != nil {
			return nil, err
		}
		if sum := sha256.Sum256(deb); hex.EncodeToString(sum[:]) != strings.ToLower(p.sha256) {
			return nil, fmt.Errorf("package %s: %w", p.name, biz.ErrPinMismatch)
		}
		if err := w.WriteHeader(&tar.Header{Name: path.Base(p.path), Mode: 0o644, Size: int64(len(deb)),
			ModTime: time.Unix(0, 0), Format: tar.FormatUSTAR}); err != nil {
			return nil, err
		}
		if _, err := w.Write(deb); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
