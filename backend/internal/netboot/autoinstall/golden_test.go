package autoinstall

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/menta2k/universe/backend/internal/biz"
)

var updateGolden = flag.Bool("update", false, "rewrite golden files")

// TestRender_UbuntuUnchangedAfterOSFamily pins the Ubuntu autoinstall output
// captured before the 002-flatcar OS-family refactor (SC-002): the rendered
// documents and cmdline must stay byte-identical.
func TestRender_UbuntuUnchangedAfterOSFamily(t *testing.T) {
	in := defaultInput()
	in.Profile.OSFamily = biz.OSUbuntu
	in.Profile.Release = "noble"
	in.Profile.UbuntuRelease = biz.ReleaseNoble
	in.Profile.DefaultDNS = []string{"9.9.9.9"}
	in.Machine.InstallNetwork = biz.InstallNetwork{Address: "10.0.0.10/24", Gateway: "10.0.0.1"}

	userData, metaData, err := Render(in)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	cmdline, err := Cmdline(in)
	if err != nil {
		t.Fatalf("cmdline: %v", err)
	}
	got := userData + "\n---meta-data---\n" + metaData + "\n---cmdline---\n" + cmdline + "\n"

	path := filepath.Join("testdata", "ubuntu_noble.golden.yaml")
	if *updateGolden {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with -update on pre-refactor code): %v", err)
	}
	if got != string(want) {
		t.Fatalf("ubuntu render changed (SC-002)\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}
