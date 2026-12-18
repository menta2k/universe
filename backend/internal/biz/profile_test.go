package biz

import (
	"context"
	"errors"
	"testing"
)

// stubValidator lets tests force render success/failure.
type stubValidator struct{ err error }

func (s stubValidator) Validate(*Profile) error { return s.err }

// stubHasher returns a deterministic "hash" so tests can assert a password was
// hashed and stored without depending on the real crypt implementation.
type stubHasher struct{}

func (stubHasher) Hash(plaintext string) (string, error) { return "$6$test$" + plaintext, nil }

func newProfileUC(t *testing.T, validatorErr error) (*ProfileUsecase, *fakeProfileRepo) {
	t.Helper()
	repo := &fakeProfileRepo{byID: map[string]*Profile{}}
	return NewProfileUsecase(repo, stubValidator{err: validatorErr}, stubHasher{}, testLogger()), repo
}

func validInput() ProfileInput {
	return ProfileInput{
		Name: "noble-web", UbuntuRelease: ReleaseNoble,
		StorageLayout:     StorageLayout{Mode: "lvm"},
		SSHAuthorizedKeys: []string{"ssh-ed25519 AAAA test"},
	}
}

func TestProfileCreateValidation(t *testing.T) {
	uc, _ := newProfileUC(t, nil)
	cases := []struct {
		name  string
		mut   func(*ProfileInput)
		field string
	}{
		{"no name", func(in *ProfileInput) { in.Name = "" }, "name"},
		{"bad release", func(in *ProfileInput) { in.UbuntuRelease = "focal" }, "ubuntu_release"},
		{"bad storage", func(in *ProfileInput) { in.StorageLayout.Mode = "raid" }, "storage_layout"},
		{"custom without body", func(in *ProfileInput) { in.StorageLayout = StorageLayout{Mode: "custom"} }, "storage_layout"},
		{"no ssh keys", func(in *ProfileInput) { in.SSHAuthorizedKeys = nil }, "ssh_authorized_keys"},
		{"cmdline newline", func(in *ProfileInput) { in.KernelCmdlineExtra = "a\nb" }, "kernel_cmdline_extra"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := validInput()
			tc.mut(&in)
			_, err := uc.Create(context.Background(), in)
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("expected ValidationError, got %v", err)
			}
			if ve.Fields[tc.field] == "" {
				t.Errorf("expected field %q, got %v", tc.field, ve.Fields)
			}
		})
	}
}

func TestProfileCreateRejectsInvalidRender(t *testing.T) {
	uc, _ := newProfileUC(t, errors.New("bad autoinstall"))
	_, err := uc.Create(context.Background(), validInput())
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("render failure should surface as ValidationError, got %v", err)
	}
}

func TestProfileUpdateBumpsVersion(t *testing.T) {
	uc, repo := newProfileUC(t, nil)
	created, err := uc.Create(context.Background(), validInput())
	if err != nil {
		t.Fatal(err)
	}
	if created.Version != 1 {
		t.Errorf("initial version = %d, want 1", created.Version)
	}
	in := validInput()
	in.Packages = []string{"nginx"}
	updated, err := uc.Update(context.Background(), created.ID, in)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Version != 2 {
		t.Errorf("version after update = %d, want 2", updated.Version)
	}
	if repo.byID[created.ID].Version != 2 {
		t.Error("repo not updated")
	}
}

func TestProfileInstallIdentity(t *testing.T) {
	t.Run("password-only profile is valid and hashes the password", func(t *testing.T) {
		uc, _ := newProfileUC(t, nil)
		in := validInput()
		in.SSHAuthorizedKeys = nil // no keys...
		in.Password = "s3cret"     // ...but a password
		in.InstallUsername = "operator"
		p, err := uc.Create(context.Background(), in)
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		if p.InstallUsername != "operator" {
			t.Errorf("username = %q, want operator", p.InstallUsername)
		}
		if p.InstallPasswordHash != "$6$test$s3cret" {
			t.Errorf("password hash = %q, want hashed value (never plaintext)", p.InstallPasswordHash)
		}
	})

	t.Run("neither keys nor password is rejected", func(t *testing.T) {
		uc, _ := newProfileUC(t, nil)
		in := validInput()
		in.SSHAuthorizedKeys = nil
		_, err := uc.Create(context.Background(), in)
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Fields["ssh_authorized_keys"] == "" {
			t.Fatalf("want access validation error, got %v", err)
		}
	})

	t.Run("bad username is rejected", func(t *testing.T) {
		uc, _ := newProfileUC(t, nil)
		in := validInput()
		in.InstallUsername = "Bad Name"
		_, err := uc.Create(context.Background(), in)
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Fields["install_username"] == "" {
			t.Fatalf("want install_username error, got %v", err)
		}
	})

	t.Run("update keeps password when omitted and clears on request", func(t *testing.T) {
		uc, _ := newProfileUC(t, nil)
		in := validInput()
		in.Password = "keepme"
		created, err := uc.Create(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		// Update without a password preserves the stored hash.
		kept, err := uc.Update(context.Background(), created.ID, validInput())
		if err != nil {
			t.Fatalf("update: %v", err)
		}
		if kept.InstallPasswordHash != "$6$test$keepme" {
			t.Errorf("password not preserved: %q", kept.InstallPasswordHash)
		}
		// ClearPassword removes it (still valid because the profile has keys).
		in2 := validInput()
		in2.ClearPassword = true
		cleared, err := uc.Update(context.Background(), created.ID, in2)
		if err != nil {
			t.Fatalf("update clear: %v", err)
		}
		if cleared.InstallPasswordHash != "" {
			t.Errorf("password not cleared: %q", cleared.InstallPasswordHash)
		}
	})

	t.Run("clearing the only access method is rejected", func(t *testing.T) {
		uc, _ := newProfileUC(t, nil)
		in := validInput()
		in.SSHAuthorizedKeys = nil
		in.Password = "only-access"
		created, err := uc.Create(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		in2 := validInput()
		in2.SSHAuthorizedKeys = nil
		in2.ClearPassword = true
		_, err = uc.Update(context.Background(), created.ID, in2)
		var ve *ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("want validation error clearing sole access method, got %v", err)
		}
	})
}

func TestProfileClone(t *testing.T) {
	uc, _ := newProfileUC(t, nil)
	created, err := uc.Create(context.Background(), validInput())
	if err != nil {
		t.Fatal(err)
	}
	clone, err := uc.Clone(context.Background(), created.ID, "noble-web-copy", "")
	if err != nil {
		t.Fatalf("clone: %v", err)
	}
	if clone.ID == created.ID || clone.Name != "noble-web-copy" || clone.Version != 1 {
		t.Errorf("unexpected clone: %+v", clone)
	}
}

func TestProfileDeleteInUse(t *testing.T) {
	repo := &fakeProfileRepo{byID: map[string]*Profile{}}
	repo.deleteErr = ErrProfileInUse
	uc := NewProfileUsecase(repo, stubValidator{}, stubHasher{}, testLogger())
	if err := uc.Delete(context.Background(), "p1"); !errors.Is(err, ErrProfileInUse) {
		t.Errorf("expected ErrProfileInUse, got %v", err)
	}
}

// --- 002-flatcar: per-family validation (FR-002–FR-005, FR-022) -------------

// stubButane records ValidateExtra calls and returns err.
type stubButane struct {
	err   error
	calls int
}

func (s *stubButane) ValidateExtra(string, string) error { s.calls++; return s.err }

func validFlatcarInput() ProfileInput {
	return ProfileInput{
		Name: "fc-stable", OSFamily: OSFlatcar, Release: "stable",
		SSHAuthorizedKeys: []string{"ssh-ed25519 AAAA test"},
	}
}

func fieldErrors(t *testing.T, err error) map[string]string {
	t.Helper()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	return ve.Fields
}

func TestFlatcarProfileRejectsUbuntuOnlyFields(t *testing.T) {
	uc, _ := newProfileUC(t, nil)
	cases := map[string]func(*ProfileInput){
		"storage_layout":     func(in *ProfileInput) { in.StorageLayout = StorageLayout{Mode: "lvm"} },
		"network_config":     func(in *ProfileInput) { in.NetworkConfig = map[string]any{"version": 2} },
		"packages":           func(in *ProfileInput) { in.Packages = []string{"htop"} },
		"late_commands":      func(in *ProfileInput) { in.LateCommands = []string{"true"} },
		"user_data_template": func(in *ProfileInput) { in.UserDataTemplate = "x" },
		"keyboard_layout":    func(in *ProfileInput) { in.KeyboardLayout = "de" },
		"keyboard_variant":   func(in *ProfileInput) { in.KeyboardVariant = "dvorak" },
		"locale":             func(in *ProfileInput) { in.Locale = "de_DE.UTF-8" },
		"timezone":           func(in *ProfileInput) { in.Timezone = "Europe/Sofia" },
	}
	for field, mut := range cases {
		t.Run(field, func(t *testing.T) {
			in := validFlatcarInput()
			mut(&in)
			_, err := uc.Create(context.Background(), in)
			if got := fieldErrors(t, err)[field]; got != "not supported for flatcar" {
				t.Errorf("%s: %q", field, got)
			}
		})
	}
	// The UI's defaults for keyboard and locale are not "set" by the operator.
	in := validFlatcarInput()
	in.KeyboardLayout, in.Locale = "us", "en_US.UTF-8"
	p, err := uc.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("defaults rejected: %v", err)
	}
	if p.KeyboardLayout != "" || p.Locale != "" || p.UbuntuRelease != "" {
		t.Errorf("ubuntu defaults stored on a flatcar profile: %+v", p)
	}
}

func TestUbuntuProfileRejectsFlatcarOnlyFields(t *testing.T) {
	uc, _ := newProfileUC(t, nil)
	cases := map[string]func(*ProfileInput){
		"install_disk":    func(in *ProfileInput) { in.InstallDisk = "/dev/sdb" },
		"butane_extra":    func(in *ProfileInput) { in.ButaneExtra = "variant: flatcar" },
		"flatcar_version": func(in *ProfileInput) { in.FlatcarVersion = "4459.2.4" },
		"firewall_allow":  func(in *ProfileInput) { in.FirewallAllow = []string{"tcp/6443"} },
	}
	for field, mut := range cases {
		t.Run(field, func(t *testing.T) {
			in := validInput()
			mut(&in)
			_, err := uc.Create(context.Background(), in)
			if got := fieldErrors(t, err)[field]; got != "not supported for ubuntu" {
				t.Errorf("%s: %q", field, got)
			}
		})
	}
}

func TestFlatcarProfileFields(t *testing.T) {
	uc, _ := newProfileUC(t, nil)
	ctx := context.Background()

	p, err := uc.Create(ctx, validFlatcarInput())
	if err != nil {
		t.Fatal(err)
	}
	if p.InstallDisk != "/dev/sda" || p.Release != "stable" || p.OSFamily != OSFlatcar {
		t.Errorf("defaults: %+v", p)
	}

	bad := []struct {
		field string
		mut   func(*ProfileInput)
	}{
		{"release", func(in *ProfileInput) { in.Release = "noble" }},
		{"flatcar_version", func(in *ProfileInput) { in.FlatcarVersion = "latest" }},
		{"install_disk", func(in *ProfileInput) { in.InstallDisk = "sda" }},
		{"install_disk", func(in *ProfileInput) { in.InstallDisk = "/dev/../etc/passwd" }},
		// FR-005: a password does not replace the SSH key on Flatcar.
		{"ssh_authorized_keys", func(in *ProfileInput) { in.SSHAuthorizedKeys = nil; in.Password = "pw" }},
	}
	for _, tc := range bad {
		in := validFlatcarInput()
		tc.mut(&in)
		_, err := uc.Create(ctx, in)
		if fieldErrors(t, err)[tc.field] == "" {
			t.Errorf("%s not rejected", tc.field)
		}
	}

	in := validFlatcarInput()
	in.FirewallAllow = []string{"tcp/6443", "http/80", "udp/9-1"}
	fields := fieldErrors(t, func() error { _, err := uc.Create(ctx, in); return err }())
	if fields["firewall_allow[1]"] == "" || fields["firewall_allow[2]"] == "" || fields["firewall_allow[0]"] != "" {
		t.Errorf("indexed firewall errors: %v", fields)
	}

	in = validFlatcarInput()
	in.InstallDisk, in.FlatcarVersion = "/dev/disk/by-id/wwn-0x5000c500a1b2c3d4", "4459.2.4"
	in.FirewallAllow = []string{"tcp/6443", "udp/30000-32767"}
	if _, err := uc.Create(ctx, in); err != nil {
		t.Errorf("valid flatcar profile rejected: %v", err)
	}
}

func TestUbuntuAccessRuleUnchanged(t *testing.T) {
	uc, _ := newProfileUC(t, nil)
	in := validInput()
	in.SSHAuthorizedKeys, in.Password = nil, "pw"
	if _, err := uc.Create(context.Background(), in); err != nil {
		t.Errorf("ubuntu password-only profile rejected: %v", err)
	}
}

func TestProfileOSFamilyImmutable(t *testing.T) {
	uc, repo := newProfileUC(t, nil)
	ctx := context.Background()
	p, err := uc.Create(ctx, validInput())
	if err != nil {
		t.Fatal(err)
	}
	_, err = uc.Update(ctx, p.ID, validFlatcarInput())
	if fieldErrors(t, err)["os_family"] == "" {
		t.Error("os_family change accepted")
	}
	// Omitting os_family on update keeps the stored family.
	fc, err := uc.Create(ctx, validFlatcarInput())
	if err != nil {
		t.Fatal(err)
	}
	upd := validFlatcarInput()
	upd.OSFamily = ""
	upd.Release = "beta"
	got, err := uc.Update(ctx, fc.ID, upd)
	if err != nil || got.OSFamily != OSFlatcar || repo.byID[fc.ID].Release != "beta" {
		t.Errorf("update without os_family: %+v %v", got, err)
	}
}

func TestFlatcarProfileButaneValidation(t *testing.T) {
	uc, _ := newProfileUC(t, errors.New("autoinstall must not run for flatcar"))
	bv := &stubButane{}
	uc.WithButaneValidator(bv)
	in := validFlatcarInput()
	in.ButaneExtra = "variant: flatcar\nversion: 1.1.0\n"
	if _, err := uc.Create(context.Background(), in); err != nil || bv.calls != 1 {
		t.Fatalf("create: %v (calls %d)", err, bv.calls)
	}
	bv.err = errors.New("line 3: conflicts with /etc/hostname")
	_, err := uc.Create(context.Background(), in)
	if got := fieldErrors(t, err)["butane_extra"]; got != "line 3: conflicts with /etc/hostname" {
		t.Errorf("butane_extra error = %q", got)
	}
}

func TestProfileCloneSwitchesFamily(t *testing.T) {
	uc, _ := newProfileUC(t, nil)
	ctx := context.Background()
	in := validInput()
	in.Packages, in.Timezone = []string{"nginx"}, "Europe/Sofia"
	src, err := uc.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	fc, err := uc.Clone(ctx, src.ID, "as-flatcar", OSFlatcar)
	if err != nil {
		t.Fatal(err)
	}
	if fc.OSFamily != OSFlatcar || fc.Release != "stable" || fc.InstallDisk != "/dev/sda" ||
		fc.Packages != nil || fc.Timezone != "" || fc.StorageLayout.Mode != "" || fc.UbuntuRelease != "" {
		t.Errorf("flatcar clone: %+v", fc)
	}
	if len(fc.SSHAuthorizedKeys) != 1 {
		t.Error("shared fields must carry over")
	}
	back, err := uc.Clone(ctx, fc.ID, "back", OSUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	if back.Release != "noble" || back.InstallDisk != "" || back.StorageLayout.Mode != "lvm" {
		t.Errorf("ubuntu clone: %+v", back)
	}

	pw := validInput()
	pw.Name, pw.SSHAuthorizedKeys, pw.Password = "pw-only", nil, "secret"
	pwp, err := uc.Create(ctx, pw)
	if err != nil {
		t.Fatal(err)
	}
	_, err = uc.Clone(ctx, pwp.ID, "", OSFlatcar)
	if fieldErrors(t, err)["ssh_authorized_keys"] == "" {
		t.Error("cloning a key-less profile to flatcar must fail")
	}
}
