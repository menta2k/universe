package ignition

import (
	"encoding/json"
	"os"
	"testing"
)

// storageCfg is the storage/systemd subset the lifecycle tests inspect.
type storageCfg struct {
	Storage struct {
		Disks []struct {
			Device     string `json:"device"`
			WipeTable  *bool  `json:"wipeTable"`
			Partitions []struct {
				Number  int    `json:"number"`
				Label   string `json:"label"`
				SizeMiB *int   `json:"sizeMiB"`
			} `json:"partitions"`
		} `json:"disks"`
		Filesystems []struct {
			Device         string `json:"device"`
			Format         string `json:"format"`
			Label          string `json:"label"`
			Path           string `json:"path"`
			WipeFilesystem *bool  `json:"wipeFilesystem"`
		} `json:"filesystems"`
		Files []struct {
			Path     string `json:"path"`
			Mode     int    `json:"mode"`
			Contents struct {
				Source       string `json:"source"`
				Verification struct {
					Hash *string `json:"hash"`
				} `json:"verification"`
			} `json:"contents"`
		} `json:"files"`
		Links []struct {
			Path   string `json:"path"`
			Target string `json:"target"`
			Hard   *bool  `json:"hard"`
		} `json:"links"`
	} `json:"storage"`
}

// renderTargetRaw renders in and returns the target config's raw JSON and
// its parsed forms.
func renderTargetRaw(t *testing.T, in Input) (string, ignCfg, storageCfg) {
	t.Helper()
	_, install, target := renderBoth(t, in)
	raw, _ := install.file(t, targetPath)
	var sc storageCfg
	if err := json.Unmarshal([]byte(raw), &sc); err != nil {
		t.Fatal(err)
	}
	return raw, target, sc
}

func (c ignCfg) unit(name string) (string, bool) {
	for _, u := range c.Systemd.Units {
		if u.Name == name {
			return u.Contents, true
		}
	}
	return "", false
}

func (c ignCfg) dropin(unitName, dropinName string) string {
	for _, u := range c.Systemd.Units {
		if u.Name == unitName {
			for _, d := range u.Dropins {
				if d.Name == dropinName {
					return d.Contents
				}
			}
		}
	}
	return ""
}

// goldenCheck compares out with testdata/<name>.golden.json (-update rewrites).
func goldenCheck(t *testing.T, name, out string) {
	t.Helper()
	path := "testdata/" + name + ".golden.json"
	if *update {
		if err := writeGolden(path, out); err != nil {
			t.Fatal(err)
		}
	}
	want, err := readGolden(path)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if out != want {
		t.Errorf("%s differs from golden (run with -update to accept)", name)
	}
}

func writeGolden(path, out string) error { return os.WriteFile(path, []byte(out), 0o600) }

func readGolden(path string) (string, error) {
	b, err := os.ReadFile(path) // #nosec G304 -- test fixture path
	return string(b), err
}
