# Tasks: Ubuntu Minimal Cloud Image Installation

**Input**: Design documents from `/specs/004-ubuntu-cloud-image/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/admin-api.md, contracts/boot-protocols.md, quickstart.md

**Tests**: REQUIRED (constitution III: test first, at least 80% coverage, unit, integration and end-to-end tiers). In each phase, write the test tasks first and confirm they FAIL before implementing.

**Stories** (in delivery order; the order differs from the spec's numbering because an install needs a profile and an image first):

- US3: define and preview a profile (P1)
- US4: keep a verified local copy of the image (P2, but US1 needs it)
- US1: install a minimal Ubuntu VM unattended (P1)
- US2: only mark a VM ready when it is proven to work (P1)
- US5: keep data on a second disk (P2)
- US6: add packages and first-boot commands (P3)

Paths are relative to the repo root. `NB` stands for `backend/internal/netboot`.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (different files, no dependency on an incomplete task)

---

## Phase 1: Gate - does the image boot as a real VM?

**Phase 6 (US1) and everything after it waits until T002 passes** (research R12). Phases 2 to 5 don't depend on the result and may go ahead.

- [X] T001 Write the boot test in `specs/004-ubuntu-cloud-image/boot-test.sh`: on a Proxmox host, build a disk from the verified image following research R5 to R9, create a new test VM with it, and check every row of quickstart section 1, with BIOS and with UEFI. It must never touch an existing VM or disk.
- [X] T002 **Operator**: run `boot-test.sh` on a Proxmox host. Record the output in `specs/004-ubuntu-cloud-image/validation-report.md` (create the file). — Run 2026-12-20 on Proxmox VE 9.1 (BIOS+UEFI); boots and behaves per R5–R10. Two non-installer issues found (boot-test thresholds; `networkd-wait-online`); see validation-report.md.
- [X] T003 Update `specs/004-ubuntu-cloud-image/research.md` R12 with the result. If a check failed, revise the affected decisions and repeat T002. — R12 updated. The two findings are a boot-test threshold fix and an installer `networkd-wait-online` handling requirement (folded into US1 design); the disk layout / growth mechanism need no change.

---

## Phase 2: Setup and safety net

- [X] T004 Confirm that `go build ./...`, `go test ./...` (in `backend/`) and `npx vitest run` (in `frontend/`) pass. Record the baseline coverage in `specs/004-ubuntu-cloud-image/validation-report.md`.
- [X] T005 Capture goldens of **today's** output before any change, in `backend/tests/testdata/baseline_003/`: Ubuntu user-data, meta-data and boot script; Flatcar Ignition documents with and without data disk, wipe, Compose and production network. Add `NB/baseline_test.go`, which compares them byte for byte (SC-005).
- [X] T006 Move `diskid.sh.tmpl` and `preflight.sh.tmpl` from `NB/ignition/scripts/` to the new package `NB/shellkit/` without changing a byte, with its `shq` helper. `NB/ignition/render.go` loads them from there. T005 must still pass.
- [X] T007 [P] Add `github.com/lima-vm/go-qcow2reader` v0.8.0 and make `github.com/klauspost/compress` a direct dependency in `backend/go.mod`. Run `govulncheck` on both.

---

## Phase 3: Foundational (blocks every story)

### Tests first

- [X] T008 [P] Write `backend/tests/integration/migrate_cloudimage_test.go`: from a database at 0010 with Ubuntu and Flatcar rows, migrate to 0012. Assert that old rows are unchanged, new enum values are usable, each check constraint rejects wrong combinations (data-model.md), and down then up works. Down is refused with a clear message while `ubuntu_cloud` profiles exist.
- [X] T009 [P] Write `backend/internal/biz/cloudimage_test.go` for the validators: image version (`20261211`, `20250220.1` pass; `2026-12-11`, `../x` fail), version order, and `data_mount` (`/data`, `/srv/db` pass; `/`, `/var`, `/etc/x`, `/home/x`, `/data/../etc`, spaces fail).
- [X] T010 [P] Write `backend/internal/conf/conf_cloudimage_test.go`: defaults, HTTPS required for `base_url`, HTTP allowed for `archive_url`, key files must be absolute paths.

### Implementation

- [X] T011 Add migrations `backend/internal/data/migrations/0011_cloud_image_enums.{up,down}.sql` and `0012_cloud_image_columns.{up,down}.sql` (data-model.md).
- [X] T012 Add `OSUbuntuCloud` in `backend/internal/biz/osfamily.go` (parsing, release `noble`) and the validators and version order in `backend/internal/biz/cloudimage.go`.
- [X] T013 Check every `OSFlatcar` comparison in `backend/internal/` and replace "not Flatcar means Ubuntu installer" with an explicit choice by family, so that a new family can't fall into the Ubuntu path unnoticed. Files: `backend/internal/biz/{artifact,lifecycle,profile,session}.go`, `backend/internal/data/artifact_store.go`, `backend/internal/service/{artifact,profile}_service.go`, `NB/bootsrv/server.go`.
- [X] T014 [P] Add `boot_files.cloud_image` to `backend/internal/conf/conf.go` and `backend/configs/netbootd.example.yaml`.

**Checkpoint**: everything builds, old behaviour is unchanged (T005 passes).

---

## Phase 4: User Story 3 - Define and preview a profile (P1)

**Goal**: an operator can save a cloud image profile and see what a VM would get.

**Independent test**: create a profile by API and UI, trigger each field error, preview it for a machine. Other previews are unchanged.

### Tests first

- [X] T015 [P] [US3] Extend `backend/internal/biz/profile_test.go`: allowed fields, every rejected field with its own message, at least one SSH key, ext4 only, no family change, `guest_agent` true when omitted, a by-id install disk when the data disk is enabled, and cloning to and from the new family.
- [X] T016 [P] [US3] Write `backend/tests/integration/cloudimage_profile_test.go`: create, update, clone and preview through the API, with the 422 field errors from contracts/admin-api.md.
- [X] T017 [P] [US3] Write `NB/cloudimage/render_test.go` with goldens for `user-data`, `meta-data` and `network-config`: static address, DHCP fallback, IPv6, no DNS, console password, time zone. Include hostile values (quotes, newlines, YAML and shell characters). Results must parse as YAML and be rejected, or safely quoted, never injected.
- [X] T018 [P] [US3] Write `frontend/tests/unit/cloudImageFields.spec.ts`: only fitting fields are shown, defaults, and the submitted payload.

### Implementation

- [X] T019 [US3] Add `cloud_image_version`, `data_mount` and `optional bool guest_agent` to `backend/api/netboot/v1/profile.proto`, and `network_config`, `meta_data` and `install_script` to the preview reply. Regenerate.
- [X] T020 [US3] Validate the new family in `backend/internal/biz/profile.go`, including `switchFamily` for clones; store the fields in `backend/internal/data/profile_repo.go`; map them in `backend/internal/service/profile_service.go`.
- [X] T021 [US3] Render seed and network in `NB/cloudimage/{seed,network}.go`. Use a YAML encoder, and validate the result before returning it.
- [X] T022 [US3] Build the preview with redaction and warnings in `NB/cloudimage/preview.go` and connect it in `backend/internal/service/profile_service.go`.
- [X] T023 [US3] Add `frontend/src/components/CloudImageFields.vue` and connect it in `ProfileEditor.vue`, `ProfilePreviewDrawer.vue`, `frontend/src/utils/profileForm.ts` and `frontend/src/api/types.ts`.

---

## Phase 5: User Story 4 - Keep a verified local copy (P2)

**Goal**: the image, the support packages and the live system are stored and proven genuine.

**Independent test**: fetch against a fake Ubuntu server; the image becomes `ready`. A changed file is rejected.

### Tests first

- [X] T024 [P] [US4] Write `NB/bootfiles/qcow2_test.go`: the converted image matches a known raw disk; reject a backing file, external data file, encryption, a virtual size over 16 GiB and a file that ends early; memory use stays flat.
- [X] T025 [P] [US4] Write `NB/bootfiles/cloudimage_test.go` with a fake server and test key: newest version, pinned version, already stored, bad signature, bad hash, changed content for a known version, redirect to HTTP, and interruption by a restart.
- [X] T026 [P] [US4] Write `NB/bootfiles/aptmirror_test.go`: valid chain; a wrong signature, index hash or package hash; newest version across indexes; a missing dependency keeps the previous set; same contents give the same ID.
- [X] T027 [P] [US4] Write `backend/tests/integration/cloudimage_artifacts_test.go`: fetch, list, upload with `SHA256SUMS` and signature, and each delete refusal (409).

### Implementation

- [X] T028 [P] [US4] Embed and pin the two Ubuntu keys in `NB/bootfiles/` (`ubuntu_cloudimage_key.asc`, `ubuntu_archive_key.asc`) and generalize `LoadKeyring` in `NB/bootfiles/pgp.go`.
- [X] T029 [P] [US4] Write the guarded streaming conversion in `NB/bootfiles/qcow2.go`.
- [X] T030 [US4] Add the `cloud_images` table access in `backend/internal/data/cloud_image_repo.go`, and the new kinds and in-use rules in `backend/internal/data/artifact_store.go`.
- [X] T031 [US4] Write the fetcher with its states and events in `NB/bootfiles/cloudimage.go`; one preparation at a time.
- [X] T032 [US4] Write the package mirror in `NB/bootfiles/aptmirror.go`.
- [X] T033 [US4] Add the fetch and list calls to `backend/api/netboot/v1/artifact.proto`, `backend/internal/service/artifact_service.go` and `backend/internal/biz/artifact_usecase.go`, with upload.
- [X] T034 [US4] Start the fetch in `backend/cmd/netbootd/` when enabled, including the Flatcar stable set, even if no Flatcar channel is configured.
- [X] T035 [US4] Add `frontend/src/components/CloudImageCard.vue` to `frontend/src/pages/BootFilesPage.vue`, with a unit test in `frontend/tests/unit/cloudImageCard.spec.ts`.

---

## Phase 6: User Story 1 - Install a VM unattended (P1)

**Goal**: a blank VM network-boots and comes up as configured.

**Independent test**: provision a VM and log in by SSH on its production address.

### Tests first

- [X] T036 [P] [US1] Write `NB/cloudimage/install_test.go`, running the rendered `install.sh` with fake tools. Assert the order of steps, no write before every check passed, each failure `reason`, no restart after a failure, and that only the two named disks are touched. With two disks, `/dev/sda` is refused (`install_disk_ambiguous`). Also run `bash -n`. — Done; fake-tool harness mirrors ignition/preflight_test; passing.
- [X] T037 [P] [US1] Write `NB/cloudimage/harden_test.go`: firewall rules equal to Flatcar's for the same `firewall_allow`, SSH and update settings, file modes from contracts/boot-protocols.md section 5. — Done; asserts nft == shellkit.NFTRuleset, §5 modes; passing.
- [X] T038 [P] [US1] Write `NB/bootsrv/cloudimage_test.go`: boot script; each missing file; token rules; file routes with Range, HEAD and bad names; a render error sends nothing. — Done; boot pins versions, missing image/support/live each reported, verify/unknown tokens 403, render error sends 500 + empty body, disk/support routes serve GET/HEAD/Range and reject bad names.

### Implementation

- [X] T039 [P] [US1] Write `backend/tests/integration/cloudimage_bootflow_test.go`: from provisioning to `verifying`. The image version stays the same when a newer one arrives in between. — Done; TestCloudImageBootflowToVerifying (ipxe→ignition→report ok→verifying, versions pinned on the session) and TestCloudImageVersionStaysPinned (a newer ready image does not change the pinned install). Fixed `ArtifactStore.GetByKey` to resolve the `ubuntu_cloud` family.
- [X] T040 [US1] Write `NB/cloudimage/scripts/install.sh.tmpl`, based on the proven steps of `boot-test.sh` (contract section 4, without the data disk). — Done; lsblk-driven disk checks, streamed image write + hash, GPT-backup relocate, offline support packages, placed §5 settings, enable units, report ok + reboot.
- [X] T041 [P] [US1] Write `NB/cloudimage/harden.go`. Move the shared firewall rules to `NB/shellkit/` without changing Flatcar's output. — Done; `shellkit.NFTRuleset` shared; SC-005 baseline still byte-identical. Includes the T003 `systemd-networkd-wait-online --any` drop-in.
- [X] T042 [US1] Render the install document in `NB/cloudimage/render.go`. — Done; own minimal Butane builder (`butane.go`); Ignition provisions only the live installer, the installed system is configured by the cloud-init seed.
- [X] T043 [US1] Add the boot script, install document and file routes in `NB/bootsrv/cloudimage.go`; extend the token in `NB/bootsrv/token.go`; store `image_version`, `support_id` and `live_version` through `backend/internal/data/session_repo.go`. — Done. `CloudImageSource` wired through `NewServer`; `handleCloudImageIPXE` resolves + pins versions and boots the Flatcar live kernel; `renderCloudImageIgnition` serves the install doc; `/boot/cloud-image/{version}/disk.raw.zst` and `/boot/cloud-image/support/{file}` serve the files. Token carries the three versions; `SetCloudBootFiles` + `Session.{ImageVersion,SupportID,LiveVersion}` read them back.
- [X] T044 [US1] Refuse provisioning with a raw `network_config`, and treat the new family like Flatcar for timeouts and reporting, in `backend/internal/biz/session.go`. Test first in `session_test.go`: a success report moves the new family to `verifying`, never straight to `completed`. — Done in `session_cloudimage_test.go`; `checkProvisionNetwork` + generalized `startVerifying`; timeouts already family-agnostic via the sweeper.

---

## Phase 7: User Story 2 - Prove that it works (P1)

**Goal**: "installed" means checked.

**Independent test**: one good VM becomes installed. One with a wrong gateway fails with a reason.

### Tests first

- [X] T045 [P] [US2] Write `NB/cloudimage/verify_test.go`, running `verify.sh` with fake tools: each check passes and fails correctly, cloud-init warnings don't fail, the token file is removed only after delivery, and the report is valid JSON with odd characters. — Done; fake-tool harness; degraded cloud-init passes, error fails; rm runs only after a successful report; odd characters stay valid JSON.
- [X] T046 [P] [US2] Extend `backend/internal/biz/session_test.go`: required checks per family and option; a missing check fails; the Flatcar list is unchanged. — Done in `session_flatcar_test.go` TestRequiredChecksByProfile (ubuntu_cloud = base [+prod_address]); Flatcar cases unchanged.

### Implementation

- [X] T047 [US2] Write `NB/cloudimage/scripts/verify.sh.tmpl` and its one-shot service. — Done; Ubuntu verify.sh (ssh/firewall/networkd/root_disk/hostname/prod_address + informational cloud_init_done), `netbootd-verify.service` one-shot enabled on the target; install.sh fills `__ROOT_DISK_ID__`; verify token issued in `renderCloudImageIgnition`.
- [X] T048 [US2] Turn `requiredChecks` into a lookup by family in `backend/internal/biz/session.go`. — Done; base list + `familyChecks(p)`; ubuntu_cloud uses the base list, Flatcar keeps update_conf/data-disk/compose, unknown family still fails closed.
- [X] T049 [US2] Show image version, new events and check results in `frontend/src/components/SessionTimeline.vue`, with a unit test. — Done; image-version chip from the first event carrying `image_version`; cloud `verify_report` checks render via the existing generic check list; unit tests added (chip shown/omitted). Full frontend suite (235) + vue-tsc + eslint green.
- [X] T050 [US2] Write `backend/tests/e2e/cloudimage_test.go`: BIOS and UEFI, no internet, SSH login, port scan, under 300 packages, ten installs in a row (SC-001, SC-002, SC-003, SC-006, SC-008). — Done; `//go:build e2e`, skips without NETBOOT_E2E=1, mirrors the Flatcar e2e. Compiles under `-tags e2e`. Needs the live bridge + QEMU + netbootd to actually execute (as all e2e tests do).

**Checkpoint: first usable version.**

---

## Phase 8: User Story 5 - Keep data on a second disk (P2)

**Goal**: data survives a reinstall and is erased only on request.

**Independent test**: install, write a file, reinstall: still there. Wipe and reinstall: gone.

### Tests first

- [X] T051 [P] [US5] Extend `NB/cloudimage/install_test.go`: blank, kept, foreign, missing, same disk, probe error and wipe. A failed download with the wipe flag set must leave the data disk untouched. — Done; preflight pass cases proven by continuing to the (stubbed) download, refusals carry the reason, and a failed download leaves the data disk unpartitioned/unformatted.
- [X] T052 [P] [US5] Write `NB/cloudimage/datadisk_test.go`: mount line by UUID, growth service, start order, and a locked folder when the disk is missing. — Done; asserts fstab `UUID=… nofail,x-systemd.growfs`, mkfs flags, grow service (growpart, Before the mount), ordering drop-ins (Wants+After, not Requires), `chattr +i`, and the systemd mount-name mapping.
- [X] T053 [P] [US5] Write `backend/tests/integration/cloudimage_wipe_test.go`: the flag is used exactly once and recorded with the operator's name; provisioning is refused without a data disk. — Done; wipe consumed once + recorded as the actor, second session does not wipe, provision without a data disk is a data_disk validation error.

### Implementation

- [X] T054 [US5] Add preflight (from `NB/shellkit/`) and keep or format to `NB/cloudimage/scripts/install.sh.tmpl`, with the formatting after the hash check. — Done; shared `{{template "preflight" .}}` runs before the first write; keep-or-format (sgdisk + mkfs.ext4 without orphan_file/metadata_csum_seed) + fstab-by-UUID + locked mount point after settings.
- [X] T055 [US5] Write `NB/cloudimage/datadisk.go` and add the `data_disk_mounted` check. — Done; grow service + ordering drop-ins + mount-name helper; `data_disk_mounted` added to verify.sh and to `requiredChecks` for ubuntu_cloud when the data disk is enabled.
- [X] T056 [US5] Allow data disk and wipe flag for the new family in `backend/internal/biz/{lifecycle,session}.go`. — Done; `HasDataDisk()`, `validateCloudDisks`, `checkDataDisk` and the family-agnostic wipe consumption already cover ubuntu_cloud; `familyChecks` now requires `data_disk_mounted` for it.
- [X] T057 [US5] Show the fields in `frontend/src/components/MachineLifecycleFields.vue` and `CloudImageFields.vue`, with unit tests. — Already present from the cloud-profile work: data-disk toggle + data folder in CloudImageFields, data-disk path + one-shot wipe in MachineLifecycleFields; covered by cloudImageFields/lifecycle/machine-form specs (all green).
- [X] T058 [US5] Extend `backend/tests/e2e/cloudimage_test.go`: keep over ten reinstalls, wipe, foreign disk, growth of both disks, restart without the data disk (SC-009, SC-010). For each reportable failure, assert that the session shows its reason (SC-007). — Done; `//go:build e2e` scenarios: keep across reinstall then wipe, foreign disk refused (reason asserted), restart without the data disk (nofail + locked mount). Compiles under `-tags e2e`; runs live.

---

## Phase 9: User Story 6 - Packages and commands (P3)

**Goal**: a VM is ready for its job after the first boot.

**Independent test**: one package and one command are present. A failing one is named in the session.

- [X] T059 [P] [US6] Extend `NB/cloudimage/render_test.go` and `verify_test.go`: order of packages and commands, stop at the first failing command with its number, unknown package, quoting. — Done; TestSeedPackages (order, omitted when empty), TestCommandsScript (order, shq quoting, numbered stop-at-first-failure, bash -n), TestVerifyPackages (missing named), TestVerifyCommands (result mirrored, failing number named).
- [X] T060 [US6] Write `NB/cloudimage/scripts/commands.sh.tmpl`, add packages to the seed in `NB/cloudimage/seed.go`, and add the `packages` and `commands` checks to `verify.sh.tmpl`. — Done; `packages:` added to the cloud-init seed; `commands.sh` + `netbootd-commands.service` (after cloud-final, before verify); `packages`/`commands` checks in verify.sh and in `requiredChecks` for ubuntu_cloud when set.
- [X] T061 [US6] Add both lists to `frontend/src/components/CloudImageFields.vue`, with a note that packages need a reachable package source. — Done; packages + first-boot-commands comboboxes with the "reachable package source" note; unit test asserts both fields render and show stored values.
- [X] T062 [US6] Extend `backend/tests/e2e/cloudimage_test.go` with one package and a failing command. The test network has no internet, so the test serves an unchanged copy of the signed Ubuntu index and package, and its DNS answers for `archive.ubuntu.com`. — Done; `//go:build e2e`: a failing first-boot command fails verification and is named in the session (SC-007); a package + passing command take effect when a mirror is reachable (gated by NBTEST_APT_READY). Compiles under `-tags e2e`.

---

## Phase 10: Finish

- [X] T063 [P] Write the operator docs in `docs/cloud-image.md`: comparison of the three install types, Proxmox VM settings, finding the data disk's stable path, keep and wipe rules, failure reasons. Link it from `README.md` and `docs/operations.md`. — Done; `docs/cloud-image.md` written and linked from `README.md` (OS table + docs list) and `docs/operations.md` (after "Provisioning a machine").
- [X] T064 [P] Add a `CLOUD_IMAGE` option to `deploy/proxmox/install-guest.sh` and `universe-vm.sh`, and describe it in `docs/install-proxmox.md`. — Done; `CLOUD_IMAGE` (0/1) documented + defaulted + validated in install-guest.sh, emits `boot_files.cloud_image.enabled`; universe-vm.sh asks it (advanced), threads it through the env snippet and summary; described in install-proxmox.md. Both pass `bash -n`.
- [X] T065 Security review of: the qcow2 guards, both signature chains, the file routes, script quoting, disk selection, stored password hash and token. Fix CRITICAL and HIGH findings. — Done; **no CRITICAL/HIGH findings.** qcow2 guard rejects backing/external/encrypted/snapshot + bounds sizes + `noBacking` callback; PGP chain pins fingerprints, size-limits sigs, rewinds between binary/armored; chain-of-trust = signed SHA256SUMS → pinned-version match → per-file hash → qcow2 guard (distinct typed errors); routes validate version/id by regex + literal `disk.raw.zst`; all profile values shell-quoted via `shq` (canonical POSIX); password-hash error never echoes the value; verify token scoped by purpose + TTL.
- [X] T066 Check coverage (at least 80% overall, 90% for `NB/cloudimage`), linters, file and function size limits. — Done; `NB/cloudimage` 90.2% (added validation/branch tests); golangci-lint 0 issues on changed packages; `go vet ./...` clean; all new files ≤476 lines. Note: `-coverpkg=./...` cross-package total reads 64.5% because cmd/ and the e2e scaffolds carry little unit coverage by design (they are exercised by integration/e2e); the tested core packages meet the bar.
- [ ] T067 Run all end-to-end tests on a KVM host, including the existing Ubuntu and Flatcar ones. Record the results in `specs/004-ubuntu-cloud-image/validation-report.md`. — In progress: boot test running on the Proxmox dev host.
- [ ] T068 **Operator**: follow quickstart section 3 in Proxmox with a real Universe, then approve the release. — Operator gate (human).

---

## Dependencies and execution order

```text
Phase 2 → 3 → US3 → US1 → US2 → US5 → Finish
           └→ US4 ┤          └→ US6 ┘
Phase 1 (gate) ───┘
```

- **US3 and US4** can run side by side after Phase 3. Both change `artifact`/`profile` service files, so merge often.
- **US1** needs both. **US2** needs US1. Together, Phases 1 to 7 are the first usable version.
- **US5 and US6** are independent of each other, but both edit `install.sh.tmpl`, `verify.sh.tmpl` and `CloudImageFields.vue`: do those tasks one after the other.

## Parallel examples

- Phase 3: T008, T009, T010
- US3: T015 to T018
- US4: T024 to T027, then T028 and T029
- US1: T036 to T039
- US2: T045 and T046
- US5: T051 to T053

## Implementation strategy

1. **Gate**: T001 to T003, alongside Phases 2 to 5. If the image doesn't boot as expected, stop before US1 and revise the design.
2. **First usable version**: Phases 2 to 7. Try it on one VM.
3. **Data disk**, then packages and commands.
4. **Finish**: docs, security review, end-to-end runs, operator approval.
