# Validation Report: 003-flatcar-lifecycle

## Baseline (T001, 002 at ea95d55)

- `go build ./...` and `go test ./internal/...`: pass.
- Backend coverage: 83.0% overall; `internal/netboot/ignition` 93.8%. Source: 002 validation report.
- Frontend: 131/131 Vitest tests pass; statement coverage is 90.6%.
- 002 goldens are captured in `backend/internal/netboot/ignition/testdata/baseline_002/` (T002).

## Implementation results (2026-12-18)

### Backend

- `go build ./...`, `go vet ./...`, `go vet -tags e2e ./tests/e2e/`: pass.
- `make -C backend lint` (golangci-lint + `check-nebraska-recipe`): 0 issues; all recipe cases pass.
- `make -C backend test` (unit + testcontainers integration, `-race`): pass. Total coverage **85.0%** (baseline 83.0%). Per-package function averages: `ignition` 96.9%, `biz` 91.8%, `bootfiles` 88.1%, `service` 84.8%, `data` 83.9%, `bootsrv` 77.7%.
- Size limits: no changed hand-written file exceeds 800 lines. Functions over 50 lines were split, except `newApp` and `start` in `cmd/netbootd/app.go`. Those two were already over the limit at 002 (135 and 107 lines); they are now shorter (132 and 101), and splitting them further is left as pre-existing debt.

### Frontend

- `npx vitest run`: 17 files, **209 tests pass**. The baseline was 14 files and 131 tests.
- `npm run lint` and `npx vue-tsc --noEmit`: clean.
- `npx vitest run --coverage`: **92.8%** statements, 81.0% branches, 94.0% functions. The baseline was 90.6% statements.
- Largest changed files:
  - `ProfileEditor.vue`, 513 lines;
  - `BootFilesPage.vue`, 500;
  - `MachineDialog.vue`, 412 (its form model moved to `utils/machineForm.ts`).
- Mirrored Compose versions come from the `compose_sysext` artifact rows, since there is no dedicated endpoint. The server's 422 on `compose_version` stays authoritative.
- A wipe kept checked while the data disk changes counts as arming. It asks for confirmation, which matches the server rule that a changed disk disarms the wipe.
- The Playwright e2e specs were not extended or run.

### Security review (T067)

An independent review covered the preflight, verify, sysext route, wipe flag, pins, `package_dir`, `butane_extra` reserved paths, the Nebraska recipe and the new endpoints. It found **no CRITICAL or HIGH** issues. The following MEDIUM and LOW findings were fixed, each with a regression test:

| Finding | Fix |
|---|---|
| M1: the preflight failed open when `wipefs`/`lsblk` errored, so a populated disk could read as blank | It now fails closed: `data_disk_probe_failed`. It also requires a whole disk (`data_disk_not_a_disk`). `pf_field` is anchored so `TYPE` no longer matches `FSTYPE`. |
| M2: an armed wipe carried over to a changed `data_disk` | Changing or clearing the disk disarms the wipe unless the same update re-arms it. Re-arming with a new disk records a new `data_wipe_armed`. |
| M3: the open sysext route wrote an event per request (unknown versions, Range requests) and re-hashed a tampered file on every request | Only full GETs are recorded. Refusals are logged at debug level. A tampered file is reported once, and its verdict is cached per (path, size, mtime, pin). Bytes are hashed and served from one open file, which removes the TOCTOU (also covers L4). |
| M4: `check-recipe.sh` was bypassable (commented auth, a second `-auth-mode`, literal text around `${VAR:?}`, renamed or host-networked postgres) | Comments are stripped; exactly one literal `-auth-mode=oidc\|github` is required; secret values must be exactly `${VAR:?}`; the check finds the database by its image. Seven new reject cases. |
| L2: `chmod` of the published temp file followed symlinks | `chmodNoFollow`: `O_NOFOLLOW` plus `fchmod`. |
| L5: a bare hash line in SHA256SUMS could shadow the real entry | A bare hash is accepted only when it is the whole listing. |
| L6: the `compose_available` retry loop never retried (`head` status) | It now takes docker's status. A harness test runs the block under verify.sh's own `set -u`. |
| L7: reserved-path gaps | Reserved now: `/var/lib/extensions/`, `/run/extensions/`, `/usr/local/lib/extensions/`, `/etc/fstab`, and links whose target is in or above a reserved path. |

Accepted or documented instead of changed:
- L1: a concurrent pinned-upload race is operator-only; the sysext route still refuses bytes that do not match the pin.
- L3: a deleted update payload stays published in `package_dir`. This is deliberate, since a Nebraska package may still reference it, and the README covers manual removal.
- The remaining items are documented in `deploy/nebraska/README.md` ("Hardening notes"): TLS in front of Nebraska, OIDC secrets on the command line, URL-safe DB password, digest pinning. Also documented in `docs/operations.md`: the wipe stays in the installed Ignition config.

### Deviations from the plan / contracts

- The wipe flag is consumed in `SessionRepo.Create` (same transaction, `SELECT … FOR UPDATE`), not in a separate usecase step (T025).
- Upstream publishes only a `.sha256` for the update payload, no `.sig` (research R5); the payload is verified against it and pinned. `contracts/admin-api.md` was corrected.
- Proto field numbers, in `contracts/admin-api.md`:
  - Profile: 28–36;
  - ProfileInput: 24–32;
  - Machine: 14–16;
  - Session: 11.
- Added `GetUpdatePackage` (`GET /api/v1/artifacts/update-packages/{version}`) for the Boot Files "Flatcar updates" group.
- Fixed a pre-existing 002 bug: a non-UUID `uploaded_by` ("startup", "api") failed the uuid cast. `uploaded_by` is now recorded only for operator UUIDs.

### Not run here (no `/dev/kvm` on this host)

- T035, T050, T064 (e2e), T070 (quickstart and the 002/Ubuntu e2e regressions) and T071 (fleet staggering) need KVM. The e2e suite (`tests/e2e/flatcar_lifecycle_test.go`) compiles under `-tags e2e`. Run it with `make -C backend test-e2e` on a KVM host, then follow quickstart.md and the T071 steps there.

## Nebraska deployment (post-implementation)

- Added `deploy/docker-compose.nebraska.yml`, an opt-in layer over `docker-compose.prod.yml`. It has three services:
  - `nebraska-init` creates `artifacts/nebraska` owned by uid 65534;
  - `nebraska-db` is Postgres 16 on an internal-only network;
  - `nebraska` serves `/packages` from a subpath of netbootd's `artifacts` volume, so the published payloads are hard links. It reads the DB password from a Docker secret at start.
- Both compose files now target **Nebraska 4.x**. The original recipe used 2.x flags that 4.x rejects at startup: `-oidc-client-secret` and `-oidc-session-*`. Changes:
  - OIDC is a public PKCE client and needs `-oidc-audience`;
  - the client ID is passed through `NEBRASKA_OIDC_CLIENT_ID`;
  - the packages path must be writable by Nebraska, because Nebraska 4.x checks at startup that it can create files there. So it is no longer mounted read-only, which changes research R5.
- `check-recipe.sh` now checks both files, with 20 reject and accept cases:
  - Docker secret files (`/run/secrets/…`, `$(cat /run/secrets/…)`) are accepted as secret sources;
  - a postgres service may join only networks declared `internal: true`.
- Smoke run on Docker 29.1.3 with `ghcr.io/flatcar/nebraska:4.0.3`:
  - With OIDC and an unreachable issuer, everything up to OIDC discovery passes (secret, DB connection, packages-path check), then Nebraska exits as expected.
  - With a throwaway noop-auth override, which is not committed, the following works:
    - the init step creates the directory;
    - a root-written file in the shared volume is served at `/flatcar/`;
    - `/v1/update/` answers a `track="stable"` check with `noupdate`;
    - the seeded Flatcar application and its channels are present.
  - The scratch project was removed afterwards.
- Added the operator guide `docs/nebraska.md`. Writing it turned up a gap: a payload mirrored before `package_dir` was set was never published, because fetch reported it as `already_present`.
  - netbootd now publishes the missing `.gz`/`.json` at startup (`bootfiles.PublishMissing` over `ArtifactStore.ListByKind`).
  - `published` in the package values now reflects the files on disk.
  - Covered by unit tests and an integration test (`TestPublishMissingBacklog`).

## Hardware validation on Proxmox (2026-12-20)

Ran on a Proxmox VE 9.1 KVM host (node `pv`), since the dev box has no `/dev/kvm`.
Built netbootd from this branch (`make build-release`, Flatcar **4757.2.6**,
Docker Compose **5.8.1**) and deployed it with `deploy/proxmox/install-guest.sh`
into an Ubuntu 24.04 server VM (netbootd + Nebraska + Postgres/Timescale + NFS +
nginx). An isolated bridge `vmbr1` carried the provisioning network
(`10.0.14.0/24`); the server VM NATs it to the internet. A second VM
(SeaBIOS, 2 disks: scsi0 OS, scsi1 data) was the Flatcar target.

### Mirror / Nebraska (quickstart §1 — US2, US3)

- Startup auto-fetch stored and pinned the Flatcar image, the **flatcar_update**
  payload, and the **compose_sysext 5.8.1**; `package_dir` held
  `flatcar-amd64-4757.2.6.gz` + `.json`. Nebraska serves them; its UI/API return
  401 unauthenticated (constitution IV).

### US1 — data disk that survives reinstall (quickstart §2) — **PASS, end to end**

All runs reached `completed` (after the fixes below). Observed on the host:

- §2.1–2.2 install, 2 disks → verify all green: `data_disk_mounted` (/dev/sdb1),
  `docker_on_data_disk` (docker+containerd on sdb1), `compose_available 5.8.1`,
  `update_conf` (internal Nebraska, locksmithd active), `root_disk`, `prod_address`.
- §2.3 the `web` Compose stack came up from the pinned sysext
  (`netbootd-compose@web` active, nginx container serving on :8088).
- §2.4 reinstall **without** wipe: marker, a fingerprint file, the pulled image and
  the data-fs UUID (`b474eb76…`) were all **intact** — data survived.
- §2.5 arm `wipe_data_next_install` → provision cleared the machine flag and set
  `session.data_wipe_requested` **atomically**; after reinstall the data disk was
  reformatted (new UUID `ab2c472b…`), `/var/lib/apps` empty, image gone. One-shot.
- §2.6 data disk formatted xfs/label=backup (profile says ext4) → reinstall refused
  at preflight with `install_report reason=data_disk_foreign found="xfs label=backup"`;
  both disks were **byte-identical** before and after (sha256 of each LV unchanged).

### US2 — updates (quickstart §3) — core verified

`update.conf` is rendered correctly (`GROUP=stable`,
`SERVER=http://10.0.14.3:8000/v1/update/`), locksmithd active with the
`reboot` strategy, and the verify `update_conf` check passes. The full windowed
**reboot-timing** test (register a newer version in Nebraska, observe no reboot
before the window and a reboot inside it) was **not run** — it needs an older base
version installed plus a newer one registered; deferred.

### Bugs found on hardware and fixed (both pre-existing 002 hardening)

1. **Flatcar host firewall never applied.** `hardening()` writes the ruleset to
   `/var/lib/nftables/rules-save`, but Flatcar's stock `nftables.service` loads
   `/etc/nftables/rules/main.nft` (and `flush ruleset`s). That file does not exist,
   so the unit's `ConditionPathExists` fails, the service stays inactive, and no
   `table inet netbootd` is loaded — the host boots with **no input firewall**, and
   every Flatcar session fails `firewall_active`. Fix: a `10-netbootd.conf` drop-in on
   `nftables.service` repoints `ConditionPathExists`/`ExecStart`/`ExecReload` at
   `rules-save` (idempotent, leaves Docker's tables alone). `backend/internal/netboot/ignition/harden.go`.
2. **verify races locksmithd.** `netbootd-verify.service` was not ordered after
   `locksmithd.service`, so `update_conf`'s one-shot `systemctl is-active locksmithd`
   could run a split second before locksmithd went active (seen: locksmithd active at
   13:24:41, verify failed at 13:24:42). Fix: add `locksmithd.service docker.service`
   to the unit's `After=`. `backend/internal/netboot/ignition/render.go`.

After both fixes, re-provisioned sessions reached `completed` deterministically.

### Test impact of the fixes (action needed)

The fixes change the rendered Ignition for every Flatcar target, so in
`internal/netboot/ignition` the per-feature goldens (`compose_stacks`,
`datadisk_keep/_wipe`, `update_internal_window`, `install_core_static`,
`install_user_password_dhcp`) need `-update`, and `TestRenderMatches002Baseline`
(SC-008 guard) flags the nftables-dropin and verify `After=` deltas. No other
tests fail. **Decision pending** on how to land these: (a) fold into this branch —
regenerate goldens, refresh `testdata/baseline_002/`, and widen the SC-008 tolerance
to list the firewall/verify deltas as intentional; or (b) ship them as a separate
002-hardening fix with its own baseline bump. Not committed.
