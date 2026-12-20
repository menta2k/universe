package fakeubuntu

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
)

// File names of the amd64 image.
const (
	ImageName    = "ubuntu-24.04-minimal-cloudimg-amd64.img"
	ManifestName = "ubuntu-24.04-minimal-cloudimg-amd64.manifest"
)

// Package is one entry of the fake archive.
type Package struct {
	Suite, Component, Name, Version, Depends string
	Body                                     []byte
}

// Server serves images below ImageBase and packages below ArchiveBase.
type Server struct {
	*httptest.Server
	ImageKey, ArchiveKey *openpgp.Entity
	// Raw is the content of every image's disk.
	Raw []byte

	mu       sync.Mutex
	files    map[string][]byte
	redirect map[string]string
	hits     map[string]int
	gate     map[string]chan struct{}
	versions []string
}

// New starts a server with the given image versions and a working archive.
func New(t testing.TB, versions ...string) *Server {
	t.Helper()
	s := &Server{ImageKey: key(t, "image"), ArchiveKey: key(t, "archive"), Raw: disk(),
		files: map[string][]byte{}, redirect: map[string]string{}, hits: map[string]int{}, gate: map[string]chan struct{}{}}
	s.Server = httptest.NewTLSServer(s)
	t.Cleanup(s.Close)
	for _, v := range versions {
		s.AddImage(t, v, QCOW2(s.Raw))
	}
	s.SetPackages(t, DefaultPackages())
	return s
}

// ImageBase and ArchiveBase are the URLs to configure.
func (s *Server) ImageBase() string   { return s.URL + "/minimal/releases" }
func (s *Server) ArchiveBase() string { return s.URL + "/ubuntu" }

// ImagePath is the path of a file of an image version.
func ImagePath(version, name string) string {
	return "/minimal/releases/noble/release-" + version + "/" + name
}

func key(t testing.TB, name string) *openpgp.Entity {
	t.Helper()
	e, err := openpgp.NewEntity(name, "test", name+"@example.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// disk is 4 MiB with text, random data and empty areas.
func disk() []byte {
	raw := make([]byte, 64*cluster)
	r := rand.New(rand.NewSource(1)) // #nosec G404 -- test data
	for i := 0; i < 64; i += 3 {
		part := raw[i*cluster : (i+1)*cluster]
		if i%2 == 0 {
			_, _ = r.Read(part)
		} else {
			copy(part, bytes.Repeat([]byte("text that packs well "), cluster/21))
		}
	}
	return raw
}

// Hash returns the SHA-256 of b in hex.
func Hash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// AddImage publishes an image with its signed checksums.
func (s *Server) AddImage(t testing.TB, version string, image []byte) {
	t.Helper()
	manifest := []byte("libc6:amd64\t2.39-0ubuntu8.6\nlibedit2:amd64\t3.1-20230828-1build1\ninit-system-helpers\t1.66ubuntu1\n")
	sums := []byte(Hash(image) + " *" + ImageName + "\n" + Hash(manifest) + " *" + ManifestName + "\n")
	s.Set(ImagePath(version, ImageName), image)
	s.Set(ImagePath(version, ManifestName), manifest)
	s.Set(ImagePath(version, "SHA256SUMS"), sums)
	s.Set(ImagePath(version, "SHA256SUMS.gpg"), Sign(t, s.ImageKey, sums))
	s.mu.Lock()
	s.versions = append(s.versions, version)
	s.mu.Unlock()
	s.index()
}

func (s *Server) index() {
	var b strings.Builder
	b.WriteString(`<a href="../">Parent</a> <a href="release/">release/</a>` + "\n")
	for _, v := range s.versions {
		fmt.Fprintf(&b, "<a href=\"release-%s/\">release-%s/</a>\n", v, v)
	}
	s.Set("/minimal/releases/noble/", []byte(b.String()))
}

// Sign returns a detached signature.
func Sign(t testing.TB, k *openpgp.Entity, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := openpgp.DetachSign(&b, k, bytes.NewReader(data), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// DefaultPackages is a complete support set. The newest nftables is in
// noble-updates, as in the real archive.
func DefaultPackages() []Package {
	p := func(suite, comp, name, version, depends string) Package {
		return Package{suite, comp, name, version, depends, []byte("deb " + name + " " + version)}
	}
	return []Package{
		p("noble", "main", "nftables", "1.0.9-1build1", "libnftables1 (= 1.0.9-1build1)"),
		p("noble", "main", "libnftables1", "1.0.9-1build1", "libc6"),
		p("noble-updates", "main", "nftables", "1.0.9-1ubuntu0.2", "libnftables1 (= 1.0.9-1ubuntu0.2), libc6 (>= 2.34), libedit2 (>= 3.1-20130611-0)"),
		p("noble-updates", "main", "libnftables1", "1.0.9-1ubuntu0.2", "libc6 (>= 2.38), libjansson4 (>= 2.14), libnftnl11 (>= 1.2.6)"),
		p("noble", "main", "libnftnl11", "1.2.6-2build1", "libc6 (>= 2.38)"),
		p("noble", "main", "libjansson4", "2.14-2build2", "libc6 (>= 2.38)"),
		p("noble-security", "universe", "qemu-guest-agent", "1:8.2.2+ds-0ubuntu1.20", "libc6 (>= 2.38), libnuma1 | libnuma0, liburing2 (>= 2.3)"),
		p("noble", "main", "liburing2", "2.5-1build1", "libc6 (>= 2.34)"),
		p("noble-updates", "main", "libnuma1", "2.0.18-1ubuntu0.24.04.1", "libc6 (>= 2.38)"),
	}
}

// DebPath is the path of a package file.
func (p Package) DebPath() string {
	_, v, ok := strings.Cut(p.Version, ":")
	if !ok {
		v = p.Version
	}
	return "pool/" + p.Component + "/" + p.Name + "/" + p.Name + "_" + v + "_amd64.deb"
}

// SetPackages replaces the archive's content and signs it.
func (s *Server) SetPackages(t testing.TB, pkgs []Package) {
	t.Helper()
	for _, suite := range []string{"noble", "noble-updates", "noble-security"} {
		release := "Origin: Ubuntu\nSuite: " + suite + "\nCodename: noble\nAcquire-By-Hash: yes\nSHA256:\n"
		for _, comp := range []string{"main", "universe"} {
			var b strings.Builder
			for _, p := range pkgs {
				if p.Suite != suite || p.Component != comp {
					continue
				}
				fmt.Fprintf(&b, "Package: %s\nArchitecture: amd64\nVersion: %s\nDepends: %s\nFilename: %s\nSize: %d\nSHA256: %s\nDescription: x\n more\n\n",
					p.Name, p.Version, p.Depends, p.DebPath(), len(p.Body), Hash(p.Body))
				s.Set("/ubuntu/"+p.DebPath(), p.Body)
			}
			index := gz(t, b.String())
			dir := comp + "/binary-amd64/"
			release += fmt.Sprintf(" %s %d %sPackages.gz\n", Hash(index), len(index), dir)
			s.Set("/ubuntu/dists/"+suite+"/"+dir+"by-hash/SHA256/"+Hash(index), index)
		}
		s.Set("/ubuntu/dists/"+suite+"/InRelease", ClearSign(t, s.ArchiveKey, release))
	}
}

func gz(t testing.TB, text string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(text))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// ClearSign returns text as a signed InRelease file.
func ClearSign(t testing.TB, k *openpgp.Entity, text string) []byte {
	t.Helper()
	var b bytes.Buffer
	w, err := clearsign.Encode(&b, k.PrivateKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(text))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Set replaces a file; nil removes it.
func (s *Server) Set(path string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if body == nil {
		delete(s.files, path)
		return
	}
	s.files[path] = body
}

// Get returns a file as served.
func (s *Server) Get(path string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files[path]
}

// Redirect sends requests for path to url.
func (s *Server) Redirect(path, url string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.redirect[path] = url
}

// Hold makes requests for path wait until release is called or they are
// cancelled.
func (s *Server) Hold(path string) (release func()) {
	ch := make(chan struct{})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gate[path] = ch
	return sync.OnceFunc(func() { close(ch) })
}

// Hits counts requests whose path contains part.
func (s *Server) Hits(part string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for p, c := range s.hits {
		if strings.Contains(p, part) {
			n += c
		}
	}
	return n
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.hits[r.URL.Path]++
	body, ok := s.files[r.URL.Path]
	to, gate := s.redirect[r.URL.Path], s.gate[r.URL.Path]
	s.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
	}
	switch {
	case to != "":
		http.Redirect(w, r, to, http.StatusFound)
	case !ok:
		http.NotFound(w, r)
	default:
		_, _ = w.Write(body)
	}
}
