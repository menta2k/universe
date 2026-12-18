# Implementation Plan: Flatcar Container Linux Installation

**Branch**: `002-flatcar` | **Date**: 2026-12-18 | **Spec**: [spec.md](./spec.md)

**Input**: Feature specification from `/specs/002-flatcar/spec.md`

## Summary

Add Flatcar (amd64) as a second OS family next to Ubuntu. The design follows the
matchbox `flatcar-install` flow:

1. iPXE boots the Flatcar PXE kernel and initramfs with
   `flatcar.first_boot=1 ignition.config.url=<boot>/boot/ignition/<token>`.
2. The **install config** (stage 1) is an Ignition config, rendered per session. It runs a
   oneshot unit that does the following:
   - writes the embedded **target config** (stage 2) to disk;
   - fills in the production NIC MAC, detected at install time, which keeps the 2-NIC
     production network semantics Ubuntu has today;
   - runs `flatcar-install -d <disk> -V <version> -b <boot>/boot/flatcar -i target.ign`
     against our own mirror;
   - POSTs the outcome to the existing `/boot/report/{token}`, then reboots. An `ok`
     report moves the session to `verifying`, not `completed`.
3. Both configs are written as Butane and translated in-process with
   `github.com/coreos/ignition/v2/butane/config` (flatcar variant 1.1.0 → Ignition spec 3.4.0).
   Any report entry fails the render (FR-013).
4. The target config **hardens** the host (research R11): sshd accepts public keys only,
   and an nftables default-deny inbound firewall allows SSH plus the profile's
   `firewall_allow` ports. It also carries a **first-boot verification** unit (R12),
   which reports SSH, firewall, networkd, root disk, hostname and production-address
   checks to `POST /boot/verify/{verify-token}`. netbootd additionally TCP-probes SSH
   and only then marks the session `completed` and the machine `installed`.
5. Profiles and artifacts get an `os_family` plus a generic `release`.
6. A new fetcher downloads Flatcar files and verifies them with OpenPGP against the
   pinned Flatcar signing key before storing them. Manual uploads of Flatcar files must
   pass the same signature check.

## Technical Context

**Language/Version**:
- Go 1.25 for the backend (module `github.com/menta2k/universe/backend`).
- TypeScript, Vue 3 and Vuetify for the frontend.

**Primary Dependencies**:
- Existing: Kratos v2 (gRPC + HTTP), pgx v5, golang-migrate, valkey-go, ipxedust, yaml.v3.
- **New**: `github.com/coreos/ignition/v2` v2.28.0. Its `butane/config` and `config/v3_4`
  packages need Go 1.25.0, which matches ours. Standalone `coreos/butane` was archived
  2026-12-04.
- **New**: `github.com/ProtonMail/go-crypto/openpgp`, for detached-signature verification.

**Storage**:
- PostgreSQL (TimescaleDB): migrations 0007/0008 add `os_family` and `release` to profiles and
  artifacts, plus the Flatcar profile columns.
- Artifact files stay in the existing on-disk artifact store.
- Valkey: the seed token payload gains `os_family` and `flatcar_version`.

**Testing**:
- `go test` unit tests, with golden files for the rendered Ignition.
- testcontainers integration (Postgres + Valkey).
- Vitest and Playwright for the frontend.
- QEMU e2e through `tests/e2e/scripts/boot-vm.sh`.

**Target Platform**:
- The netbootd Linux server.
- Targets are amd64 bare metal or VMs with iPXE (BIOS and UEFI) and at least 3 GB RAM.

**Project Type**: Web service (Go daemon + Vue SPA), same as 001.

**Performance Goals**:
- Install config render takes under 50 ms.
- The image mirror streams at line rate with Content-Length and Range support. That is
  enough to install in under 10 minutes on a LAN (SC-001).

**Constraints**:
- Targets need no internet (SC-003).
- No partial document is ever served (FR-013).
- Files under 800 lines, functions under 50 lines (constitution).
- Existing Ubuntu render output stays byte-identical (SC-002).

**Scale/Scope**:
- Tens to low hundreds of machines.
- 3 channels × a few pinned versions. Each version is about 500 MB (install image + PXE
  initramfs).

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | How |
|---|---|---|
| I. Declarative, reproducible | PASS | Configs are generated from profile + machine at request time and never stored. The version is resolved once per session (token payload) and recorded in events. |
| II. Unattended & idempotent; validate before serving | PASS | The flow is fully unattended. A Butane translate with a strict (non-empty) report fails the request. Re-triggering a session reinstalls from scratch (`flatcar-install` wipes the disk). |
| III. Test-first, 3 tiers, e2e | PASS | Unit (render goldens, validation, fetcher with a fake release server and a bad signature), integration (API + boot endpoints + verify flow), and a VM e2e. Tasks are ordered test-first. |
| III. Post-install verification before "ready" | PASS (after remediation C1) | A first-boot `netbootd-verify.service` checks SSH, the firewall, networkd, the root disk, the hostname and the production address. The server probes TCP 22. The session goes `verifying` → `completed` only when everything passes. Timeout or a failed check gives `failed` (research R12). |
| IV. Secure by default | PASS (after remediation C2, C3) | Media is OpenPGP-verified before storing, for both auto-fetch and **manual upload** (FR-007), and `flatcar-install` verifies the image again. Per-session single-use tokens (install and verify). Only the password **hash** is served. Credentials are redacted in preview. The installed host has SSH key-only auth, at least one key required, no root login, an nftables default-deny inbound firewall, and no default passwords (FR-022, R11). Extra Butane cannot override generated users, network, sshd, firewall or netbootd units. |
| V. Observability | PASS | Existing event phases are reused (`ipxe_script`, `seed_served`, `file_served`, report). New `media_verify` events carry `triggered_by` (operator, startup or upload), and new `verify_report` events carry the check results. The install failure log tail is captured. |
| Tech constraint: distro-native installer | PASS | Ignition + `flatcar-install` is Flatcar's native installer. |
| Tech constraint: HTTPS where supported | Justified exception | See Complexity Tracking. |

**Post-design re-check (after `/speckit-analyze` remediation)**: PASS. The first pass
wrongly claimed III and IV passed, without post-install verification, hardening or upload
signature checks (analysis C1–C3, I1). Those are now designed in (R7, R11, R12) and have
tasks. The new admin surface (FetchFlatcar, signature-checked upload) sits behind the
existing auth middleware and rate limiting. Ubuntu has the same III/IV gaps; that is
pre-existing and out of scope here, and recorded in the spec Assumptions for follow-up.

## Project Structure

### Documentation (this feature)

```text
specs/002-flatcar/
├── plan.md              # This file
├── research.md          # Phase 0
├── data-model.md        # Phase 1
├── quickstart.md        # Phase 1
├── contracts/
│   ├── boot-protocols.md   # machine-facing deltas
│   └── admin-api.md        # operator API deltas
├── checklists/requirements.md
└── tasks.md             # Phase 2 (/speckit-tasks)
```

### Source Code (repository root)

```text
backend/
├── api/netboot/v1/
│   ├── profile.proto          # + os_family, release, install_disk, butane_extra (field 4 kept, deprecated)
│   └── artifact.proto         # + os_family, release, version; + FetchFlatcar RPC
├── internal/biz/
│   ├── osfamily.go            # NEW: OSFamily, Release parsing/validation per family
│   ├── profile.go             # per-family validation, Flatcar fields
│   ├── session.go, session_sweeper.go  # verifying state, ReportVerify, verify_timeout
│   └── artifact.go            # keys: (os_family, release, version); new kinds
├── internal/data/
│   ├── migrations/0007_os_family_enums + 0008_os_family_columns .{up,down}.sql  # NEW (split, R9)
│   ├── profile_repo.go, artifact_store.go        # new columns
├── internal/conf/conf.go      # + boot_files.flatcar {channels, versions, base_url, signing_key_file}
├── internal/netboot/
│   ├── ignition/              # NEW package (sibling of autoinstall/)
│   │   ├── render.go          # Input, RenderInstall(), Cmdline()
│   │   ├── install.butane.tmpl, target.butane.tmpl (embed)
│   │   ├── network.go         # networkd units from InstallNetwork
│   │   ├── harden.go          # sshd_config + nftables rules from firewall_allow
│   │   ├── verify.sh.tmpl     # first-boot checks script (embed)
│   │   ├── extra.go           # validate + merge operator Butane snippet
│   │   └── *_test.go, testdata/*.golden.json
│   ├── bootfiles/
│   │   ├── flatcar.go         # NEW: channel→version resolve, download, verify, store
│   │   ├── flatcar_key.asc    # NEW: embedded Flatcar image signing key
│   │   └── pgp.go             # NEW: detached-signature verification
│   └── bootsrv/
│       ├── server.go          # per-family iPXE dispatch; new routes
│       ├── flatcar.go         # NEW: /boot/ignition/{token}, /boot/flatcar/{version}/{file}
│       ├── verify.go          # NEW: POST /boot/verify/{token}, TCP 22 probe
│       └── token.go           # SeedPayload + OSFamily, FlatcarVersion
├── internal/service/          # profile/artifact mapping, FetchFlatcar
└── tests/
    ├── integration/flatcar_*_test.go
    └── e2e/flatcar_install_test.go (+ boot-vm.sh flags)

frontend/src/
├── api/types.ts, api/profiles.ts, api/artifacts.ts
├── components/ProfileEditor.vue          # OS selector + per-family sections
├── components/FlatcarFields.vue          # NEW
├── pages/BootFilesPage.vue               # grouped by OS/release, Fetch Flatcar dialog
└── tests/unit/*.spec.ts, tests/e2e/flatcar-profile.spec.ts
```

**Structure Decision**: same web application layout as 001 (`backend/` + `frontend/`).
Flatcar rendering gets its own `internal/netboot/ignition` package, a peer of
`autoinstall`, so the Ubuntu code path stays untouched (SC-002). The boot server
dispatches on `profile.OSFamily`.

## Complexity Tracking

| Violation | Why Needed | Simpler Alternative Rejected Because |
|-----------|------------|-------------------------------------|
| Plain HTTP for `/boot/flatcar`, `/boot/ignition`, `/boot/report` and `/boot/verify` (constitution: HTTPS wherever firmware supports it) | iPXE in common firmware builds lacks trusted CA support, and the boot listener is shared with Ubuntu as in 001. Integrity comes from OpenPGP-signed images (checked twice) and single-use, short-lived, session-bound tokens. | Separate TLS for the Flatcar-only endpoints needs certificate distribution to the live image and installed hosts, which is out of scope. Tracked as follow-up for 001 and 002 together. |
| Installed hosts contact netbootd once (verify callback) | Constitution III requires verification before "ready", and only the host can see its disk layout and services. | Server-side SSH needs netbootd to hold a root-equivalent private key for every host (worse for constitution IV). |
