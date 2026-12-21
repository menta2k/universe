package integration

import (
	"context"
	"io"
	"log/slog"
	"testing"

	v1 "github.com/menta2k/universe/backend/api/netboot/v1"
	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// A machine's own SSH keys are stored, replaced and cleared through the API,
// and an install renders with the profile's keys plus the machine's.
func TestMachineSSHKeys(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	psvc, _ := newProfileService(t, env)
	p, err := psvc.CreateProfile(ctx, lifecycleProfileInput("keys-profile"))
	if err != nil {
		t.Fatal(err)
	}
	profileKeys := p.SshAuthorizedKeys
	if len(profileKeys) == 0 {
		t.Fatal("test profile has no SSH keys")
	}
	svc := newMachineService(t, env, &gate{enabled: true})
	const extra = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExtraMachineKeyForTestsOnly0000000000000 ops@example"

	// Invalid keys are field errors.
	for _, bad := range []string{
		"not a key",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"ssh-ed25519 AAAA\nssh-rsa BBBB",
		"",
	} {
		_, err := svc.CreateMachine(ctx, &v1.CreateMachineRequest{Mac: "52:54:00:ee:00:09", Name: "badkey",
			SshAuthorizedKeys: []string{bad}})
		if md := fieldErr(t, err); md["ssh_authorized_keys"] == "" {
			t.Errorf("key %q: metadata = %v", bad, md)
		}
	}

	// Stored trimmed on create; a duplicate of a profile key is kept on the
	// machine but rendered once.
	m, err := svc.CreateMachine(ctx, &v1.CreateMachineRequest{Mac: "52:54:00:ee:00:01", Name: "keys1",
		ProfileId: p.Id, DataDisk: "/dev/disk/by-id/virtio-DATA0", SshAuthorizedKeys: []string{"  " + extra + "  ", profileKeys[0]}})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.SshAuthorizedKeys) != 2 || m.SshAuthorizedKeys[0] != extra {
		t.Fatalf("created keys = %q", m.SshAuthorizedKeys)
	}

	// An update without the field leaves the keys alone.
	notes := "n"
	m, err = svc.UpdateMachine(ctx, &v1.UpdateMachineRequest{Id: m.Id, Notes: &notes})
	if err != nil || len(m.SshAuthorizedKeys) != 2 {
		t.Fatalf("unrelated update = %q %v", m.GetSshAuthorizedKeys(), err)
	}

	// The install renders from the profile plus the machine's keys.
	if _, err := svc.Provision(ctx, &v1.GetMachineRequest{Id: m.Id}); err != nil {
		t.Fatalf("provision: %v", err)
	}
	got, _ := svc.GetMachine(ctx, &v1.GetMachineRequest{Id: m.Id})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	uc := biz.NewMachineUsecase(data.NewMachineRepo(env.Data), data.NewSessionRepo(env.Data),
		data.NewProfileRepo(env.Data), &gate{enabled: true},
		biz.NewEventRecorder(data.NewEventRepo(env.Data), data.NewEventPublisher(env.Data), log), log)
	dec, err := uc.BootInfoBySession(ctx, got.ActiveSessionId)
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]string{}, profileKeys...), extra)
	if len(dec.Profile.SSHAuthorizedKeys) != len(want) {
		t.Fatalf("rendered keys = %q, want %q", dec.Profile.SSHAuthorizedKeys, want)
	}
	for i := range want {
		if dec.Profile.SSHAuthorizedKeys[i] != want[i] {
			t.Fatalf("rendered keys = %q, want %q", dec.Profile.SSHAuthorizedKeys, want)
		}
	}
	// The stored profile is unchanged.
	stored, err := psvc.GetProfile(ctx, &v1.GetProfileRequest{Id: p.Id})
	if err != nil || len(stored.SshAuthorizedKeys) != len(profileKeys) {
		t.Fatalf("profile keys changed: %q %v", stored.GetSshAuthorizedKeys(), err)
	}

	// An empty list clears the machine's keys.
	m, err = svc.UpdateMachine(ctx, &v1.UpdateMachineRequest{Id: m.Id, SshAuthorizedKeys: &v1.SSHKeyList{}})
	if err != nil || len(m.SshAuthorizedKeys) != 0 {
		t.Fatalf("clear = %q %v", m.GetSshAuthorizedKeys(), err)
	}
}
