package bootfiles

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"

	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/tests/fakeubuntu"
)

var imagePackages = map[string]string{"libc6": "2.39-0ubuntu8.6", "libedit2": "3.1-20230828-1build1"}

func newMirror(t *testing.T) (*AptMirror, *fakeubuntu.Server, *cloudStore) {
	t.Helper()
	up, store := fakeubuntu.New(t), newCloudStore()
	m, err := NewAptMirror(store, openpgp.EntityList{up.ArchiveKey}, nil,
		AptMirrorConfig{BaseURL: up.ArchiveBase(), TempDir: t.TempDir(), Client: up.Client()}, testLog())
	if err != nil {
		t.Fatal(err)
	}
	return m, up, store
}

func tarContent(t *testing.T, b []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	for r := tar.NewReader(bytes.NewReader(b)); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		c, _ := io.ReadAll(r)
		out[h.Name] = string(c)
	}
}

func TestAptMirrorStoresNewestSet(t *testing.T) {
	m, up, store := newMirror(t)
	id, err := m.Refresh(context.Background(), imagePackages, "op")
	if err != nil || len(id) != 12 {
		t.Fatalf("%q %v", id, err)
	}
	first := store.files[biz.SupportSetName(id)]
	got := tarContent(t, first)
	if len(got) != 7 || got["nftables_1.0.9-1ubuntu0.2_amd64.deb"] != "deb nftables 1.0.9-1ubuntu0.2" ||
		got["qemu-guest-agent_8.2.2+ds-0ubuntu1.20_amd64.deb"] == "" {
		t.Errorf("set = %v", got)
	}
	// Unchanged: same ID, and no package is downloaded again.
	n := up.Hits(".deb")
	if again, err := m.Refresh(context.Background(), imagePackages, "op"); err != nil || again != id || up.Hits(".deb") != n {
		t.Errorf("again = %s %v, downloads %d to %d", again, err, n, up.Hits(".deb"))
	}
	delete(store.files, biz.SupportSetName(id))
	if again, err := m.Refresh(context.Background(), imagePackages, "op"); err != nil || again != id ||
		!bytes.Equal(store.files[biz.SupportSetName(id)], first) {
		t.Errorf("the same packages gave another file: %s %v", again, err)
	}
	pkgs := fakeubuntu.DefaultPackages()
	i := slices.IndexFunc(pkgs, func(p fakeubuntu.Package) bool { return p.Name == "libjansson4" })
	pkgs[i].Version = "2.14-2build3"
	up.SetPackages(t, pkgs)
	if newer, err := m.Refresh(context.Background(), imagePackages, "op"); err != nil || newer == id {
		t.Errorf("update = %s %v", newer, err)
	}
}

func TestAptMirrorRejects(t *testing.T) {
	inRelease := "/ubuntu/dists/noble-updates/InRelease"
	replace := func(t *testing.T, up *fakeubuntu.Server, name string, change func(p *fakeubuntu.Package)) {
		pkgs := fakeubuntu.DefaultPackages()
		for i := range pkgs {
			if pkgs[i].Name == name {
				change(&pkgs[i])
			}
		}
		up.SetPackages(t, pkgs)
	}
	for name, c := range map[string]struct {
		mut  func(t *testing.T, up *fakeubuntu.Server)
		want string
	}{
		"unsigned": {func(_ *testing.T, up *fakeubuntu.Server) { up.Set(inRelease, []byte("Suite: noble-updates\n")) }, "signature"},
		"another key": {func(t *testing.T, up *fakeubuntu.Server) {
			up.Set(inRelease, fakeubuntu.ClearSign(t, up.ImageKey, "Suite: noble-updates\n"))
		}, "signature"},
		"changed after signing": {func(_ *testing.T, up *fakeubuntu.Server) {
			up.Set(inRelease, bytes.Replace(up.Get(inRelease), []byte("Origin: Ubuntu"), []byte("Origin: Ubunto"), 1))
		}, "signature"},
		"another suite": {func(_ *testing.T, up *fakeubuntu.Server) {
			up.Set(inRelease, up.Get("/ubuntu/dists/noble/InRelease"))
		}, "another suite"},
		"index": {func(_ *testing.T, up *fakeubuntu.Server) {
			for _, line := range strings.Split(string(up.Get(inRelease)), "\n") {
				if f := strings.Fields(line); len(f) == 3 && f[2] == "main/binary-amd64/Packages.gz" {
					up.Set("/ubuntu/dists/noble-updates/main/binary-amd64/by-hash/SHA256/"+f[0], []byte("x"))
				}
			}
		}, "package index: hash mismatch"},
		"package": {func(_ *testing.T, up *fakeubuntu.Server) {
			up.Set("/ubuntu/"+fakeubuntu.DefaultPackages()[4].DebPath(), []byte("x"))
		}, "libnftnl11: hash mismatch"},
		"missing package": {func(t *testing.T, up *fakeubuntu.Server) {
			replace(t, up, "liburing2", func(p *fakeubuntu.Package) { p.Name = "other" })
		}, "liburing2 is not in the archive"},
		"new dependency": {func(t *testing.T, up *fakeubuntu.Server) {
			replace(t, up, "libnuma1", func(p *fakeubuntu.Package) { p.Depends = "libc6, libnew3 (>= 1)" })
		}, "libnuma1 needs libnew3 (>= 1)"},
		"newer dependency": {func(t *testing.T, up *fakeubuntu.Server) {
			replace(t, up, "libnuma1", func(p *fakeubuntu.Package) { p.Depends = "libc6 (>= 2.40)" })
		}, "libnuma1 needs libc6 (>= 2.40)"},
	} {
		t.Run(name, func(t *testing.T) {
			m, up, store := newMirror(t)
			c.mut(t, up)
			if _, err := m.Refresh(context.Background(), imagePackages, "op"); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v", err)
			}
			if len(store.files) != 0 {
				t.Error("something was stored")
			}
		})
	}
}

func TestCompareDebVersions(t *testing.T) {
	// Each list is in ascending order.
	for _, list := range [][]string{
		{"1.0~rc1", "1.0", "1.0-1", "1.0-1build1", "1.0-1ubuntu0.2", "1.0-1ubuntu0.10", "1.0a1", "1.0.1", "1:0.1"},
		{"2.0.18-1build1", "2.0.18-1ubuntu0.24.04.1"},
		{"8.2.2+ds-0ubuntu1.9", "8.2.2+ds-0ubuntu1.20", "8.2.2+ds-1"},
		{"1.2~~", "1.2~~a", "1.2~", "1.2"},
	} {
		for i := range list {
			for j := range list {
				got := compareDebVersions(list[i], list[j])
				if (got < 0) != (i < j) || (got > 0) != (i > j) {
					t.Errorf("%s against %s = %d", list[i], list[j], got)
				}
			}
		}
	}
	if compareDebVersions("1.02", "1.2") != 0 || compareDebVersions("0:1.0", "1.0") != 0 {
		t.Error("equal versions differ")
	}
}
