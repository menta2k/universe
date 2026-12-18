package biz

import (
	"context"
	"errors"
	"testing"
)

const dataDiskPath = "/dev/disk/by-id/virtio-DATA0"

// lifecycleMachineUC wires a machine usecase whose session repo consumes
// the wipe flag, plus a data-disk Flatcar profile "dd" and a plain one "fc".
func lifecycleMachineUC(t *testing.T) (*MachineUsecase, *fakeMachineRepo, *fakeSessionRepo, *fakeEventRepo) {
	t.Helper()
	machines, sessions, profiles := newFakeMachineRepo(), newFakeSessionRepo(), newFakeProfileRepo()
	sessions.machines = machines
	keys := []string{"ssh-ed25519 AAAA k"}
	profiles.byID["dd"] = &Profile{ID: "dd", Version: 1, OSFamily: OSFlatcar, Release: "stable",
		InstallDisk: "/dev/disk/by-id/virtio-OS0", DataDiskEnabled: true, SSHAuthorizedKeys: keys}
	profiles.byID["fc"] = &Profile{ID: "fc", Version: 1, OSFamily: OSFlatcar, Release: "stable",
		WindowStart: "Thu 04:00", WindowLength: "2h", SSHAuthorizedKeys: keys}
	ev := &fakeEventRepo{}
	uc := NewMachineUsecase(machines, sessions, profiles, &fakeGate{enabled: true},
		NewEventRecorder(ev, &fakePublisher{}, testLogger()), testLogger())
	return uc, machines, sessions, ev
}

func register(t *testing.T, uc *MachineUsecase, in RegisterInput) *Machine {
	t.Helper()
	if in.MAC == "" {
		in.MAC, in.Name = "52:54:00:dd:00:01", "dd1"
	}
	m, err := uc.Register(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func countPhase(ev *fakeEventRepo, p Phase) (n int, last Event) {
	for _, e := range ev.stored {
		if e.Phase == p {
			n, last = n+1, e
		}
	}
	return n, last
}

func TestMachineDataDiskValidation(t *testing.T) {
	uc, _, _, _ := lifecycleMachineUC(t)
	for _, bad := range []string{"/dev/sdb", "/dev/disk/by-id/../sda", "/dev/disk/by-id/a b"} {
		_, err := uc.Register(context.Background(), RegisterInput{MAC: "52:54:00:dd:00:09", Name: "x", DataDisk: bad})
		if fieldErrors(t, err)["data_disk"] == "" {
			t.Errorf("%q accepted", bad)
		}
	}
	m := register(t, uc, RegisterInput{DataDisk: dataDiskPath})
	bad := "/dev/sdc"
	if _, err := uc.Update(context.Background(), m.ID, MachineUpdate{DataDisk: &bad}); fieldErrors(t, err)["data_disk"] == "" {
		t.Error("update accepted /dev/sdc")
	}
}

func TestArmWipe(t *testing.T) {
	ctx := WithActor(context.Background(), "alice")
	uc, _, _, ev := lifecycleMachineUC(t)
	plain := register(t, uc, RegisterInput{MAC: "52:54:00:dd:00:02", Name: "plain"})
	yes := true
	if _, err := uc.Update(ctx, plain.ID, MachineUpdate{WipeDataNextInstall: &yes}); fieldErrors(t, err)["wipe_data_next_install"] == "" {
		t.Error("wipe armed without a data disk")
	}
	m := register(t, uc, RegisterInput{DataDisk: dataDiskPath})
	if _, err := uc.Update(ctx, m.ID, MachineUpdate{WipeDataNextInstall: &yes}); err != nil {
		t.Fatal(err)
	}
	// Arming again (true -> true) records nothing more.
	if _, err := uc.Update(ctx, m.ID, MachineUpdate{WipeDataNextInstall: &yes}); err != nil {
		t.Fatal(err)
	}
	n, e := countPhase(ev, PhaseDataWipeArmed)
	if n != 1 || e.Detail["triggered_by"] != "alice" || e.Detail["data_disk"] != dataDiskPath || e.MachineMAC != m.MAC {
		t.Errorf("armed events = %d, last %+v", n, e)
	}
	// Clearing the data disk disarms the wipe.
	empty := ""
	got, err := uc.Update(ctx, m.ID, MachineUpdate{DataDisk: &empty})
	if err != nil || got.WipeDataNextInstall {
		t.Errorf("clearing disk kept wipe: %+v %v", got, err)
	}
}

// M2: a wipe armed for one disk never carries over to another; arming it
// explicitly with the new disk records a fresh armed event naming that disk.
func TestWipeFollowsDisk(t *testing.T) {
	ctx := WithActor(context.Background(), "alice")
	uc, _, _, ev := lifecycleMachineUC(t)
	m := register(t, uc, RegisterInput{DataDisk: dataDiskPath})
	yes, other := true, "/dev/disk/by-id/virtio-DATA1"
	if _, err := uc.Update(ctx, m.ID, MachineUpdate{WipeDataNextInstall: &yes}); err != nil {
		t.Fatal(err)
	}
	got, err := uc.Update(ctx, m.ID, MachineUpdate{DataDisk: &other})
	if err != nil || got.WipeDataNextInstall {
		t.Fatalf("changing the disk kept the wipe: %+v %v", got, err)
	}
	if _, err := uc.Update(ctx, m.ID, MachineUpdate{WipeDataNextInstall: &yes}); err != nil {
		t.Fatal(err)
	}
	back := dataDiskPath
	got, err = uc.Update(ctx, m.ID, MachineUpdate{DataDisk: &back, WipeDataNextInstall: &yes})
	if err != nil || !got.WipeDataNextInstall {
		t.Fatalf("explicit re-arm with a new disk: %+v %v", got, err)
	}
	n, e := countPhase(ev, PhaseDataWipeArmed)
	if n != 3 || e.Detail["data_disk"] != dataDiskPath {
		t.Errorf("armed events = %d, last %+v", n, e)
	}
}

func TestProvisionDataDiskChecks(t *testing.T) {
	ctx := context.Background()
	uc, _, _, _ := lifecycleMachineUC(t)
	none := register(t, uc, RegisterInput{MAC: "52:54:00:dd:00:03", Name: "nodisk", ProfileID: "dd"})
	if _, err := uc.Provision(ctx, none.ID); fieldErrors(t, err)["data_disk"] == "" {
		t.Error("provisioned a data-disk profile without data_disk")
	}
	same := register(t, uc, RegisterInput{MAC: "52:54:00:dd:00:04", Name: "same", ProfileID: "dd",
		DataDisk: "/dev/disk/by-id/virtio-OS0"})
	if _, err := uc.Provision(ctx, same.ID); fieldErrors(t, err)["data_disk"] != "must differ from install_disk" {
		t.Errorf("same disk: %v", err)
	}
	ok := register(t, uc, RegisterInput{MAC: "52:54:00:dd:00:05", Name: "ok", ProfileID: "dd", DataDisk: dataDiskPath})
	if _, err := uc.Provision(ctx, ok.ID); err != nil {
		t.Errorf("valid provision: %v", err)
	}
}

func TestProvisionConsumesWipe(t *testing.T) {
	ctx := WithActor(context.Background(), "bob")
	uc, machines, sessions, ev := lifecycleMachineUC(t)
	m := register(t, uc, RegisterInput{ProfileID: "dd", DataDisk: dataDiskPath})
	yes := true
	if _, err := uc.Update(ctx, m.ID, MachineUpdate{WipeDataNextInstall: &yes}); err != nil {
		t.Fatal(err)
	}
	armed, err := uc.Provision(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	sess, _ := sessions.GetByID(ctx, armed.ActiveSessionID)
	if !sess.DataWipeRequested || machines.byID[m.ID].WipeDataNextInstall {
		t.Errorf("wipe not consumed: session=%v machine=%v", sess.DataWipeRequested, machines.byID[m.ID].WipeDataNextInstall)
	}
	n, e := countPhase(ev, PhaseDataWipeConsumed)
	if n != 1 || e.Detail["triggered_by"] != "bob" || e.Detail["session_id"] != sess.ID || e.SessionID != sess.ID {
		t.Errorf("consumed events = %d, last %+v", n, e)
	}
	// The next session does not wipe.
	if _, err := uc.Cancel(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	again, err := uc.Provision(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s2, _ := sessions.GetByID(ctx, again.ActiveSessionID); s2.DataWipeRequested {
		t.Error("second session wipes again")
	}
	if n, _ := countPhase(ev, PhaseDataWipeConsumed); n != 1 {
		t.Errorf("consumed recorded %d times", n)
	}
}

// T036 (FR-009): the per-machine window start override.
func TestMachineWindowOverride(t *testing.T) {
	uc, _, _, _ := lifecycleMachineUC(t)
	for i, v := range []string{"Thu 04:00", "04:00", ""} {
		mac := []string{"52:54:00:dd:01:01", "52:54:00:dd:01:02", "52:54:00:dd:01:03"}[i]
		if _, err := uc.Register(context.Background(), RegisterInput{MAC: mac, Name: "w" + string(rune('a'+i)),
			WindowStartOverride: v}); err != nil {
			t.Errorf("%q rejected: %v", v, err)
		}
	}
	for _, v := range []string{"4:00", "Thux 04:00"} {
		_, err := uc.Register(context.Background(), RegisterInput{MAC: "52:54:00:dd:01:09", Name: "bad", WindowStartOverride: v})
		if fieldErrors(t, err)["window_start_override"] == "" {
			t.Errorf("%q accepted", v)
		}
	}
	m := register(t, uc, RegisterInput{MAC: "52:54:00:dd:01:04", Name: "wo"})
	bad := "25:00"
	if _, err := uc.Update(context.Background(), m.ID, MachineUpdate{WindowStartOverride: &bad}); !errors.As(err, new(*ValidationError)) {
		t.Errorf("update accepted %q: %v", bad, err)
	}
}
