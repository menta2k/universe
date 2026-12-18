# Implementation Plan: Flatcar Day-2 Lifecycle (Updates, Data Disk, Compose)

**Branch**: `003-flatcar-lifecycle` | **Date**: 2026-12-18 | **Spec**: [spec.md](./spec.md)

**Input**: Feature specification from `/specs/003-flatcar-lifecycle/spec.md`

## Summary

This feature extends the 002 Flatcar target config with three blocks. netbootd renders all three; operators cannot supply them through `butane_extra`.

1. **Data disk** (US1). The disk is identified by a machine-level by-id path. It is guarded at install time by a **preflight** in the install script, which runs before `flatcar-install` touches anything.
   - The preflight checks that the disk:
     - exists;
     - is a different device from the install disk;
     - is either blank or carries the netbootd data filesystem label `nb-data`.
   - Anything else fails the install with `reason=data_disk_*`, unless the session carries a wipe request.
   - The target config then declares a GPT partition labelled `nb-data` on the data disk, with a filesystem on `<data_disk>-part1`. `wipe_table` and `wipe_filesystem` are set only on wipe sessions. Ignition must never see a whole disk that has a partition table but no filesystem, because it would run `wipefs` on it (R2). It mounts the filesystem at `/var/mnt/data` and bind-mounts `docker`, `containerd` and `apps` from it.
   - `docker.service` and `containerd.service` require those mounts (research R2).
   - The wipe flag is consumed in the same transaction that opens the provisioning session (R3).
2. **Updates and maintenance** (US2).
   - `/etc/flatcar/update.conf` is rendered from the profile: GROUP, SERVER, REBOOT_STRATEGY and the locksmith window keys. The machine's window start overrides the profile's (R4).
   - The Flatcar fetcher also downloads the release's **update payload** (`flatcar_production_update.gz` from `update.release.flatcar-linux.net`). It verifies the payload against the published `.sha256` over verified HTTPS and pins that hash (upstream ships no `.sig` for this file). It then publishes the payload into a **package directory** that a self-hosted Nebraska serves (R5).
   - netbootd ships a Nebraska deploy recipe but does not run Nebraska itself. The recipe has **OIDC or GitHub auth on** and takes all secrets from an env file (constitution IV). Only the Omaha and package endpoints that hosts use are unauthenticated.
3. **Compose and stacks** (US3).
   - A new **Compose fetcher** mirrors sysext-bakery `docker-compose` images. On the first fetch of a version it checks the image against the published SHA256SUMS (trust on first use) and pins the hash in the database. Later fetches and uploads must match the pinned hash (R6).
   - Ignition installs the image under `/opt/extensions`, served from netbootd, with `verification.hash`, and links it from `/etc/extensions`.
   - A `netbootd-compose@.service` template runs `docker compose up -d` from `/var/lib/apps/<stack>`. One instance is enabled for each listed stack (R7).
4. **Verification.** The first-boot verify script and the server-side required-check list gain four checks, each only when relevant: `data_disk_mounted`, `docker_on_data_disk`, `compose_available` and `update_conf` (R8).

Ubuntu and 002 behaviour are unchanged. The only exception is that every Flatcar host now gets a rendered `update.conf` (spec FR-017 and the Assumptions).

## Technical Context

**Language/Version**: Go 1.25 for the backend; TypeScript, Vue 3 and Vuetify for the frontend. Unchanged from 002.

**Primary Dependencies**: No new modules.
- Existing `coreos/ignition/v2` for Butane → Ignition 3.4.
- Standard library `crypto/sha256` and `crypto/sha1`. SHA-256 is used for payload and Compose pins and Ignition `verification.hash`. Nebraska's package form needs base64 SHA-1 and SHA-256.

**Storage**:
- PostgreSQL migrations **0009_lifecycle_enums** (enum values only; Postgres can't use new enum values in the same transaction) and **0010_lifecycle_columns**:
  - new profile columns (update, window, data disk, Compose);
  - new machine columns (`data_disk`, `window_start_override`, `wipe_data_next_install`);
  - a session column `data_wipe_requested`;
  - artifact kinds `flatcar_update` and `compose_sysext`, plus a `media_pins` table ((kind, version) → sha256).
- The artifact store keeps its flat layout. The Nebraska package directory is a separate config path that netbootd fills with **hard links**, falling back to copies (R5).

**Testing**:
- Unit: renderer goldens per combination, validation, reserved paths, preflight script via `bash -n` and a fake `blkid`/`lsblk` harness, both fetchers against fake TLS servers.
- Integration (testcontainers): profile and machine APIs, wipe consumed exactly once, mirror verification, preview warnings.
- Vitest for the UI.
- QEMU e2e, two disks: install, reinstall keeps data, wipe reinstall, stack restarts after reboot. Gated and needs KVM.

**Target Platform**: unchanged. Installed hosts need a second disk only when the profile enables one.

**Project Type**: Web service (Go daemon + Vue SPA).

**Performance Goals**:
- Render stays under 50 ms.
- Compose images are 20–60 MB and update payloads about 400 MB per release; both are served by the existing streaming store.

**Constraints**:
- No data-disk wipe without a per-session request (SC-002).
- Hosts need no internet in the default configuration (SC-004).
- Files under 800 lines and functions under 50 lines.
- Ubuntu renders stay byte-identical (SC-008).

**Scale/Scope**: tens to hundreds of hosts, a few Compose versions, one update payload per mirrored Flatcar release.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | How |
|---|---|---|
| I. Declarative, reproducible | PASS | Update, window, data-disk and Compose settings are profile/machine data, rendered on request. The wipe request is recorded on the session, so each install's behaviour can be reconstructed. |
| II. Unattended, idempotent, fail fast, never half-provisioned | PASS | The data-disk preflight runs **before** any disk write, so a bad data disk fails with nothing modified. A reinstall reuses an `nb-data` filesystem and does not reformat it. Render errors still fail the request (002 FR-013). |
| III. Test-first, 3 tiers, post-install verification | PASS | Four new verify checks gate `completed`. Unit, integration and e2e tiers are planned test-first. The e2e proves the data survives a reinstall. |
| IV. Secure by default, verified media | PASS with justification | **Update payloads and Compose images are checksum-verified over verified HTTPS, with trust on first use, then pinned.** Upstream publishes no detached signature for either (see Complexity Tracking). update_engine verifies the payload's embedded signature on the host (R5). Ignition re-verifies the pinned hash on the host. The new reserved paths keep `butane_extra` from weakening updates, the Docker data placement or the Compose units. |
| V. Observability, attribution | PASS | Each of these is an event naming the operator: setting the wipe flag, consuming it, and verifying or rejecting an update payload or Compose image. Preflight failures carry `reason` and what was found. |
| Distro-native mechanisms | PASS | update_engine, locksmithd, Ignition filesystems and systemd-sysext are all Flatcar-native. |
| HTTPS where supported | Justified, inherited | The boot listener is plain HTTP, as in 002. Hosts fetch the Compose image from it with hash verification. Nebraska ↔ host transport is the operator's deployment choice; payload signatures protect integrity either way. |

**Post-design re-check**: PASS. data-model.md, contracts/ and quickstart.md add no new unauthenticated write paths. The only new machine-facing route is a read-only `GET /boot/sysext/compose/{version}`, behind a version whitelist and pinned hash. The wipe flag can only be set through the authenticated admin API, and the UI asks for confirmation.

## Project Structure

### Documentation (this feature)

```text
specs/003-flatcar-lifecycle/
├── plan.md, research.md, data-model.md, quickstart.md
├── contracts/
│   ├── admin-api.md        # profile/machine field deltas, FetchCompose, artifact kinds
│   └── boot-protocols.md   # preflight reasons, verify checks, /boot/sysext route, rendered files
├── checklists/requirements.md
└── tasks.md                # /speckit-tasks
```

### Source Code (repository root)

```text
backend/
├── api/netboot/v1/
│   ├── profile.proto        # + update_source, update_group, reboot_strategy, window_start,
│   │                        #   window_length, data_disk_enabled, data_fs, compose_version, compose_stacks
│   ├── machine.proto        # + data_disk, window_start_override, wipe_data_next_install
│   └── artifact.proto       # + FetchCompose RPC; kinds flatcar_update, compose_sysext
├── internal/biz/
│   ├── lifecycle.go         # NEW: enums, window/stack/disk validators, defaults
│   ├── profile.go           # Flatcar lifecycle validation, Ubuntu rejection
│   ├── machine.go           # data disk + override + wipe flag validation, events
│   ├── session.go           # requiredChecks(profile, machine); wipe capture on open
│   └── artifact_usecase.go  # compose upload with expected hash, FetchCompose
├── internal/data/
│   ├── migrations/0009_lifecycle_enums + 0010_lifecycle_columns .{up,down}.sql
│   ├── profile_repo.go, machine_repo.go, session_repo.go, artifact_store.go, media_pins.go
├── internal/conf/conf.go    # + flatcar.update_server_url, flatcar.package_dir, compose{...}
├── internal/netboot/
│   ├── ignition/
│   │   ├── update.go        # NEW: update.conf
│   │   ├── datadisk.go      # NEW: filesystem + mount units + docker/containerd drop-ins
│   │   ├── compose.go       # NEW: sysext file/link + compose@ template + stack instances
│   │   ├── render.go        # Input gains DataDisk, WipeData, ComposeHash, WindowStart...
│   │   ├── extra.go         # + reserved paths/units
│   │   ├── preview.go       # + warnings
│   │   └── scripts/install.sh.tmpl (preflight), verify.sh.tmpl (+4 checks), preflight_test harness
│   ├── bootfiles/
│   │   ├── flatcar.go       # + update payload fetch/verify, publish to package dir
│   │   └── compose.go       # NEW: Compose sysext fetcher (TOFU pin)
│   └── bootsrv/
│       ├── flatcar.go       # renderIgnition passes data disk / wipe / compose hash
│       └── sysext.go        # NEW: GET /boot/sysext/compose/{version}
├── internal/service/        # profile/machine mapping, FetchCompose, compose upload
└── tests/
    ├── integration/lifecycle_*_test.go
    └── e2e/flatcar_lifecycle_test.go (+ boot-vm.sh reuse)

deploy/nebraska/             # NEW: compose file + README for the internal update server

frontend/src/
├── components/FlatcarLifecycleFields.vue   # NEW: Updates & maintenance, Data disk, Compose
├── components/MachineDialog.vue            # data disk, window override, wipe flag + confirm
├── pages/BootFilesPage.vue, utils/artifacts.ts  # update payload + compose groups, Fetch Compose
└── tests/unit/*.spec.ts
```

**Structure Decision**: same layout as 002. The lifecycle rendering is split into three small files in `internal/netboot/ignition`, so that `render.go` stays under 800 lines and each block has its own goldens.

## Complexity Tracking

| Violation | Why Needed | Simpler Alternative Rejected Because |
|-----------|------------|-------------------------------------|
| Compose image is verified by checksum, not signature (constitution IV) | sysext-bakery publishes SHA256SUMS but no signatures (R6). Verifying against that, then pinning per version, prevents silent substitution after the first fetch. Operators can upload with a hash they verified independently, or build and sign their own. | (a) A static compose binary from Docker's releases has the same checksum-only provenance. (b) Running compose in a container still needs an unsigned image. (c) Requiring operators to sign images themselves is too much setup for a first version; their own builds can be uploaded with a hash. |
| Update payload verified by published SHA-256, not OpenPGP | Flatcar publishes only `.sha256` for `flatcar_production_update.gz`. The signed `update.bin.bz2` is not what Omaha/update_engine consumes (R5). On the host, update_engine verifies the payload's embedded signature before applying it. | Converting the signed `.bin.bz2` into an Omaha payload ourselves would mean re-implementing Flatcar's payload generator and its signing, which we cannot do with Flatcar's update key. |
| Nebraska is an extra service | Flatcar's update protocol (Omaha) needs a server that tracks groups and rollouts. Nebraska is Flatcar's own. | Implementing Omaha in netbootd would duplicate Nebraska's rollout and instance tracking for no benefit. |
| `update.conf` is rendered for every Flatcar host, which changes 002 output | FR-007 and the spec Assumptions: hosts must not reach the internet unless the operator chooses to. | Leaving 002 hosts on Flatcar's public default contradicts the offline default (SC-004). Existing goldens are updated deliberately. |
