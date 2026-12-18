package biz

import (
	"context"
	"strings"
	"testing"
)

type stubCatalog struct{ versions []string }

func (s stubCatalog) PinnedVersions(context.Context) ([]string, error) { return s.versions, nil }

func lifecycleUC(t *testing.T, internal bool, compose ...string) (*ProfileUsecase, *fakeProfileRepo) {
	t.Helper()
	uc, repo := newProfileUC(t, nil)
	return uc.WithInternalUpdateServer(internal).WithComposeCatalog(stubCatalog{versions: compose}), repo
}

func createFlatcar(t *testing.T, uc *ProfileUsecase, mut func(*ProfileInput)) (*Profile, map[string]string) {
	t.Helper()
	in := validFlatcarInput()
	mut(&in)
	p, err := uc.Create(context.Background(), in)
	if err != nil {
		return nil, fieldErrors(t, err)
	}
	return p, nil
}

// US1 (T015): data disk fields.
func TestProfileDataDisk(t *testing.T) {
	uc, _ := lifecycleUC(t, false)
	p, errs := createFlatcar(t, uc, func(in *ProfileInput) { in.DataDiskEnabled = true })
	if errs != nil || !p.DataDiskEnabled || p.DataFS != DataFSExt4 {
		t.Fatalf("data disk default: %+v %v", p, errs)
	}
	if p, errs = createFlatcar(t, uc, func(in *ProfileInput) {
		in.Name, in.DataDiskEnabled, in.DataFS = "x", true, DataFSXFS
	}); errs != nil || p.DataFS != DataFSXFS {
		t.Fatalf("xfs: %v", errs)
	}
	if _, errs = createFlatcar(t, uc, func(in *ProfileInput) { in.Name, in.DataFS = "y", "btrfs" }); errs["data_fs"] == "" {
		t.Errorf("btrfs accepted: %v", errs)
	}
}

func TestUbuntuRejectsLifecycleFields(t *testing.T) {
	uc, _ := lifecycleUC(t, true, "5.8.1")
	cases := map[string]func(*ProfileInput){
		"update_source":     func(in *ProfileInput) { in.UpdateSource = UpdatePublic },
		"update_group":      func(in *ProfileInput) { in.UpdateGroup = "beta" },
		"reboot_strategy":   func(in *ProfileInput) { in.RebootStrategy = RebootOff },
		"window_start":      func(in *ProfileInput) { in.WindowStart, in.WindowLength = "04:00", "1h" },
		"data_disk_enabled": func(in *ProfileInput) { in.DataDiskEnabled = true },
		"data_fs":           func(in *ProfileInput) { in.DataFS = DataFSXFS },
		"compose_version":   func(in *ProfileInput) { in.ComposeVersion = "5.8.1" },
		"compose_stacks":    func(in *ProfileInput) { in.ComposeStacks = []string{"web"} },
	}
	for field, mut := range cases {
		in := validInput()
		mut(&in)
		_, err := uc.Create(context.Background(), in)
		if errs := fieldErrors(t, err); errs[field] != "not supported for ubuntu" {
			t.Errorf("%s: %v", field, errs)
		}
	}
	// The UI's defaults are accepted on Ubuntu.
	in := validInput()
	in.RebootStrategy, in.DataFS = RebootAuto, DataFSExt4
	if _, err := uc.Create(context.Background(), in); err != nil {
		t.Errorf("ubuntu with defaults: %v", err)
	}
}

func TestCloneToUbuntuResetsLifecycle(t *testing.T) {
	uc, _ := lifecycleUC(t, true, "5.8.1")
	p, errs := createFlatcar(t, uc, func(in *ProfileInput) {
		in.UpdateSource, in.WindowStart, in.WindowLength = UpdateInternal, "Thu 04:00", "2h"
		in.DataDiskEnabled, in.DataFS, in.ComposeVersion, in.ComposeStacks = true, DataFSXFS, "5.8.1", []string{"web"}
	})
	if errs != nil {
		t.Fatal(errs)
	}
	c, err := uc.Clone(context.Background(), p.ID, "ub", OSUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	if c.UpdateSource != "" || c.WindowStart != "" || c.WindowLength != "" || c.DataDiskEnabled ||
		c.DataFS != "" || c.ComposeVersion != "" || len(c.ComposeStacks) != 0 || c.RebootStrategy != "" {
		t.Errorf("clone kept lifecycle fields: %+v", c)
	}
	fc, err := uc.Clone(context.Background(), p.ID, "fc2", "")
	if err != nil || fc.ComposeVersion != "5.8.1" || !fc.DataDiskEnabled {
		t.Errorf("same-family clone lost fields: %+v %v", fc, err)
	}
}

// US2 (T036): update source and maintenance window.
func TestProfileUpdateSource(t *testing.T) {
	without, _ := lifecycleUC(t, false)
	if _, errs := createFlatcar(t, without, func(in *ProfileInput) { in.UpdateSource = UpdateInternal }); !strings.Contains(errs["update_source"], "not configured") {
		t.Errorf("internal without url: %v", errs)
	}
	p, errs := createFlatcar(t, without, func(*ProfileInput) {})
	if errs != nil || p.UpdateSource != UpdateDefault {
		t.Fatalf("default stored as %q (%v)", p.UpdateSource, errs)
	}
	if got := ResolveUpdateSource(p.UpdateSource, false); got != UpdateDisabled {
		t.Errorf("default without url resolves to %q", got)
	}
	if got := ResolveUpdateSource(p.UpdateSource, true); got != UpdateInternal {
		t.Errorf("default with url resolves to %q", got)
	}
	if _, errs := createFlatcar(t, without, func(in *ProfileInput) { in.Name, in.UpdateSource = "pub", UpdatePublic }); errs != nil {
		t.Errorf("public rejected: %v", errs)
	}
	if _, errs := createFlatcar(t, without, func(in *ProfileInput) { in.Name, in.UpdateSource = "bad", "nebraska" }); errs["update_source"] == "" {
		t.Errorf("bad source accepted")
	}
	with, _ := lifecycleUC(t, true)
	if _, errs := createFlatcar(t, with, func(in *ProfileInput) { in.UpdateSource = UpdateInternal }); errs != nil {
		t.Errorf("internal with url rejected: %v", errs)
	}
	if _, errs := createFlatcar(t, with, func(in *ProfileInput) { in.Name, in.UpdateGroup = "g", "bad group" }); errs["update_group"] == "" {
		t.Errorf("bad group accepted")
	}
	if _, errs := createFlatcar(t, with, func(in *ProfileInput) { in.Name, in.RebootStrategy = "r", "etcd-lock" }); errs["reboot_strategy"] == "" {
		t.Errorf("etcd-lock accepted")
	}
}

func TestProfileWindow(t *testing.T) {
	uc, _ := lifecycleUC(t, false)
	cases := map[string]struct {
		start, length, field string
	}{
		"start without length": {"Thu 04:00", "", "window_length"},
		"length without start": {"", "2h", "window_start"},
		"length too short":     {"04:00", "10m", "window_length"},
		"length too long":      {"04:00", "169h", "window_length"},
		"bad start":            {"4:00", "2h", "window_start"},
	}
	for name, c := range cases {
		_, errs := createFlatcar(t, uc, func(in *ProfileInput) { in.Name, in.WindowStart, in.WindowLength = "w", c.start, c.length })
		if errs[c.field] == "" {
			t.Errorf("%s: %v", name, errs)
		}
	}
	if _, errs := createFlatcar(t, uc, func(in *ProfileInput) { in.WindowStart, in.WindowLength = "sun 23:30", "1h30m" }); errs != nil {
		t.Errorf("valid window rejected: %v", errs)
	}
}

// US3 (T053): Compose version and stacks.
func TestProfileCompose(t *testing.T) {
	uc, _ := lifecycleUC(t, false, "5.8.1", "5.7.0")
	_, errs := createFlatcar(t, uc, func(in *ProfileInput) { in.ComposeVersion = "5.9.0" })
	if msg := errs["compose_version"]; !strings.Contains(msg, "not mirrored") || !strings.Contains(msg, "5.8.1, 5.7.0") {
		t.Errorf("unmirrored version: %q", msg)
	}
	_, errs = createFlatcar(t, uc, func(in *ProfileInput) {
		in.ComposeVersion, in.ComposeStacks = "5.8.1", []string{"web", "Bad", "web"}
	})
	if errs["compose_stacks[1]"] == "" || errs["compose_stacks[2]"] != "duplicate" {
		t.Errorf("stack errors: %v", errs)
	}
	_, errs = createFlatcar(t, uc, func(in *ProfileInput) { in.ComposeStacks = []string{"web"} })
	if errs["compose_stacks"] != "requires compose_version" {
		t.Errorf("stacks without version: %v", errs)
	}
	p, errs := createFlatcar(t, uc, func(in *ProfileInput) { in.ComposeVersion, in.ComposeStacks = "5.8.1", []string{"web", "db"} })
	if errs != nil || p.ComposeVersion != "5.8.1" || len(p.ComposeStacks) != 2 {
		t.Errorf("valid compose: %+v %v", p, errs)
	}
	none, _ := newProfileUC(t, nil)
	if _, errs := createFlatcar(t, none, func(in *ProfileInput) { in.ComposeVersion = "5.8.1" }); !strings.Contains(errs["compose_version"], "none") {
		t.Errorf("no catalog: %v", errs)
	}
}

func TestProfileLifecycleUpdateKeepsDefault(t *testing.T) {
	uc, _ := lifecycleUC(t, false)
	p, errs := createFlatcar(t, uc, func(*ProfileInput) {})
	if errs != nil {
		t.Fatal(errs)
	}
	in := validFlatcarInput()
	in.WindowStart, in.WindowLength = "04:00", "1h"
	up, err := uc.Update(context.Background(), p.ID, in)
	if err != nil || up.UpdateSource != UpdateDefault || up.WindowStart != "04:00" {
		t.Errorf("update: %+v %v", up, err)
	}
}
