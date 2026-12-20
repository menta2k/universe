# Implementation Plan: Ubuntu Minimal Cloud Image Installation

**Branch**: `004-ubuntu-cloud-image` | **Date**: 2026-12-20 | **Spec**: [spec.md](./spec.md)

**Input**: Feature specification from `/specs/004-ubuntu-cloud-image/spec.md`

## Summary

A new OS family, `ubuntu_cloud`, reuses the Flatcar path up to the disk write and replaces what comes after it.

1. **Mirror and prepare** (US4). Download the dated qcow2 image, check signature and hash, convert it to a compressed raw disk in Go. Also mirror seven signed Ubuntu packages for the firewall and guest agent.
2. **Install** (US1, US5). The VM boots the mirrored Flatcar live system. Our script checks the disks, writes the image, adds packages and settings in a chroot, then keeps or formats the data disk.
3. **Configure** (US1, US6). On first boot, cloud-init reads its settings from the disk. The firewall is active before the network.
4. **Verify** (US2). A one-shot service reports the checks to the existing verification route.
5. **Operate** (US3). Profile type, preview, boot files and machine dialog in the web UI.

**First step: boot a hand-built disk in a Proxmox VM** (quickstart.md, section 1). The installer work (US1 onward) starts only when it passes. Groundwork that does not depend on the result (baseline, data model, profiles, image mirror) may go ahead.

## Technical Context

**Language/Version**: Go 1.25; TypeScript, Vue 3 and Vuetify. Unchanged.

**Primary Dependencies**: one new module, `github.com/lima-vm/go-qcow2reader` v0.8.0 (pure Go, read-only; R3). `klauspost/compress` (zstd) moves from indirect to direct. Signed package indexes use `clearsign` from the existing `ProtonMail/go-crypto`.

**Storage**: PostgreSQL migrations 0011 and 0012, a new `cloud_images` table, files in the existing artifact store. About 215 MB per image version. During preparation, the 245 MB qcow2 is also held in the temp directory; the unpacked 3.5 GB disk never is.

**Testing**: unit (goldens, validation, script harness with fake tools), integration (testcontainers, fake Ubuntu servers with test keys), Vitest, QEMU end-to-end with KVM.

**Target Platform**: the server is unchanged, the container image included. Installed systems are amd64 VMs.

**Project Type**: Web service (Go daemon + Vue SPA).

**Performance Goals**: install to SSH login under 10 minutes (SC-001). Preparation in the background, one at a time.

**Constraints**: existing install documents stay byte-identical (SC-005); no internet for the base install (SC-003); files under 800 lines, functions under 50; about 3 GB of VM memory during installation.

**Scale/Scope**: tens to hundreds of VMs, a few image versions.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | How |
|---|---|---|
| I. Declarative, reproducible | PASS | Everything comes from profile, machine and a recorded image version. A pin repeats the same image. Unpinned profiles take the newest one, as Flatcar does. |
| II. Unattended, idempotent, fail fast | PASS | All checks run before the first write. A reinstall overwrites every block of the system disk. A failure never restarts into a half-written disk. |
| III. Test-first, three tiers, verification | PASS, with a condition | Every tier is planned and first-boot verification is required. The end-to-end tests need a KVM host, which the current development machine isn't. The feature isn't done until they have run. |
| IV. Secure by default, verified media | PASS | Signature and hash for the image, the full archive chain for packages. Keys-only SSH, firewall before the network, no default password, single-use tokens. The password hash is stored root-only. |
| V. Observability | PASS | Each step is an event with machine, session and image version. Failures carry a reason code and the log tail. |
| Distro-native installation | **Justified** | See Complexity Tracking. |
| HTTPS where supported | Justified, inherited | The boot listener is plain HTTP, as in 002 and 003. The installer checks hashes. |

**Post-design re-check**: PASS. The new machine-facing routes are read-only and serve public files. No endpoint accepts new data from machines. The spec's FR-001 to FR-033 are each covered by data-model.md or a contract.

## Project Structure

### Documentation (this feature)

```text
specs/004-ubuntu-cloud-image/
├── spec.md, plan.md, research.md, data-model.md, quickstart.md
├── contracts/admin-api.md, contracts/boot-protocols.md
├── checklists/requirements.md
└── tasks.md                     # created by /speckit-tasks
```

### Source Code (repository root)

```text
backend/
├── api/netboot/v1/              # profile.proto, artifact.proto: new fields and calls
├── internal/biz/
│   ├── osfamily.go              # + ubuntu_cloud
│   ├── cloudimage.go            # NEW: validation, versions, data_mount, required checks
│   ├── profile.go, session.go   # branch by family; session keeps image_version
│   └── artifact*.go             # new kinds, in-use rules
├── internal/data/
│   ├── migrations/0011_…, 0012_…
│   └── cloud_image_repo.go      # NEW
├── internal/conf/conf.go        # boot_files.cloud_image
├── internal/netboot/
│   ├── shellkit/                # NEW: diskid and preflight templates, moved unchanged
│   ├── ignition/                # uses shellkit; output byte-identical
│   ├── cloudimage/              # NEW: seed, network, hardening, data disk, preview,
│   │   └── scripts/             #      install.sh, commands.sh, verify.sh
│   ├── bootfiles/
│   │   ├── cloudimage.go        # NEW: download, verify, state
│   │   ├── qcow2.go             # NEW: guarded conversion to raw.zst
│   │   ├── aptmirror.go         # NEW: signed index, package set, dependency check
│   │   └── ubuntu_*_key.asc     # NEW: pinned keys
│   └── bootsrv/cloudimage.go    # NEW: boot script, install config, file routes
├── internal/service/            # mapping and new calls
└── tests/integration/cloudimage_*_test.go, tests/e2e/cloudimage_test.go

frontend/src/
├── components/CloudImageFields.vue, CloudImageCard.vue    # NEW
├── components/ProfileEditor.vue, MachineLifecycleFields.vue, SessionTimeline.vue
└── pages/BootFilesPage.vue, utils/profileForm.ts, api/types.ts

docs/                            # install type comparison, Proxmox VM settings, data disk
deploy/proxmox/install-guest.sh  # option to enable cloud images on a new Universe VM
```

**Structure Decision**: the same layout as 002 and 003. The new family gets its own render package instead of more branches in `ignition` or `autoinstall`, so existing output can't change by accident.

## Delivery order

| # | Part | Result | Spec |
|---|---|---|---|
| 0 | Real boot test in Proxmox | go or no-go | R12 |
| 1 | Goldens of all existing documents, then the `shellkit` move | safety net for SC-005 | FR-002 |
| 2 | Data model, profile validation, API | profiles can be saved | US3 |
| 3 | Image and package mirror | files reach `ready` | US4 |
| 4 | Renderer, install script, boot routes | a VM installs | US1 |
| 5 | First-boot verification | **first usable version** | US2 |
| 6 | Data disk | data survives reinstalls | US5 |
| 7 | Packages and commands | | US6 |
| 8 | Web UI, docs, installer option | | US3, FR-026 |
| 9 | End-to-end runs, security review | ready to release | SC-001 to SC-010 |

Parts 3 and 8 don't depend on each other and can overlap once part 2 is done.

## Risks

| Risk | Handling |
|---|---|
| The image behaves differently in a real VM than in the container test | Part 0, before any other work |
| Wrong disk erased | Checks before the first write, whole-disk check, data disk handled last, tests with several disks |
| Ubuntu changes the image layout or a package's dependencies | Checked while preparing; the previous version stays in use |
| A hostile or broken qcow2 | Signature first, then guards against external files and large sizes |
| After the install, the VM boots from the network again | Already handled: without an active session the boot script exits and the VM starts from its disk |

## Complexity Tracking

| Violation | Why Needed | Simpler Alternative Rejected Because |
|-----------|------------|-------------------------------------|
| Writing an image instead of running the distribution's installer ("no post-hoc imaging hacks") | The image is built, signed and published by Ubuntu to be deployed this way, and cloud-init is its own configuration method. We don't capture or modify a system of our own. What we add are signed Ubuntu packages and settings files. | The installer's minimal variant (about 380 packages plus kernel and SSH) is larger. It remains an option for physical servers. |
| New dependency `go-qcow2reader` | Ubuntu publishes this image only as qcow2. | `qemu-img` isn't in our container image and would be another package on the server. |
| Packages installed by the installer, not by cloud-init | The firewall must be active before the first network connection and without internet. | With cloud-init, the VM would be on the network first, and the install would depend on a package server. |
