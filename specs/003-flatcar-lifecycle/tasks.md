# Tasks: Flatcar Day-2 Lifecycle (Updates, Data Disk, Compose)

**Input**: Design documents from `/specs/003-flatcar-lifecycle/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/admin-api.md, contracts/boot-protocols.md, quickstart.md

**Tests**: REQUIRED (constitution III: TDD, ≥80% overall coverage, ≥90% for `internal/netboot/ignition`, plus unit, integration and e2e tiers). In each story, write the test tasks first and confirm they FAIL before implementing.

**Organization**:
- US1: data disk that survives reinstall (P1, MVP)
- US2: updates from an internal server, within maintenance windows (P2)
- US3: Compose and stacks that survive updates (P3)

Paths are relative to the repo root.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (a different file, with no dependency on an incomplete task)
- **[Story]**: US1 / US2 / US3

---

## Phase 1: Setup

- [X] T001 Confirm the branch is `003-flatcar-lifecycle` and that `go build ./...`, `go test ./...` (in `backend/`) and `npx vitest run` (in `frontend/`) pass on the 002 baseline. Record the baseline coverage numbers in `specs/003-flatcar-lifecycle/validation-report.md` (create the file).
- [X] T002 [P] Capture regression goldens on the **current** code before any change:
  - copy the existing 002 goldens to `backend/internal/netboot/ignition/testdata/baseline_002/`;
  - note in `research.md` R4 that the only intended diff is the added `/etc/flatcar/update.conf` (SC-008).

---

## Phase 2: Foundational (blocking prerequisites)

**Purpose**: the schema, types, API fields, config and shared plumbing that every story needs.

### Tests first

- [X] T003 [P] Write `backend/internal/biz/lifecycle_test.go`, table-driven, for the validators in data-model.md:
  - `ValidWindowStart`: "Thu 04:00", "04:00" and "sun 23:59" pass; "Thu 4:00", "25:00" and "Thux 04:00" fail;
  - `ValidWindowLength`: the 30m and 168h bounds; also "1h30m";
  - `ValidStackName` and stack-list rules: at most 32 entries, unique;
  - `ValidDataDiskPath`: must be under by-id, no `..`;
  - the enum parsers for update source, reboot strategy and data fs;
  - `ValidComposeVersion`.
- [X] T004 [P] Write `backend/tests/integration/migrate_lifecycle_test.go`. Starting from a database at 0008 that has Ubuntu and Flatcar profiles, machines and sessions, migrate to 0010 and assert:
  - the defaults are in place;
  - existing Flatcar profiles get `update_source = ''` (default, resolved at render time; not a stored `disabled`);
  - the new `artifact_kind` and `event_phase` values are usable in an insert right after migrating;
  - `profiles_lifecycle_fields_check` rejects lifecycle fields on Ubuntu rows;
  - the `media_pins` primary key is `(kind, version)`;
  - down then up round-trips.
- [X] T005 [P] Write `backend/internal/conf/conf_lifecycle_test.go`:
  - `boot_files.flatcar.update_server_url` must be http(s) and end in `/v1/update/`;
  - `package_dir` must be absolute;
  - `fetch_update_payloads` defaults to true;
  - `compose.versions` entries must be valid;
  - `compose.base_url` must be https.

### Implementation

- [X] T006 Create two migrations, following data-model.md. Postgres cannot use a new enum value in the transaction that added it, and golang-migrate runs each file in one transaction; 002 split 0007/0008 for the same reason.
  - `backend/internal/data/migrations/0009_lifecycle_enums.up.sql`/`.down.sql`: only `ALTER TYPE artifact_kind ADD VALUE IF NOT EXISTS` (`flatcar_update`, `compose_sysext`) and `ALTER TYPE event_phase ADD VALUE IF NOT EXISTS` (`data_wipe_armed`, `data_wipe_consumed`). The down migration is a documented no-op, as in 0007.
  - `backend/internal/data/migrations/0010_lifecycle_columns.up.sql`/`.down.sql`: the profile, machine and session columns with their CHECK constraints (`update_source IN ('', 'internal', 'public', 'disabled')`), and the `media_pins` table.

  This makes T004 pass.
- [X] T007 Create `backend/internal/biz/lifecycle.go`:
  - types `UpdateSource`, `RebootStrategy`, `DataFS`;
  - the validators from T003;
  - `ResolvedWindowStart(profile, machine)`, where the machine override wins;
  - `DefaultUpdateSource(internalConfigured bool)`.
  This makes T003 pass.
- [X] T008 Extend `biz.Profile` and `ProfileInput` (`backend/internal/biz/profile.go`), `biz.Machine` and `MachineInput` (`backend/internal/biz/machine.go`), and `biz.Session` (`backend/internal/biz/session.go`) with the data-model.md fields. Add `ArtifactFlatcarUpdate` and `ArtifactComposeSysext` to `backend/internal/biz/artifact.go`. Add a `MediaPinRepo` interface (`Get(kind, version)`, `Pin(kind, version, sha256, source, by)`, `Delete`).
- [X] T009 Update `backend/internal/data/profile_repo.go`, `machine_repo.go`, `session_repo.go` and `artifact_store.go` to read and write the new columns. Create `backend/internal/data/media_pins.go` implementing `MediaPinRepo`. `Pin` is insert-only and returns `ErrPinMismatch` when an existing pin differs.
- [X] T010 Update the protos (contracts/admin-api.md) and run `make proto`:
  - `profile.proto` fields 24–32;
  - `machine.proto`: `data_disk`, `window_start_override` and `wipe_data_next_install` on Machine and MachineInput, plus `data_wipe_requested` on the session reply in `session.proto`;
  - `artifact.proto`: `FetchCompose`, `DeleteComposePin`, `sha256` on `BootArtifact`.
- [X] T011 Add `BootFiles.Flatcar.UpdateServerURL`, `PackageDir`, `FetchUpdatePayloads` and a `BootFiles.Compose{AutoFetch, Versions, BaseURL}` block to `backend/internal/conf/conf.go`, with validation. Document them in `backend/configs/netbootd.example.yaml`. This makes T005 pass.
- [X] T012 Extend `bootsrv.SeedPayload` (`backend/internal/netboot/bootsrv/token.go`) with `DataWipe bool`. Extend `ignition.Input` (`backend/internal/netboot/ignition/render.go`) with:
  - `DataDisk`, `DataWipe`, `WindowStart` (resolved), `UpdateServerURL`, `ComposeSHA256`.

  Nothing is rendered from them yet.
- [X] T013 Change `requiredChecks(m)` to `requiredChecks(p, m)` in `backend/internal/biz/session.go`, with the profile loaded in `ReportVerify`. **Signature change only:** the returned names stay exactly the 002 set, so 002 verify reports remain complete and the Phase 2 checkpoint holds. Each story adds its own names together with the `verify.sh` change that sends them (T030, T044, T062). Update `backend/internal/biz/session_flatcar_test.go`.
- [X] T014 Run `go test ./...` and `npx vitest run`. Everything must pass, including the 002 suites, apart from the goldens intentionally changed later by US2.

**Checkpoint**: the schema and API carry all the new fields. Behaviour is unchanged.

---

## Phase 3: User Story 1 - Data disk that survives reinstall (Priority: P1) 🎯 MVP

**Goal**: container data and apps live on a by-id data disk. A reinstall keeps them. The wipe is one-shot and audited. A foreign disk fails before anything is written.

**Independent test**: quickstart §2, steps 1–2 and 4–6.

### Tests for US1 (write first, must fail)

- [X] T015 [P] [US1] Write `backend/internal/biz/profile_lifecycle_test.go` (data-disk part):
  - `data_disk_enabled` and `data_fs` are accepted on Flatcar and rejected on Ubuntu ("not supported for ubuntu");
  - cloning to Ubuntu resets them.
- [X] T016 [P] [US1] Write `backend/internal/biz/machine_lifecycle_test.go`:
  - `data_disk` validation;
  - arming the wipe flag with no `data_disk` gives a field error;
  - arming records `data_wipe_armed` with the operator;
  - provisioning with a data-disk profile and an empty `data_disk` gives 422;
  - provisioning with `data_disk == install_disk` gives 422.
- [X] T017 [P] [US1] Write `backend/tests/integration/lifecycle_wipe_test.go`, against real Postgres:
  - provisioning with the flag armed sets `session.data_wipe_requested`, clears the machine flag in the same transaction (assert both after a single call), and records `data_wipe_consumed` exactly once;
  - a second provisioning has no wipe;
  - two concurrent provision calls give one session and one consumption.
- [X] T018 [P] [US1] Write `backend/internal/netboot/ignition/datadisk_test.go`, with goldens `datadisk_keep.golden.json` and `datadisk_wipe.golden.json`. It asserts:
  - the disk has a single `nb-data` partition, and the filesystem is on `<disk>-part1` with label `nb-data` and the configured format;
  - `wipe_table`/`wipe_filesystem` are false unless `DataWipe` is set;
  - the bind-mount units each have `RequiresMountsFor=/var/mnt/data`;
  - `netbootd-data-dirs.service` exists;
  - the docker and containerd drop-ins exist;
  - nothing is rendered when the data disk is disabled.
- [X] T019 [P] [US1] Write `backend/internal/netboot/ignition/preflight_test.go`. It runs the rendered preflight function from `install.sh` under `bash` with PATH stubs for `lsblk`, `blkid`, `wipefs`, `readlink` and `curl` (which captures the POST), covering:
  - missing disk → `reason=data_disk_missing`;
  - same device → `data_disk_same_as_install`;
  - blank → continue;
  - a netbootd layout → continue;
  - xfs labelled backup → `data_disk_foreign` with `found` containing `xfs`;
  - a GPT with 3 partitions → foreign;
  - the wrong fs type with the nb-data label → foreign;
  - a foreign disk with `DATA_WIPE=1` → continue;
  - a hostile `found` value is sanitised.

  Skip the test if `bash` is absent.
- [X] T020 [P] [US1] Extend `backend/internal/netboot/ignition/extra_test.go` with **every** R9 reserved path and unit, since T031 implements them all at once. Each of these must be rejected:
  - data and container runtime: `/var/lib/docker/x`, `/var/lib/containerd/x`, `/var/lib/apps/x`, `/var/mnt/data/x`, `/etc/docker/daemon.json`, `/etc/containerd/config.toml`, a `docker.service` drop-in, `containerd.service`, `var-lib-apps.mount`;
  - updates: `/etc/flatcar/update.conf`, `locksmithd.service` (mask), `update-engine.service`, `/etc/systemd/system/locksmithd.service.d/x.conf`;
  - extensions: `/etc/extensions/x.raw`, `/opt/extensions/x/y.raw`, `/etc/sysupdate.d/x.conf`, `/etc/sysupdate.docker-compose.d/x.conf`, `systemd-sysupdate.timer`, `systemd-sysext.service`.
- [X] T021 [P] [US1] Extend `backend/tests/integration/flatcar_bootflow_test.go`:
  - a data-disk profile renders a config containing the `nb-data` filesystem;
  - a report with `reason=data_disk_foreign found=xfs` fails the session, and the evidence contains both values;
  - the `verify_report` must include `data_disk_mounted` and `docker_on_data_disk`; when they are missing, the report is `verify_malformed`.
- [X] T022 [P] [US1] Frontend tests in `frontend/tests/unit/`:
  - `profile-editor.spec.ts`: the Data disk section is visible only for Flatcar; ext4 is the default;
  - `machine-dialog.spec.ts`: the data disk path is validated, and arming the wipe flag opens a confirm dialog, with nothing saved if it is cancelled.

### Implementation for US1

- [X] T023 [US1] Implement the data-disk validation in `backend/internal/biz/profile.go` (`validateFlatcar`, `validateUbuntu`, `switchFamily`). This makes T015 pass.
- [X] T024 [US1] Implement in `backend/internal/biz/machine.go`:
  - machine validation;
  - the `data_wipe_armed` event, recorded only on a false→true transition, with the operator;
  - the provision checks: a data-disk profile requires `data_disk`, and `data_disk` must differ from `install_disk`.

  This makes T016 pass.
- [X] T025 [US1] Add `OpenSession(ctx, s *Session, consumeWipe bool) (*Session, bool, error)` to the session repo, in `backend/internal/data/session_repo.go`. In one transaction it: — *Implemented inside `SessionRepo.Create` (same transaction, `SELECT … FOR UPDATE`) instead of a separate `OpenSession`; behaviour is the same.*
  1. does `SELECT … FOR UPDATE` on the machine;
  2. inserts the session with `data_wipe_requested`;
  3. resets the flag.

  Use it from `MachineUsecase.Provision`, which records `data_wipe_consumed` with `triggered_by` set to the operator. This makes T017 pass.
- [X] T026 [US1] Create `backend/internal/netboot/ignition/datadisk.go`, rendering the disk, partition, filesystem, mounts, dirs unit and drop-ins described in research R2. Wire it into `renderTarget` in `render.go`. This makes T018 pass.
- [X] T027 [US1] Add the preflight to `backend/internal/netboot/ignition/scripts/install.sh.tmpl`, as a function `preflight_data_disk` with the logic from contracts/boot-protocols.md §2. Render `DATA_DISK`, `DATA_FS`, `DATA_WIPE` with `shq`. It runs before `flatcar-install`, and the report includes `reason` and `found`. This makes T019 pass.
- [X] T028 [US1] Update `handleReport` in `backend/internal/netboot/bootsrv/server.go` and `ReportInstall` in `backend/internal/biz/session.go` to take `reason` and `found` from the form (sanitised and capped) and store them in the `install_report` event detail and the session evidence. Update `BootUsecase` and `fakes_test.go`.
- [X] T029 [US1] Pass the data disk and wipe flag through `bootsrv/flatcar.go` (`renderIgnition`: Input from the machine and `payload.DataWipe`). Set `DataWipe` on the token payload when issuing the install token from `handleFlatcarIPXE`, read from the open session.
- [X] T030 [US1] Add `data_disk_mounted` and `docker_on_data_disk` to `backend/internal/netboot/ignition/scripts/verify.sh.tmpl`, as described in research R8, using the existing disk-identity helper (`diskid.sh.tmpl`). Add them to `requiredChecks` when `data_disk_enabled`. This makes T021 pass.
- [X] T031 [US1] Add the R9 reserved paths and units to `backend/internal/netboot/ignition/extra.go`. This makes T020 pass.
- [X] T032 [US1] Add preview warnings in `backend/internal/netboot/ignition/preview.go`:
  - "data disk enabled but the sample machine has no data_disk";
  - "machine has data_disk but the profile does not enable it; ignored".

  Add a test in `preview_test.go`.
- [X] T033 [US1] Map the new fields in `backend/internal/service/profile_service.go`, `machine_service.go` and `session_service.go`. Extend `backend/tests/integration/profile_api_test.go` and `machine_api_test.go` with round trips and field errors.
- [X] T034 [US1] Frontend: create `frontend/src/components/FlatcarLifecycleFields.vue` (the Data disk section first) and use it in `ProfileEditor.vue`. In `MachineDialog.vue`, add the data disk path and the wipe flag with `ConfirmDialog`. Update `src/api/types.ts`, `src/api/profiles.ts`, `src/api/machines.ts` and `src/utils/profileForm.ts`. Show `data_wipe_requested` on the session timeline. This makes T022 pass.
- [~] T035 [US1] Write `backend/tests/e2e/flatcar_lifecycle_test.go` (`//go:build e2e`, gated on `NETBOOT_E2E=1`), subtests covering quickstart §2: — **[~] written, not run:** `backend/tests/e2e/flatcar_lifecycle_test.go` compiles (`go vet -tags e2e`) but this host has no `/dev/kvm`. Run it on a KVM host (quickstart §2).
  - install with two disks;
  - put a marker file and an image on the data disk;
  - reinstall and check both are kept;
  - set the wipe flag and reinstall, and check the data disk is empty;
  - format the data disk as xfs with label backup, and check the install fails with `data_disk_foreign` and both disk image hashes are unchanged.

  Reuse `boot-vm.sh --disk`. Mark it `[~]` if KVM is unavailable.

**Checkpoint**: US1 works independently. The MVP is in place.

---

## Phase 4: User Story 2 - Updates from an internal server, within maintenance windows (Priority: P2)

**Goal**: hosts get `update.conf`, reboots happen only inside windows, and netbootd mirrors and pins the update payloads for Nebraska.

**Independent test**: quickstart §1.1 and §3.

### Tests for US2 (write first, must fail)

- [X] T036 [P] [US2] Extend `backend/internal/biz/profile_lifecycle_test.go` (update part):
  - `internal` without a configured URL gives a field error;
  - `public` is accepted;
  - a window start without a length, and a length out of range, give field errors;
  - a new profile stores `update_source = ''` (default). `ResolveUpdateSource('', configured)` gives `internal` when a URL is configured and `disabled` otherwise. A stored `''` therefore becomes `internal` once the URL is added later, without a data change;
  - an explicit `internal` without a configured URL gives a field error, but `''` never does;
  - Ubuntu rejects all of these fields.
  - Also write `backend/internal/biz/machine_window_test.go` (FR-009): `window_start_override` accepts "Thu 04:00", "04:00" and `''`, and rejects "4:00" and "Thux 04:00" with a field error. It is accepted on any machine; an override only affects machines whose profile sets a window, and when the profile sets none, preview warns "window override ignored: profile has no maintenance window".
- [X] T037 [P] [US2] Write `backend/internal/netboot/ignition/update_test.go`, with goldens for:
  - internal plus a window: GROUP, SERVER and both `LOCKSMITHD_` keys;
  - public: no SERVER line;
  - disabled: `SERVER=disabled`;
  - strategy off;
  - a machine override that changes only the START;
  - a group override.

  The file mode is 0644. Values are validated, so they need no quoting, but assert that no newline injection is possible.
- [X] T038 [P] [US2] Extend `backend/internal/netboot/bootfiles/flatcar_test.go` (the fake release server gains an `update` host path):
  - the update payload is fetched from the update base URL and checked against `.sha256`;
  - the hash is pinned, and a later mismatch is rejected with nothing stored;
  - when `package_dir` is set: a hard link `flatcar-amd64-<v>.gz`, plus a `.json` with size, base64 SHA-1 and base64 SHA-256 (compute the expected values in the test);
  - `fetch_update_payloads=false` skips the payload;
  - a `media_verify` event with `kind=flatcar_update` and `triggered_by`.
- [X] T039 [P] [US2] Extend `backend/tests/integration/artifact_flatcar_fetch_test.go`:
  - after a fetch, the `flatcar_update` artifact and pin exist;
  - uploading a `flatcar_update` with a wrong `sha256` gives 400 "hash mismatch".
- [X] T040 [P] [US2] Update the 002 regression in `backend/internal/netboot/ignition/render_test.go`. The new renders equal the `baseline_002` goldens (T002) apart from the added `update.conf` file entry, so the test diffs with that entry removed. The Ubuntu goldens are byte-identical.
- [X] T041 [P] [US2] Frontend tests:
  - the Updates & maintenance section: source select, window fields validated as a pair, and a public-source note;
  - the machine dialog window override;
  - the Boot Files "Flatcar updates" group shows the Nebraska registration values with copy buttons.

### Implementation for US2

- [X] T042 [US2] Implement the update and window validation and defaults in `backend/internal/biz/profile.go`, using `biz/lifecycle.go`. Add `WithInternalUpdateServer(bool)` on `ProfileUsecase`, wired from config. Add `ResolveUpdateSource(stored, configured)` to `biz/lifecycle.go`, used by render, preview and the `update_conf` expected values; it is never persisted. Implement the machine `window_start_override` validation and the "override ignored" preview warning. This makes T036 and `machine_window_test.go` pass.
- [X] T043 [US2] Create `backend/internal/netboot/ignition/update.go` (research R4) and add it to `renderTarget` for every Flatcar render. Regenerate the 002 goldens deliberately. This makes T037 and T040 pass.
- [X] T044 [US2] Add `update_conf` to `verify.sh.tmpl` (research R8). It compares `GROUP`/`SERVER` with the rendered values and checks locksmithd is active unless the strategy is `off`. Make it required for every Flatcar session in `requiredChecks`.
- [X] T045 [US2] Extend `backend/internal/netboot/bootfiles/flatcar.go`:
  - an `UpdateBaseURL` (default `https://update.release.flatcar-linux.net/amd64-usr`, HTTPS only);
  - `fetchUpdatePayload`: `.sha256`, download with a 2 GiB cap, verify, then check against the pin via `MediaPinRepo`;
  - store the payload as the `flatcar_update` kind;
  - `publishPackage(dir)`: hard link with a copy fallback, plus the atomic `.json`;
  - events.

  The function-size limit applies, so split it into helpers. This makes T038 pass.
- [X] T046 [US2] Implement the `flatcar_update` upload (with `sha256`) in `backend/internal/biz/artifact_usecase.go` and `backend/internal/service/artifact_service.go`, checking against the pin. Map `ErrPinMismatch` to 400 `SIGNATURE_INVALID` "hash mismatch". This makes T039 pass.
- [X] T047 [US2] Add a preview warning, "update source is public: hosts need internet access", in `backend/internal/netboot/ignition/preview.go`. Pass `UpdateServerURL` and the resolved window into the Input in `bootsrv/flatcar.go` and `service/profile_service.go` (preview).
- [X] T048 [US2] Create `deploy/nebraska/compose.yaml` and `deploy/nebraska/README.md`:
  - Nebraska with `-host-flatcar-packages -flatcar-packages-path=/packages -nebraska-url=…`;
  - **authentication required (constitution IV)**:
    - Nebraska runs with OIDC (`-auth-mode=oidc`) or GitHub (`-auth-mode=github`) auth;
    - there is no `noop` mode in the recipe and no commented-out noop example;
    - client IDs, secrets and the session secret come from an env file. Use `${VAR:?}` interpolation so compose refuses to start when one is missing; nothing has a default value;
    - the README documents that only the Omaha endpoint `/v1/update/` and the package path `/flatcar/` are unauthenticated, as hosts must reach them; the UI and API require login;
  - Postgres:
    - its password comes from the env file (`${NEBRASKA_DB_PASSWORD:?}`), with no default;
    - it sits on an internal compose network, with no published port;
  - the shared volume, matching `package_dir`, mounted read-only into Nebraska;
  - the registration steps that use the `.json` values;
  - `.env.example` with placeholder names only, and `deploy/nebraska/.env` in `.gitignore`;
  - test first: `deploy/nebraska/check-recipe.sh`, run by a `make -C backend check-nebraska-recipe` target that is part of `make lint`. It parses `compose.yaml` and fails if:
  - any `auth-mode` is `noop` or the flag is missing;
  - any secret has a literal or default value instead of `${VAR:?}`;
  - Postgres publishes a port.
- [X] T049 [US2] Frontend: add the Updates & maintenance section to `FlatcarLifecycleFields.vue` and the window override to `MachineDialog.vue`. On the Boot Files page, add a "Flatcar updates" group with the registration values, in `src/utils/artifacts.ts` and `BootFilesPage.vue`. This makes T041 pass.
- [~] T050 [US2] Extend `flatcar_lifecycle_test.go` (e2e) with quickstart §3: — **[~] written, not run:** the US2 subtest in `flatcar_lifecycle_test.go` (needs KVM, Nebraska from `deploy/nebraska` and `NBTEST_UPDATE_TO` registered there).
  - run Nebraska from `deploy/nebraska` in the test environment;
  - register a newer payload;
  - set the window start to now+5m;
  - assert no reboot before the window and a reboot within it, and the new version after.

  Mark it `[~]` if KVM is unavailable.

**Checkpoint**: US1 and US2 both work independently.

---

## Phase 5: User Story 3 - Compose and stacks that survive updates (Priority: P3)

**Goal**: a pinned Compose sysext is mirrored and installed, and the listed stacks start at boot and survive OS updates.

**Independent test**: quickstart §1.2–1.3 and §2.3.

### Tests for US3 (write first, must fail)

- [X] T051 [P] [US3] Write `backend/internal/netboot/bootfiles/compose_test.go`. It uses a fake TLS server with `SHA256SUMS`, the image, and a redirect to a second host. It covers:
  - fetch and pin;
  - an image that doesn't match SHA256SUMS is rejected;
  - an image missing from SHA256SUMS gives `ErrUpstreamUnavailable`;
  - a second fetch gives `already_present`;
  - a pin mismatch on re-fetch is rejected;
  - an http redirect is refused;
  - the 512 MiB cap;
  - dedup `in_progress`;
  - events with `triggered_by`.
- [X] T052 [P] [US3] Write `backend/internal/netboot/ignition/compose_test.go`, with goldens:
  - the sysext file at `/opt/extensions/docker-compose/docker-compose-<v>-x86-64.raw` with `source <boot>/boot/sysext/compose/<v>` and `verification.hash sha256-<pin>`;
  - the link `/etc/extensions/docker-compose.raw`;
  - the `netbootd-compose@.service` contents (research R7);
  - one enabled instance per stack;
  - nothing rendered without a version;
  - an empty pin is a render error.
- [X] T053 [P] [US3] Extend `backend/internal/biz/profile_lifecycle_test.go` (Compose part):
  - a version with no stored artifact and pin gives a field error listing the available versions;
  - stack name rules and duplicates, reported as indexed errors;
  - stacks without a version give an error;
  - Ubuntu rejects these fields.
- [X] T054 [P] [US3] Write `backend/internal/netboot/bootsrv/sysext_test.go`:
  - `GET` and `HEAD` with Range for a pinned version;
  - 404 for an unknown version, a bad version format, or a stored file whose hash no longer matches its pin (tampered on disk);
  - a `file_served` event.
- [X] T055 [P] [US3] Write `backend/tests/integration/compose_api_test.go`:
  - FetchCompose against the fake server returns 200 `accepted`, then a pin and an artifact;
  - upload with a wrong `sha256` gives 400;
  - upload creates the pin when there is none;
  - DeleteComposePin gives 409 while a profile references the version, and succeeds otherwise;
  - deleting the artifact while it is referenced gives 409;
  - unauthenticated requests give 401.
- [X] T056 [P] [US3] Frontend tests:
  - the Compose section: a version select fed from the mirrored versions, and a stacks combobox with indexed errors;
  - the Boot Files "Compose" group and the Fetch Compose dialog.

### Implementation for US3

- [X] T057 [US3] Create `backend/internal/netboot/bootfiles/compose.go`:
  - `ComposeFetcher` with `Ensure` and `Start`, mirroring the FlatcarFetcher patterns (claim/release, detached context, HTTPS-only redirects);
  - parse `SHA256SUMS`;
  - verify the download, then pin it;
  - store it as `compose_sysext`, using the upstream name.

  This makes T051 pass.
- [X] T058 [US3] Add `FetchCompose`, `DeleteComposePin` and the `compose_sysext` upload (requiring `sha256`) to `backend/internal/biz/artifact_usecase.go` and `backend/internal/service/artifact_service.go`. Extend the delete in-use guard to cover `compose_version` references. In `cmd/netbootd/app.go`, wire the fetcher and the startup `auto_fetch` of `compose.versions` (best effort, logged). This makes T055 pass.
- [X] T059 [US3] Implement the Compose validation in `backend/internal/biz/profile.go`. Use a `ComposeCatalog` interface (`PinnedVersions(ctx)`) implemented by the data layer, and inject it with `WithComposeCatalog`. This makes T053 pass.
- [X] T060 [US3] Create `backend/internal/netboot/ignition/compose.go` (research R6, R7) and wire it into `renderTarget`. `bootsrv/flatcar.go` looks up the pin and passes `ComposeSHA256`; when no pin is found, the render fails (500, nothing partial served). This makes T052 pass.
- [X] T061 [US3] Create `backend/internal/netboot/bootsrv/sysext.go`: `GET|HEAD /boot/sysext/compose/{version}`, which re-hashes the file once per process start, cached, and refuses on a mismatch. Register the route in `server.go`. This makes T054 pass.
- [X] T062 [US3] Add `compose_available` to `verify.sh.tmpl` and make it required when `compose_version` is set. Add a preview warning when stacks are set without a version (defensive: validation already blocks this).
- [X] T063 [US3] Frontend: add the Compose section to `FlatcarLifecycleFields.vue`. Add `fetchCompose` and the compose upload (with a `sha256` field) to `src/api/artifacts.ts` and `src/stores/artifacts.ts`. Add `ComposeFetchDialog.vue` and the Compose group on the Boot Files page. Add a note to the editor that published container ports bypass `firewall_allow`. This makes T056 pass.
- [~] T064 [US3] Extend `flatcar_lifecycle_test.go` (e2e) with: — **[~] written, not run:** the US3 subtest in `flatcar_lifecycle_test.go` (needs KVM and `NBTEST_COMPOSE_VERSION` mirrored).
  - the `web` stack running after a reboot;
  - Compose still at the pinned version after the US2 OS update;
  - a stack without files skipped without failing the boot.

  Mark it `[~]` if KVM is unavailable.

**Checkpoint**: all three stories work.

---

## Phase 6: Polish and cross-cutting

- [X] T065 [P] Update `docs/operations.md` with:
  - the internal update server (Nebraska) setup and package registration;
  - the window format and staggering with overrides;
  - the data-disk keep/wipe rules and the preflight failure reasons;
  - mirroring Compose and the trust-on-first-use pins;
  - placing stack files under `/var/lib/apps/<stack>/compose.yaml`;
  - published ports bypassing `firewall_allow`.
- [X] T066 [P] Update `README.md` (a features line) and `backend/configs/netbootd.example.yaml` comments.
- [X] T067 Run a security review of the following, and fix any CRITICAL or HIGH findings:
  - the preflight script (quoting, `found` sanitising);
  - the sysext route (path traversal, tampered files);
  - the wipe-flag transaction and how it is attributed;
  - the pin trust-on-first-use flow;
  - the new reserved paths;
  - `package_dir` writes (symlink attacks: create files with `O_EXCL` and rename, and never follow existing symlinks);
  - the Nebraska recipe (T048): auth on, no default secrets, no published database port.
- [X] T068 Check coverage: ≥80% overall and ≥90% for `internal/netboot/ignition`, using `make -C backend test` and `npm run coverage`. Add tests for any gaps.
- [X] T069 Run the linters: `make -C backend lint`, `npm run lint` and `npx vue-tsc --noEmit`. Keep files under 800 lines and functions under 50 lines; split `render.go` and `ProfileEditor.vue` if they grow past the limits.
- [~] T070 Run quickstart.md and the 002 and Ubuntu e2e regressions, and record the results in `specs/003-flatcar-lifecycle/validation-report.md`. Mark the task `[~]` with notes if KVM is unavailable.
  - **[~]** Not run: this host has no `/dev/kvm`. The e2e suite compiles under `-tags e2e`; run quickstart.md and `make -C backend test-e2e` on a KVM host (see validation-report.md).
- [~] T071 Fleet validation (SC-003, SC-004), manual, on a KVM host. Steps:
  1. Run 3 VMs on one profile, with `window_start_override` staggered 15 minutes apart and a 10m window length.
  2. Register a new payload in Nebraska.
  3. Over two update cycles, record each VM's reboot time (`journalctl -u locksmithd`, `last reboot`) and the event timeline.

  **Pass**: every reboot falls inside that VM's own window, and no two VMs are down at the same time. Record the results in `validation-report.md`. Mark `[~]` if not run.

  **[~]** Not run: manual, needs a KVM host (see validation-report.md).

---

## Dependencies and execution order

- **Phase 1 → Phase 2** blocks every story.
- **US1 (P1)** depends only on Phase 2. It is the MVP.
- **US2 (P2)** depends on Phase 2. It is independent of US1, apart from shared files (`render.go`, `verify.sh.tmpl`, `FlatcarLifecycleFields.vue`), so work on those files in sequence, not in parallel.
- **US3 (P3)** depends on Phase 2. The `/var/lib/apps` mount comes from US1 when the data disk is enabled; without it, the apps directory is on the OS disk. Its e2e (T064) relies on the US2 update for the "survives OS update" check.
- **Polish** runs after the stories you want to ship.

Within each story:
1. Tests are written and FAIL first.
2. Then biz and data, then rendering and the boot server, then the service layer and UI, then e2e.

## Parallel opportunities

- Phase 2 tests: T003, T004 and T005.
- US1 tests: T015–T022, all in different files.
- US2 tests: T036–T041.
- US3 tests: T051–T056.
- With several developers, US2's backend (T042–T048) and US3's fetcher and route (T057, T061) can run alongside US1 once Phase 2 is done.

## Implementation strategy

1. **MVP**: Phase 1, Phase 2, then US1. Validate quickstart §2 and stop to demo; at that point data is safe across reinstalls.
2. Add US2, giving controlled updates.
3. Add US3, giving app hosting.
4. Polish: docs, security review, coverage, lint, validation report.
