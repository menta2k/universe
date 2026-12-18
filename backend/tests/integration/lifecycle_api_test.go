package integration

import (
	"bytes"
	"context"
	"strings"
	"testing"

	kerrors "github.com/go-kratos/kratos/v2/errors"

	v1 "github.com/menta2k/universe/backend/api/netboot/v1"
	"github.com/menta2k/universe/backend/internal/biz"
	"github.com/menta2k/universe/backend/internal/data"
	"github.com/menta2k/universe/backend/internal/service"
	"github.com/menta2k/universe/backend/tests/integration/testenv"
)

// fieldErr returns the VALIDATION_FAILED metadata of err.
func fieldErr(t *testing.T, err error) map[string]string {
	t.Helper()
	if r := reasonOf(t, err); r != "VALIDATION_FAILED" {
		t.Fatalf("reason = %s (%v)", r, err)
	}
	return kerrors.FromError(err).Metadata
}

func lifecycleProfileInput(name string) *v1.ProfileInput {
	in := flatcarProfileInput(name)
	in.InstallDisk = "/dev/disk/by-id/virtio-OS0"
	in.UpdateSource, in.UpdateGroup = "public", "edge-fleet"
	in.RebootStrategy, in.WindowStart, in.WindowLength = "reboot", "Sun 03:00", "2h"
	in.DataDiskEnabled, in.DataFs = true, "xfs"
	return in
}

// T033: lifecycle fields round-trip through the profile API, with field errors.
func TestLifecycleProfileAPI(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	svc, _ := newProfileService(t, env)
	p, err := svc.CreateProfile(ctx, lifecycleProfileInput("fc-life"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetProfile(ctx, &v1.GetProfileRequest{Id: p.Id})
	if err != nil {
		t.Fatal(err)
	}
	if got.UpdateSource != "public" || got.UpdateGroup != "edge-fleet" || got.RebootStrategy != "reboot" ||
		got.WindowStart != "Sun 03:00" || got.WindowLength != "2h" || !got.DataDiskEnabled || got.DataFs != "xfs" {
		t.Errorf("round trip = %+v", got)
	}
	// Defaults: update source stays "" (resolved at render), reboot and ext4.
	d, err := svc.CreateProfile(ctx, flatcarProfileInput("fc-defaults"))
	if err != nil || d.UpdateSource != "" || d.RebootStrategy != "reboot" || d.DataFs != "ext4" {
		t.Errorf("defaults = %+v %v", d, err)
	}
	bad := map[string]func(*v1.ProfileInput){
		"window_start":    func(in *v1.ProfileInput) { in.WindowStart = "25:00" },
		"window_length":   func(in *v1.ProfileInput) { in.WindowLength = "10m" },
		"update_source":   func(in *v1.ProfileInput) { in.UpdateSource = "internal" }, // no server configured
		"compose_version": func(in *v1.ProfileInput) { in.ComposeVersion = "5.8.1" },  // not mirrored
		"compose_stacks":  func(in *v1.ProfileInput) { in.ComposeStacks = []string{"web"} },
	}
	for field, mut := range bad {
		in := lifecycleProfileInput("fc-bad-" + strings.ReplaceAll(field, "_", "-"))
		mut(in)
		_, err := svc.CreateProfile(ctx, in)
		if md := fieldErr(t, err); md[field] == "" {
			t.Errorf("%s: metadata = %v", field, md)
		}
	}
	ub := validProfileInput()
	ub.DataDiskEnabled = true
	if md := fieldErr(t, func() error { _, e := svc.CreateProfile(ctx, ub); return e }()); !strings.Contains(md["data_disk_enabled"], "not supported for ubuntu") {
		t.Errorf("ubuntu metadata = %v", md)
	}
}

// T033: machine data disk, window override and wipe flag through the API,
// and the consumed wipe on the session reply.
func TestLifecycleMachineAPI(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	psvc, _ := newProfileService(t, env)
	p, err := psvc.CreateProfile(ctx, lifecycleProfileInput("fc-dd"))
	if err != nil {
		t.Fatal(err)
	}
	svc := newMachineService(t, env, &gate{enabled: true})
	_, err = svc.CreateMachine(ctx, &v1.CreateMachineRequest{Mac: "52:54:00:dd:00:01", Name: "dd1",
		ProfileId: p.Id, DataDisk: "/dev/sdb"})
	if md := fieldErr(t, err); md["data_disk"] == "" {
		t.Errorf("bad disk metadata = %v", md)
	}
	m, err := svc.CreateMachine(ctx, &v1.CreateMachineRequest{Mac: "52:54:00:dd:00:01", Name: "dd1",
		ProfileId: p.Id, DataDisk: "/dev/disk/by-id/virtio-DATA0", WindowStartOverride: "Mon 04:00"})
	if err != nil {
		t.Fatal(err)
	}
	if m.DataDisk != "/dev/disk/by-id/virtio-DATA0" || m.WindowStartOverride != "Mon 04:00" || m.WipeDataNextInstall {
		t.Errorf("create = %+v", m)
	}
	arm := true
	m, err = svc.UpdateMachine(ctx, &v1.UpdateMachineRequest{Id: m.Id, WipeDataNextInstall: &arm})
	if err != nil || !m.WipeDataNextInstall {
		t.Fatalf("arm = %+v %v", m, err)
	}
	if _, err := svc.Provision(ctx, &v1.GetMachineRequest{Id: m.Id}); err != nil {
		t.Fatalf("provision: %v", err)
	}
	m, _ = svc.GetMachine(ctx, &v1.GetMachineRequest{Id: m.Id})
	if m.WipeDataNextInstall {
		t.Error("wipe flag not consumed by provisioning")
	}
	sessions := service.NewSessionService(biz.NewSessionQueryUsecase(data.NewSessionQueryRepo(env.Data)))
	list, err := sessions.ListSessions(ctx, &v1.ListSessionsRequest{MachineId: m.Id})
	if err != nil || len(list.Sessions) != 1 || !list.Sessions[0].DataWipeRequested {
		t.Fatalf("session = %+v %v", list, err)
	}
	// Clearing the disk is refused while the wipe would be armed; arming
	// needs a disk.
	empty := ""
	m2, err := svc.CreateMachine(ctx, &v1.CreateMachineRequest{Mac: "52:54:00:dd:00:02", Name: "dd2"})
	if err != nil {
		t.Fatal(err)
	}
	if md := fieldErr(t, func() error {
		_, e := svc.UpdateMachine(ctx, &v1.UpdateMachineRequest{Id: m2.Id, WipeDataNextInstall: &arm, DataDisk: &empty})
		return e
	}()); md["wipe_data_next_install"] == "" {
		t.Errorf("arm without disk metadata = %v", md)
	}
}

// T047/T060: the preview renders the pinned Compose hash and the internal
// update server; an unpinned version only warns.
func TestLifecyclePreview(t *testing.T) {
	env := testenv.Start(t)
	ctx := context.Background()
	store := mustStore(t, env)
	pins := data.NewMediaPinRepo(env.Data)
	media := data.NewComposeMedia(store, pins)
	image := []byte("sysext")
	art, err := store.Save(ctx, &biz.Artifact{Kind: biz.ArtifactComposeSysext, Version: "5.8.1",
		Filename: biz.ComposeImageName("5.8.1")}, bytes.NewReader(image))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pins.Pin(ctx, biz.MediaPin{Kind: biz.ArtifactComposeSysext, Version: "5.8.1",
		SHA256: art.SHA256, Source: biz.PinUploaded}); err != nil {
		t.Fatal(err)
	}
	rc, err := media.Open(ctx, art)
	if err != nil {
		t.Fatal(err)
	}
	_ = rc.Close()
	svc, _ := newProfileService(t, env)
	svc.WithLifecyclePreview("http://nebraska.lan:8000/v1/update/", media)
	in := lifecycleProfileInput("fc-preview")
	in.UpdateSource = ""
	in.DataDiskEnabled = false
	p, err := svc.CreateProfile(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	// compose_version is set directly: this service has no catalog wired.
	if _, err := env.Data.Pool.Exec(ctx, `UPDATE profiles SET compose_version='5.8.1' WHERE id=$1`, p.Id); err != nil {
		t.Fatal(err)
	}
	res, err := svc.PreviewProfile(ctx, &v1.PreviewProfileRequest{Id: p.Id})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.UserData, "sha256-"+art.SHA256) || !strings.Contains(res.UserData, "SERVER=http://nebraska.lan:8000/v1/update/") {
		t.Error("preview lacks the pinned hash or the update server")
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "not mirrored") {
			t.Errorf("pinned version warned: %v", res.Warnings)
		}
	}
	if _, err := env.Data.Pool.Exec(ctx, `UPDATE profiles SET compose_version='9.9.9' WHERE id=$1`, p.Id); err != nil {
		t.Fatal(err)
	}
	res, _ = svc.PreviewProfile(ctx, &v1.PreviewProfileRequest{Id: p.Id})
	if !strings.Contains(strings.Join(res.Warnings, "|"), "compose 9.9.9 is not mirrored") {
		t.Errorf("warnings = %v", res.Warnings)
	}
}
