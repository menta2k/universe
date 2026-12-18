# Tasks: Flatcar Container Linux Installation

**Input**: Design documents from `/specs/002-flatcar/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/boot-protocols.md, contracts/admin-api.md, quickstart.md

**Tests**: REQUIRED. Constitution III makes TDD mandatory, with ≥80% coverage and unit, integration and e2e tiers. Within each story, write the test tasks first and confirm they FAIL before implementing.

**Organization**: tasks are grouped by user story:
- US1: unattended install, hardened and verified (P1)
- US2: profile management (P1)
- US3: verified local boot files (P2)

Paths are relative to the repo root. This revision includes the `/speckit-analyze` remediation:
- C1: first-boot verification;
- C2: hardening;
- C3: signature-checked uploads;
- U1–U3, I2, I3, G1, G3, A1 and D2.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (a different file, with no dependency on an incomplete task)
- **[Story]**: US1 / US2 / US3

---

## Phase 1: Setup (Shared Infrastructure)

- [X] T001 Add `github.com/coreos/ignition/v2 v2.28.0` and `github.com/ProtonMail/go-crypto` to `backend/go.mod`. Run `go mod tidy` and confirm `go build ./...` passes (research R4, R7).
- [X] T002 [P] Download the Flatcar image signing key from https://www.flatcar.org/security/image-signing-key/Flatcar_Image_Signing_Key.asc into `backend/internal/netboot/bootfiles/flatcar_key.asc`. Record its primary fingerprint `F88CFEDEFF29A5B4D9523864E25D9AED0593B34A` in a header comment of `backend/internal/netboot/bootfiles/pgp.go` (create the file with `package bootfiles` and a `//go:embed flatcar_key.asc` var only).
- [X] T003 [P] Create package skeleton `backend/internal/netboot/ignition/doc.go` (package comment: "renders Flatcar Ignition install/target configs from Butane; never returns partial documents") and an empty `backend/internal/netboot/ignition/testdata/` directory with a `.gitkeep`.

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: the OS family and generic release across DB, biz, proto and config, the `verifying` session state, and OpenPGP verification of every Flatcar file however it arrives. Every story depends on this.

**⚠️ No user story work can begin until this phase is complete. Ubuntu behaviour must stay byte-identical (SC-002).**

### Tests first

- [X] T004 [P] Write `backend/internal/biz/osfamily_test.go`. It covers:
  - parsing and validation of `OSFamily` (`ubuntu`, `flatcar`, invalid);
  - release validation per family (jammy/noble; stable/beta/alpha);
  - Flatcar version format `^\d+\.\d+\.\d+$`;
  - `ParseFirewallAllow`: `tcp/22`, `udp/8472` and `tcp/30000-32767` are ok; `http/80`, `tcp/0`, `tcp/70000` and `tcp/10-5` are rejected; more than 64 entries are rejected;
  - `ValidInstallDisk`: `/dev/sda` and `/dev/disk/by-path/pci-0000:00:1f.2-ata-1` are ok; `/dev/../etc`, `sda` and a 256-character path are rejected (data-model.md).
- [X] T005 [P] Write `backend/tests/integration/migrate_flatcar_test.go`. Starting from a DB at migration 0006 with Ubuntu profiles, artifacts and sessions, migrate up to 0008 and assert:
  - `os_family='ubuntu'`, and `release` equals the old `ubuntu_release`;
  - `session_state` accepts `verifying`, and `sessions.verifying_since` and `sessions.install_started_at` exist;
  - the CHECK constraints reject `flatcar`+`jammy`, `ubuntu`+`install_disk='/dev/sda'`, `ubuntu` with a non-empty `firewall_allow`, and `flatcar` with zero SSH keys;
  - migrating down succeeds when there are no Flatcar rows.
- [X] T006 [P] Add a regression golden test to `backend/internal/netboot/autoinstall/render_test.go`: `TestRender_UbuntuUnchangedAfterOSFamily`. It renders the existing fixture profile, now carrying `OSFamily: biz.OSUbuntu, Release: "noble"`, and compares it with a golden captured BEFORE any Phase 2 change, stored at `backend/internal/netboot/autoinstall/testdata/ubuntu_noble.golden.yaml`. Capture the golden first, on the current code.
- [X] T007 [P] Write `backend/internal/conf/conf_flatcar_test.go`. It checks:
  - defaults: `boot_files.flatcar.channels` is `[]`, `pinned` is `[]`, `base_url` is empty, `boot.debug=false`, `boot.verify_url=""` (meaning the external URL), `boot.verify_timeout=30m` and `boot.flatcar_install_timeout=90m`;
  - validation errors for an unknown channel, a pin with a malformed version or unknown channel, and a non-positive timeout.
- [X] T008 [P] Write `backend/internal/netboot/bootfiles/pgp_test.go`. Generate a throwaway OpenPGP key in the test and cover:
  - a valid detached signature verifies;
  - a tampered payload fails;
  - a signature from a different key fails;
  - the embedded Flatcar key parses and has primary fingerprint `F88CFEDE…0593B34A`;
  - a `signing_key_file` override replaces the embedded key.
- [X] T009 [P] Extend `backend/tests/integration/artifact_api_test.go` (C3). Configure the test keyring. Then:
  - a multipart upload of `os_family=flatcar`, kind `flatcar_image`, release `stable`, version `1.2.3` with a valid `signature` part stores two artifacts: the image and its `signature`;
  - a missing `signature` part returns `400 SIGNATURE_INVALID`;
  - a tampered image returns `400 SIGNATURE_INVALID`, and nothing is in the list or on disk;
  - a `media_verify` event is recorded with `triggered_by=upload:<operator>`;
  - Ubuntu uploads still need no signature.

### Implementation

- [X] T010 Create `backend/internal/data/migrations/0007_os_family_enums.up.sql`/`.down.sql`:
  - `CREATE TYPE os_family AS ENUM ('ubuntu','flatcar')`;
  - `ALTER TYPE artifact_kind ADD VALUE 'flatcar_image'`;
  - `ALTER TYPE artifact_kind ADD VALUE 'signature'`;
  - `ALTER TYPE session_state ADD VALUE 'verifying'`.

  The down migration drops the `os_family` type only. Enum values cannot be removed, so document that in a comment.
- [X] T011 Create `backend/internal/data/migrations/0008_os_family_columns.up.sql`/`.down.sql` per research R9 and the data-model.md constraints:
  - `profiles`: add `os_family` (NOT NULL, default `ubuntu`), `release text`, `flatcar_version text NOT NULL DEFAULT ''`, `install_disk text NOT NULL DEFAULT ''`, `firewall_allow text[] NOT NULL DEFAULT '{}'` and `butane_extra text NOT NULL DEFAULT ''`. Backfill `release`, set it NOT NULL, drop `ubuntu_release`, and add the 4 CHECKs from data-model.md.
  - `artifacts`: add `os_family` (NULL), `release text NULL` and `version text NOT NULL DEFAULT ''`. Backfill, drop `ubuntu_release`, and replace the kernel/initrd CHECK with `kind NOT IN ('kernel','initrd','flatcar_image','signature') OR release IS NOT NULL`. Add a unique index on `(os_family, release, version, kind, filename)` and an index on `(version)`.
  - `sessions`: add `verifying_since timestamptz NULL` and `install_started_at timestamptz NULL` (research R14).
  - The down migration reverses this and raises an exception if Flatcar rows or `verifying` sessions exist.

  This makes T005 pass.
- [X] T012 Create `backend/internal/biz/osfamily.go` with:
  - `type OSFamily string` and the constants `OSUbuntu`, `OSFlatcar`;
  - `type FlatcarChannel` with `stable|beta|alpha`;
  - `ValidateRelease(fam OSFamily, release string) error`;
  - `ValidFlatcarVersion(v string) bool`;
  - `CompareFlatcarVersions(a, b string) int`, a numeric per-component compare;
  - `ParseFirewallAllow([]string) error`;
  - `ValidInstallDisk(string) bool`.

  Keep `UbuntuRelease` as an alias type for Ubuntu-only code. This makes T004 pass.
- [X] T013 Extend `biz.Profile` and `biz.ProfileInput` in `backend/internal/biz/profile.go`:
  - add `OSFamily`, `Release string`, `FlatcarVersion` and `InstallDisk`;
  - add `FirewallAllow []string` and `ButaneExtra`;
  - keep the `UbuntuRelease` field, derived from `Release` when `OSFamily==OSUbuntu`.

  An empty `OSFamily` on input defaults to `OSUbuntu`, and an empty `Release` falls back to `UbuntuRelease` (admin-api.md back-compat). Do not add the Flatcar validation rules yet (that is US2, T052).
- [X] T014 Add `SessionVerifying` to the session state constants and `VerifyingSince`, `InstallStartedAt *time.Time` to `biz.Session` in `backend/internal/biz/session.go`. Add `SetVerifying(ctx, id, at)`, `ListVerifyingOlderThan(ctx, cutoff)`, `MarkInstallStarted(ctx, id, at) (bool, error)` (sets only when NULL) and `ListInstallingOlderThan(ctx, cutoff)` to the `SessionRepo` interface, and change `ListActiveOlderThan` to exclude sessions with `install_started_at` set. Leave behaviour unchanged for now (US1 wires it up).
- [X] T015 Extend `biz.Artifact`, `ArtifactKind` (`ArtifactFlatcarImage`, `ArtifactSignature`) and `ArtifactRepo` in `backend/internal/biz/artifact.go`:
  - `GetByReleaseKind` becomes `GetByKey(ctx, key ArtifactKey, kind)`, where `ArtifactKey{OSFamily, Release, Version}`. For Flatcar, matching uses `Version` alone when `Version != ""`, whatever the release (U1).
  - Add `ArtifactKey.BootPath()`, which returns `noble` or `flatcar-4757.2.5`.
  - Add `ParseBootKey(s string) (ArtifactKey, error)`.
  - Add `ListFlatcarVersions(ctx, channel) ([]string, error)`, which returns only complete sets.
  - `ReferencedByRelease` becomes `ReferencedBy(ctx, ArtifactKey, kind)`.

  Update all callers in `backend/internal/biz/artifact_usecase.go`, `backend/internal/netboot/bootfiles/fetcher.go` and `backend/internal/netboot/bootsrv/server.go` so Ubuntu behaviour is unchanged.
- [X] T016 Update `backend/internal/data/profile_repo.go` to read and write `os_family`, `release`, `flatcar_version`, `install_disk`, `firewall_allow` and `butane_extra` (replacing `ubuntu_release`). Update `backend/internal/data/session_repo.go` for `verifying`, `verifying_since` and `install_started_at` (`SetVerifying`, `ListVerifyingOlderThan`, `MarkInstallStarted` with `WHERE install_started_at IS NULL`, `ListInstallingOlderThan`, and `ListActiveOlderThan` adding `AND install_started_at IS NULL`). Update `backend/internal/data/artifact_store.go` to implement the T015 interface:
  - store Flatcar files flat as `flatcar-<version>-<upstream name>` (`biz.FlatcarStoredName`; `filename` is UNIQUE);
  - `ReferencedBy` follows the data-model.md rule: a profile pins the version (matched by version), or the version is the newest of a channel an unpinned profile uses.
- [X] T017 Implement `backend/internal/netboot/bootfiles/pgp.go`: `LoadKeyring(overridePath string)` (embedded by default) and `VerifyDetached(keyring, data io.ReadSeeker, sig io.Reader) error` using `ProtonMail/go-crypto/openpgp`. This makes T008 pass.
- [X] T018 Update `backend/api/netboot/v1/profile.proto`:
  - Profile fields 22–27 and ProfileInput fields 18–23 per admin-api.md (including `firewall_allow`);
  - `PreviewProfileReply.warnings = 3`;
  - `CloneProfileRequest.os_family = 3`;
  - mark `ubuntu_release` deprecated, and document that `PreviewProfileReply.user_data` holds Ignition JSON for Flatcar (D2).

  Update `backend/api/netboot/v1/artifact.proto`:
  - `BootArtifact` fields 10–12;
  - the `FetchFlatcar` RPC with `FetchFlatcarReply.state` (I2).

  Update `backend/api/netboot/v1/session.proto`: document the `verifying` state value.

  Add `UPSTREAM_UNAVAILABLE` and `SIGNATURE_INVALID` to `backend/api/netboot/v1/error_reason.proto`.

  Regenerate with `make -C backend proto`. Commit the generated `*.pb.go` files.
- [X] T019 Map the new fields in `backend/internal/service/profile_service.go`, `backend/internal/service/artifact_service.go` and `backend/internal/service/session_service.go`:
  - fill `ubuntu_release` on output for Ubuntu rows only;
  - return `Unimplemented` from `FetchFlatcar` for now (US3 implements it).
- [X] T020 Implement signature-checked Flatcar uploads (C3) in `backend/internal/service/artifact_service.go` (the multipart handler) and `backend/internal/biz/artifact_usecase.go`:
  - for `os_family=flatcar` and kind `kernel`, `initrd` or `flatcar_image`, require `signature`, `release` and `version` parts;
  - spool the upload to a temp file and call `bootfiles.VerifyDetached` through a `biz.SignatureVerifier` interface (injected in `backend/cmd/netbootd/app.go`, so biz does not import netboot);
  - store nothing on failure (`SIGNATURE_INVALID`);
  - for `flatcar_image`, also save the `signature` artifact;
  - record `media_verify` with `triggered_by=upload:<operator id>`. Add `PhaseMediaVerify` and `PhaseVerifyReport` to `backend/internal/biz/event.go`.

  This makes T009 pass.
- [X] T021 Add `BootFiles.Flatcar` to `backend/internal/conf/conf.go`: `AutoFetch`, `Channels []string`, `Pinned []struct{Channel, Version}`, `BaseURL` and `SigningKeyFile`. Add `Boot.Debug`, `Boot.VerifyURL`, `Boot.VerifyTimeout` (default 30m) and `Boot.FlatcarInstallTimeout` (default 90m), with validation. Document all of them in `backend/configs/netbootd.example.yaml`. This makes T007 pass.
- [X] T022 Run `go test ./...` in `backend/`. T004–T009 must pass, and every existing test must pass unchanged. Fix any fallout from the 001 tests that referenced `ubuntu_release` in `backend/tests/integration/data_repo_test.go` and `backend/tests/integration/profile_api_test.go`.

**Checkpoint**: the schema, types and API carry an OS family and the `verifying` state. Every way a Flatcar file can arrive is signature-checked, and Ubuntu is unchanged.

---

## Phase 3: User Story 1 - Install Flatcar on a machine unattended (Priority: P1) 🎯 MVP

**Goal**: a machine with a Flatcar profile and an active session netboots, installs from the local mirror, reports, reboots into a **hardened** system, passes **first-boot verification**, and is reachable over SSH (key only) on its production IP. Only then is the session `completed` and the machine `installed`.

**Independent Test**: insert a Flatcar profile directly (repo/SQL) and upload signed Flatcar files with `deploy/scripts/upload-boot-files.sh --flatcar`. Then run quickstart §3 (`TestFlatcarInstall`). This story needs neither the US2 validation/UI nor the US3 fetcher.

### Tests for User Story 1 ⚠️ (write first, must fail)

- [X] T023 [P] [US1] Write `backend/internal/netboot/ignition/network_test.go`. It covers:
  - the production `.network` unit (Address, Gateway, multiple DNS entries, falling back to profile `DefaultDNS`);
  - the provisioning `Unmanaged=yes` unit, which uses the lowercase boot MAC;
  - no units when `InstallNetwork` is unset;
  - rejection of a newline or `__` inside the input values (research R5).
- [X] T024 [P] [US1] Write `backend/internal/netboot/ignition/harden_test.go` (research R11). It covers:
  - `sshd_config` contains `PasswordAuthentication no`, `KbdInteractiveAuthentication no`, `AuthenticationMethods publickey` and `PermitRootLogin no`;
  - the nftables ruleset has `table inet netbootd` with input `policy drop`, and accepts lo, `ct state established,related`, ICMP/ICMPv6, `tcp dport 22`, and each `firewall_allow` entry rendered correctly (`tcp dport 6443 accept`, `udp dport 8472 accept`, `tcp dport 30000-32767 accept`);
  - the ruleset has no forward chain;
  - the ruleset parses with `nft -c -f` when `nft` is on PATH (skipped otherwise).
- [X] T025 [P] [US1] Write `backend/internal/netboot/ignition/render_test.go`. Using `Input{Machine, Profile, Session, BootURL, VerifyURL, Token, VerifyToken, FlatcarVersion, Debug}`:
  - golden files `testdata/install_core_static.golden.json` (no username, prod net) and `testdata/install_user_password_dhcp.golden.json` (named user with a hash, no prod net);
  - assert `ignition.version == "3.4.0"`;
  - assert `netbootd-install.service` is enabled;
  - assert `install.sh` contains `flatcar-install -d /dev/sda -V 4757.2.5 -b http://boot:8082/boot/flatcar -i /opt/netbootd/target.ign` and the report URL;
  - assert the decoded `target.ign` has the users, hostname, network units, `/etc/ssh/sshd_config`, `/var/lib/nftables/rules-save`, an enabled `nftables.service`, and an enabled `netbootd-verify.service` whose environment has the verify URL `<verify_url>/boot/verify/<verify token>`, plus `/opt/netbootd/verify.sh` (mode 0700) with all six checks from research R12;
  - assert the install token does not appear in the target config;
  - assert the target config contains the `__ROOT_DISK_ID__` placeholder exactly once (inside `verify.sh`), and that `install.sh` contains the `disk_identity` function and its substitution;
  - nil, empty and invalid inputs return an error and an empty string.
- [X] T026 [P] [US1] Write `backend/internal/netboot/ignition/cmdline_test.go`. It covers:
  - `Cmdline(in)` produces `flatcar.first_boot=1 ignition.config.url=<boot>/boot/ignition/<token> console=tty0 console=ttyS0` plus `kernel_cmdline_extra`;
  - `flatcar.autologin` is added only when `Debug` is set;
  - newline or CR injection is rejected.
- [X] T027 [P] [US1] Extend `backend/internal/biz/session_test.go` and `backend/internal/biz/session_sweeper_test.go` (mocks). They cover:
  - `ReportInstall(ok)` on a Flatcar session gives `verifying` with `verifying_since` set, the machine still `installing`, and the `install_report` event recorded;
  - on an Ubuntu session the result is unchanged (`completed`);
  - `ReportVerify` with all checks passing and the probe ok gives `completed` and `installed`;
  - a failed check gives `failed` with evidence listing the failed names;
  - a failed probe gives `failed` with `ssh_probe` evidence;
  - a missing required check gives `failed` with reason `verify_malformed`;
  - a session not in `verifying` gives `ErrConflict`;
  - the sweeper fails `verifying` sessions past `verify_timeout` with reason `verify_timeout`, and leaves fresh ones alone;
  - **F1**: an `active` Flatcar session with `install_started_at` 70m ago (stale timeout 60m, install timeout 90m) is **not** swept;
  - at 95m it is swept as `failed` with reason `install_timeout`;
  - an `active` session without `install_started_at` past 60m is still swept as stale, as in 001;
  - cancelling a `verifying` session gives `failed`.
- [X] T028 [P] [US1] Write `backend/internal/netboot/bootsrv/flatcar_test.go` (httptest, fakes for `BootUsecase` and `ArtifactSource`). It covers:
  - the iPXE script for a Flatcar session matches contracts §3.1, ignores the NFSRoot/ServeISO options, and resolves the pinned version (by version alone, U1) or else the newest complete set for the channel, storing it in the token payload;
  - missing files produce the `missing boot files` script and an `ipxe_script/error` event;
  - `GET /boot/ignition/{token}` returns 200 JSON, 403 for a bad token, and 500 for a render error with an empty body;
  - a successful Ignition fetch extends the install token TTL to `flatcar_install_timeout`, calls `MarkInstallStarted` (and a second fetch does not move it), and issues the verify token once, reusing it on a second fetch (U3, F1);
  - `GET|HEAD /boot/flatcar/{ver}/flatcar_production_image.bin.bz2` returns 200 with Content-Length and serves Range; any other filename, or a version failing `ValidFlatcarVersion`, returns 404;
  - the Ubuntu iPXE output is byte-identical to before.
- [X] T029 [P] [US1] Write `backend/internal/netboot/bootsrv/verify_test.go`. It covers `POST /boot/verify/{token}` per contracts §3.6:
  - 204 calls `ReportVerify` with the checks and the probe result;
  - the probe targets the production address when one is set, and the request source IP otherwise (use an injected `Prober` fake);
  - 403 for an install-purpose token or an unknown token;
  - 400 for a body over 16 KiB or malformed JSON;
  - 409 is passed through;
  - the token is burned after 204.
- [X] T030 [P] [US1] Write `backend/tests/integration/flatcar_bootflow_test.go` (testcontainers Postgres and Valkey, real bootsrv, and a fake `Prober` that succeeds). It seeds a Flatcar profile, a machine with `install_network` and a fake complete artifact set, then starts a session and walks these steps:
  1. iPXE
  2. ignition
  3. mirror HEAD/GET
  4. install report with `status=ok`, which gives session `verifying`; iPXE then returns `exit`
  5. `POST /boot/verify/{verify token}` with all checks ok, which gives session `completed` and machine `installed`

  It also asserts both tokens are burned and the events are recorded in order with `os_family=flatcar` and `flatcar_version`. Extra cases:
  - install `status=failed` with `log_tail`: session `failed`, log tail stored;
  - verify with `firewall_active.ok=false`: session `failed`;
  - no verify within a 2s `verify_timeout` (run the sweeper once): session `failed` with reason `verify_timeout`;
  - with `stale_session_timeout=1s` and `flatcar_install_timeout=1h`: after the Ignition fetch, sleep 2s and run the sweeper, and the session is still `active`; then set `flatcar_install_timeout=1s` and sweep, and it is `failed` with reason `install_timeout` (F1).
- [X] T031 [P] [US1] Extend `frontend/tests/unit/session-timeline.spec.ts` and `frontend/tests/unit/sessions.store.spec.ts`. A `verifying` state chip renders, and a `verify_report` event renders its checks as a pass/fail list with details.

### Implementation for User Story 1

- [X] T032 [P] [US1] Implement `backend/internal/netboot/ignition/network.go` (makes T023 pass). Render a Butane `storage.files` fragment for `/etc/systemd/network/00-netbootd-prod.network` (`[Match] MACAddress=__PROD_MAC__`) and `00-netbootd-prov.network` (`[Match] MACAddress=<boot mac>`, `[Link] Unmanaged=yes`), per research R5.
- [X] T033 [P] [US1] Implement `backend/internal/netboot/ignition/harden.go` (makes T024 pass). Render a Butane fragment with the following:
  - `/etc/ssh/sshd_config` (mode 0600, `overwrite: true`);
  - `/var/lib/nftables/rules-save` built from `firewall_allow`;
  - `systemd.units[nftables.service] enabled: true`.
- [X] T034 [US1] Add `backend/internal/netboot/ignition/target.butane.tmpl`, `install.butane.tmpl` and `verify.sh.tmpl` (`//go:embed`), all `variant: flatcar`, `version: 1.1.0`, per contracts §3.3:
  - *Implemented as*: the Butane documents are built as Go structs and JSON-encoded (JSON is valid YAML), so no operator value is spliced into YAML text; only the shell scripts are templates (`ignition/scripts/{install,verify,diskid}.sh.tmpl`). Every file is an explicit percent-encoded data URL (`NoResourceAutoCompression`), so the `__PROD_MAC__`/`__ROOT_DISK_ID__` placeholders stay visible to `sed`. Single-NIC: the prod unit sorts before the prov unit and wins (networkd applies the first matching file).
  - **target**: users per research R6 (`core`, or a named user with groups `sudo`/`docker`), `/etc/hostname`, the network, the hardening fragments, `/opt/netbootd/verify.sh` and `netbootd-verify.service` (oneshot, `After=network-online.target sshd.socket nftables.service`, `ConditionPathExists=!/var/lib/netbootd/verified`, `Environment=NETBOOTD_VERIFY_URL=…`);
  - **disk identity (U4)**: a shared `disk_identity()` shell function (research R13: WWN, then serial, then ID_PATH from `udevadm info`), rendered from one template partial into both scripts;
  - **verify.sh**: the six checks of research R12 (`root_disk` compares `disk_identity` of the parent disk of `/` with the embedded `__ROOT_DISK_ID__` value, recording both in `detail`), JSON built with `printf` (no jq on Flatcar), curl with 10 retries, then the stamp file, then removal of the script and unit drop-in;
  - **install**: the `install.sh` file (mode 0700) with the PROD NIC detection loop (copy the semantics of `productionNetworkLateCommand` in `backend/internal/netboot/autoinstall/prodnet.go`, including the single-NIC fallback that drops the prov unit), the disk identity substitution into `target.ign` (failing the install with `status=failed` when no identity can be found), the flatcar-install call, the ERR/EXIT trap that reports failure, and the success report followed by reboot; plus the `netbootd-install.service` unit and `/opt/netbootd/target.ign` (mode 0600).
- [X] T035 [US1] Implement `backend/internal/netboot/ignition/render.go` (makes T025 and T026 pass):
  - `Input` validation, `Cmdline(in)` and `RenderInstall(in) (string, error)`;
  - to render, execute the target template, then `translate()` it, then embed the JSON in the install template, then `translate()` again;
  - `translate()` calls `config.TranslateBytes(src, common.TranslateBytesOptions{Pretty: true})` and returns an error if `len(report.Entries) > 0` or err != nil (FR-013, research R4);
  - quote every interpolated shell value with a `shq` helper;
  - keep each function under 50 lines.
- [X] T036 [US1] Implement the session lifecycle in `backend/internal/biz/session.go` and `backend/internal/biz/session_sweeper.go` (makes T027 pass):
  - `ReportInstall` branches on the profile's OS family: Flatcar with `ok` calls `SetVerifying`;
  - new `ReportVerify(ctx, sessionID, checks []VerifyCheck, probe ProbeResult) error`, which records `verify_report` and finishes `completed`/`installed` or `failed`;
  - the sweeper also runs `ListVerifyingOlderThan(now - verifyTimeout)`, which gives `failed` with reason `verify_timeout`;
  - the sweeper also runs `ListInstallingOlderThan(now - flatcarInstallTimeout)`, which gives `failed` with reason `install_timeout` (research R14); `ListActiveOlderThan` now skips installing sessions;
  - the cancel path in `backend/internal/biz/machine.go` accepts `verifying`.

  Pass `VerifyTimeout` and `FlatcarInstallTimeout` from config in `backend/cmd/netbootd/app.go`.
- [X] T037 [US1] Extend `backend/internal/netboot/bootsrv/token.go`:
  - add `OSFamily`, `FlatcarVersion`, `Purpose` (`install`|`verify`; empty means install) and `VerifyToken` to `SeedPayload` (JSON omitempty, so existing Ubuntu tokens resolve unchanged);
  - add `Extend(ctx, token, ttl)` (Valkey `EXPIRE`) and `Update(ctx, token, payload)`, which keeps the TTL.
- [X] T038 [US1] Add `backend/internal/netboot/bootsrv/flatcar.go` (makes T028 pass):
  - `resolveFlatcarVersion(ctx, profile)` per research R8 (pins match by version alone);
  - `flatcarIPXE(dec, token, version)`;
  - `handleIgnition`, which resolves the token (purpose `install`), extends its TTL to `FlatcarInstallTimeout`, calls `MarkInstallStarted` through the `BootUsecase` (add it to the interface and to `backend/internal/biz/boot_facade.go`), gets or issues the verify token (TTL `FlatcarInstallTimeout+VerifyTimeout`) and stores it in the install payload, renders, and records `seed_served`;
  - `handleFlatcarMirror`, which validates the version, whitelists the 2 filenames, uses `http.ServeContent`, and records `file_served`.
- [X] T039 [US1] Add `backend/internal/netboot/bootsrv/verify.go` (makes T029 pass):
  - `handleVerify`, with `http.MaxBytesReader` set to 16 KiB, the purpose check, and a JSON decode into `[]biz.VerifyCheck`;
  - a `Prober` interface with a `tcpProber` default (`net.DialTimeout("tcp", addr:22, 5s)`);
  - call `ReportVerify`, then burn the token;
  - extend the `BootUsecase` interface and `backend/internal/biz/boot_facade.go` with `ReportVerify`.
- [X] T040 [US1] Wire it into `backend/internal/netboot/bootsrv/server.go`:
  - `handleIPXE` dispatches on `dec.Profile.OSFamily` (the Ubuntu branch is untouched);
  - register `GET /boot/ignition/{token}`, `GET /boot/flatcar/{version}/{file}` (Go 1.22 mux matches HEAD on GET routes) and `POST /boot/verify/{token}`;
  - `handleFile` parses `{release}` with `biz.ParseBootKey`;
  - `/boot/seed/{token}/*` returns 404 for Flatcar payloads, and `/boot/ignition/{token}` returns 404 for Ubuntu payloads;
  - pass `Boot.Debug`, `VerifyURL` (default: the external URL), `VerifyTimeout` and `FlatcarInstallTimeout` through the `NewServer` options from `backend/cmd/netbootd/app.go`.
- [X] T041 [US1] Run T030. Fix any problems until the integration boot flow passes (`go test ./tests/integration -run Flatcar`).
- [X] T042 [P] [US1] Add the `verifying` state to `frontend/src/components/SessionStateChip.vue` (colour: info, label "Verifying") and to the `SessionState` type in `frontend/src/api/types.ts`. Render `verify_report` checks in `frontend/src/components/SessionTimeline.vue`. This makes T031 pass.
- [X] T043 [P] [US1] Extend `deploy/scripts/upload-boot-files.sh` with `--flatcar <channel> <version> <dir>`. It uploads the kernel, initrd and image, each with its `.sig` as the `signature` part, plus `os_family=flatcar`, `release` and `version`, and fails if any `.sig` is missing. Document this in `docs/operations.md`.
- [X] T044 [US1] Extend the e2e harness:
  - `backend/tests/e2e/scripts/boot-vm.sh` gets `E2E_VM_MEM` (default unchanged, 3072 for Flatcar), an optional second NIC on the production bridge, and no internet route;
  - `backend/tests/e2e/scripts/netenv-up.sh` gets a production bridge at `192.0.2.1/24`, with netbootd reachable from it for `verify_url`.
- [~] T045 [US1] Write `backend/tests/e2e/flatcar_install_test.go` (gated on `NETBOOT_E2E=1`), following quickstart §3: — WRITTEN, NOT RUN: needs KVM, QEMU and root for the bridges, unavailable on this host (skips unless NETBOOT_E2E=1).
  - the happy path: session `verifying`, then `completed` after the verify report;
  - SSH as `core@192.0.2.50` with the key prints the hostname;
  - password SSH is refused;
  - `nft list table inet netbootd` shows `policy drop`, and port 8080 is unreachable;
  - netbooting again gets `exit`;
  - the run takes under 10 minutes;
  - the verify-timeout path (route to `verify_url` blocked, `verify_timeout=3m`) gives `failed` with `verify_timeout`;
  - the install-failure path (`install_disk=/dev/sdz`) gives `failed`, with the flatcar-install error in `log_tail`;
  - the **disk-identity path (U4)**: a 2-disk VM where the install disk has a `serial=` set and the boot order swaps kernel names (`vda`/`vdb`) on the installed boot still gives `root_disk ok`, with `detail` showing a `serial:` identity.

  This also confirms that Flatcar stable accepts Ignition 3.4.0 and that `nftables.service` loads `/var/lib/nftables/rules-save` (research R4 and R11 verify notes).

**Checkpoint**: Flatcar installs end to end, hardened and verified, with signed files uploaded manually.

---

## Phase 4: User Story 2 - Manage Flatcar profiles (Priority: P1)

**Goal**: operators create, validate, clone and preview Flatcar profiles through the API and UI. Ubuntu profiles are unchanged.

**Independent Test**: quickstart §2 (API steps 1–6 and UI step 7), with no machine booting.

### Tests for User Story 2 ⚠️

- [X] T046 [P] [US2] Extend `backend/internal/biz/profile_test.go` with table tests for FR-002–FR-005 and FR-022:
  - Flatcar rejects each Ubuntu-only field with `"not supported for flatcar"`;
  - Ubuntu rejects `install_disk`, `butane_extra`, `flatcar_version` and `firewall_allow`;
  - `install_disk` defaults to `/dev/sda` and is validated with `ValidInstallDisk`;
  - **Flatcar requires at least one SSH key**, even when a password is set;
  - the Ubuntu SSH-key-or-password rule is unchanged;
  - `firewall_allow` entries are validated with indexed field errors;
  - `os_family` cannot be changed on update.
- [X] T047 [P] [US2] Write `backend/internal/netboot/ignition/extra_test.go` for `ValidateExtra(src, installUser)` (research R10). It covers:
  - an empty snippet is ok;
  - a valid snippet that adds a unit is ok;
  - a wrong variant or version gives an error;
  - an unknown key gives the error message with a line number;
  - each conflict is rejected: the `core` or install user, `/etc/hostname`, `/etc/systemd/network/00-netbootd-x`, `/etc/ssh/sshd_config`, `/var/lib/nftables/rules-save`, `/opt/netbootd/x`, a `netbootd-foo.service` unit, and an `nftables.service` or `sshd.socket` unit (including mask);
  - a snippet over 64 KiB is rejected;
  - a merged render puts the snippet in the target config's `ignition.config.merge[0].source` as a data URL.
- [X] T048 [P] [US2] Write `backend/internal/netboot/ignition/preview_test.go` for `Preview(in)`. It covers:
  - the password hash is replaced by `<redacted>`, and both tokens by `<token>`/`<verify-token>`;
  - the target config is shown decoded, including `sshd_config`, the nftables rules and the verify unit;
  - each warning from admin-api.md appears: no prod network, no DNS, a machine netplan override ignored, no stored files for the channel.
- [X] T049 [P] [US2] Extend `backend/tests/integration/profile_api_test.go` with:
  - a create, get, update and list round trip for a Flatcar profile, including `firewall_allow`;
  - a 400 `PROFILE_INVALID` field map for Ubuntu-only fields, a missing SSH key, a bad `firewall_allow` entry, and a `butane_extra` conflict;
  - the back-compat request (only `ubuntu_release` set) creating an Ubuntu profile;
  - clone with `os_family` change resetting the fields that don't apply;
  - preview returning the Ignition JSON and warnings.
- [X] T050 [P] [US2] Extend `frontend/tests/unit/profile-editor.spec.ts` and `frontend/tests/unit/profiles.store.spec.ts` with these cases:
  - selecting Flatcar hides the Ubuntu sections and shows the channel, version, install disk, firewall ports and Butane fields;
  - the SSH keys field is marked required for Flatcar;
  - the OS selector is disabled when editing;
  - the payload omits the Ubuntu fields for Flatcar;
  - a server field-error is mapped onto `butane_extra` and `firewall_allow[n]`.
- [~] T051 [P] [US2] Write `frontend/tests/e2e/flatcar-profile.spec.ts` (Playwright). It creates a Flatcar profile in the UI, sees a validation error for a bad install disk and for `http/80`, opens the preview drawer and sees `"version": "3.4.0"`, and saves the profile. It asserts the create-and-preview flow completes in under 3 minutes of scripted interaction (SC-006, A1) by measuring elapsed time from opening the dialog to the saved toast. — WRITTEN, NOT RUN: needs the running stack.

### Implementation for User Story 2

- [X] T052 [US2] Implement per-family validation in `backend/internal/biz/profile.go`. Split it into `validateCommon`, `validateUbuntu` and `validateFlatcar`, each under 50 lines. Default the install disk. Require SSH keys for Flatcar, and validate `firewall_allow` with indexed errors. Make `os_family` immutable in `Update`. This makes T046 pass.
- [X] T053 [US2] Implement `backend/internal/netboot/ignition/extra.go`. `ValidateExtra` translates the snippet, then inspects the `v3_4/types.Config` for conflicts, including sshd, nftables and `/opt/netbootd`. The merge goes into the target template through an inline data URL. Wire `ValidateExtra` into profile create and update through a `biz.ButaneValidator` interface injected into `ProfileUsecase` (`backend/internal/biz/profile.go`, wired in `backend/cmd/netbootd/app.go`). This makes T047 pass.
- [X] T054 [US2] Implement `backend/internal/netboot/ignition/preview.go` (redaction and warnings). Make `PreviewProfile` in `backend/internal/service/profile_service.go` dispatch on `OSFamily`: Ubuntu goes through the existing autoinstall path unchanged, and Flatcar goes through `ignition.Preview`, setting `warnings`. This makes T048 pass.
- [X] T055 [US2] Extend `CloneProfile` in `backend/internal/biz/profile.go` and `backend/internal/service/profile_service.go` for the optional `os_family`, resetting fields that don't apply to the new family. Run T049 until it passes.
- [X] T056 [P] [US2] Extend the TS types and API in `frontend/src/api/types.ts` and `frontend/src/api/profiles.ts`: add `os_family`, `release`, `flatcar_version`, `install_disk`, `firewall_allow`, `butane_extra` and the preview `warnings`.
- [X] T057 [P] [US2] Create `frontend/src/components/FlatcarFields.vue`. It has:
  - a channel select (stable/beta/alpha);
  - an optional version text field (with a format rule);
  - an install disk field (default `/dev/sda`, with a hint to use `/dev/disk/by-id/...` on multi-disk hosts, research R13);
  - firewall ports as a `v-combobox` of chips, validated against `^(tcp|udp)/\d+(-\d+)?$`, with a hint that SSH (tcp/22) is always allowed;
  - a monospace Butane textarea.

  Field errors come from props.
- [X] T058 [US2] Update `frontend/src/components/ProfileEditor.vue`:
  - add an OS family toggle at the top (disabled when editing);
  - show the Ubuntu sections only for Ubuntu, and `FlatcarFields` only for Flatcar;
  - show the shared sections for both, with the SSH keys field required for Flatcar;
  - build the payload per family;
  - update `frontend/src/stores/profiles.ts` to match.

  This makes T050 pass.
- [X] T059 [US2] Update `frontend/src/components/ProfilePreviewDrawer.vue` to show JSON for Flatcar (pretty-printed, with a copy button) and the `warnings` as `v-alert`s. Show the OS family and release chip in the profile list in `frontend/src/pages/ProfilesPage.vue`. Run T051 until it passes.

**Checkpoint**: US1 and US2 both work. An operator can build and preview Flatcar profiles in the UI and install with them.

---

## Phase 5: User Story 3 - Flatcar boot files available locally (Priority: P2)

**Goal**: the daemon fetches, verifies and mirrors Flatcar files for the configured or requested channels and versions. The UI groups the files and offers a fetch.

**Independent Test**: quickstart §1 (auto-fetch, bad signature, manual upload, mirror HEAD) and the Boot Files page.

### Tests for User Story 3 ⚠️

- [X] T060 [P] [US3] Write `backend/internal/netboot/bootfiles/flatcar_test.go` (an httptest fake release server signed with the test key from T008). It covers:
  - `current/version.txt` resolves to `FLATCAR_VERSION`, and a redirect to another HTTPS host is followed (at most 5);
  - the 3 payloads and their 3 `.sig` files are downloaded and verified, then exactly 4 artifacts are stored (kernel, initrd, image, image `signature`) with `os_family=flatcar`, the channel and the version (I3);
  - every requested URL path contains `/amd64-usr/` (FR-021, G3);
  - a bad signature on any file stores nothing and emits `media_verify error`;
  - a version that is already present returns `already_present`;
  - a concurrent fetch of the same version returns `in_progress` and is de-duplicated;
  - a 404 on a pinned version returns an `UPSTREAM_UNAVAILABLE` error;
  - `triggered_by` appears on every event (G1).
- [X] T061 [P] [US3] Extend `backend/tests/integration/artifact_api_test.go` with: *Implemented as* `backend/tests/integration/artifact_flatcar_fetch_test.go`; an invalid channel returns 422 `VALIDATION_FAILED` per contracts/admin-api.md (this project maps validation to 422), not 400.
  - `POST /api/v1/artifacts/flatcar:fetch` against the fake server returns **200** with the resolved version and `state=accepted` (I2), and the artifacts appear in the list with `os_family`, `release` and `version`;
  - the `media_verify` events carry `triggered_by=<operator id>`;
  - deleting a version a profile pins (with a different channel than it was fetched under, U1) returns 409 `ARTIFACT_IN_USE`;
  - an invalid channel returns 400;
  - an unauthenticated request returns 401.
- [X] T062 [P] [US3] Extend `frontend/tests/unit/artifacts.store.spec.ts` and add `frontend/tests/unit/boot-files-page.spec.ts`. They cover grouping by OS family and release/version, and the fetch dialog calling `fetchFlatcar(channel, version)`, then showing progress from the SSE `media_verify` events.

### Implementation for User Story 3

- [X] T063 [US3] Implement `backend/internal/netboot/bootfiles/flatcar.go` with `FlatcarFetcher`:
  - `ResolveVersion(ctx, channel, version)` and `Ensure(ctx, channel, version, triggeredBy) (resolved string, state string, err error)`;
  - it downloads to a temp dir under the artifact root, verifies all 3 signatures with `pgp.go`, and only then calls `ArtifactRepo.Save` for the 4 artifacts;
  - it is HTTPS-only and follows at most 5 redirects;
  - it uses a per-version `singleflight` (golang.org/x/sync);
  - it emits a `media_verify` event for each file.

  This makes T060 pass.
- [X] T064 [US3] Wire the startup auto-fetch in `backend/cmd/netbootd/app.go`. When `boot_files.flatcar.auto_fetch` is set, run `Ensure` in the background for each configured channel (current) and each `pinned` entry, with `triggeredBy="startup"`. This is best-effort: errors are logged and the daemon keeps running, the same as the Ubuntu fetcher.
- [X] T065 [US3] Implement `FetchFlatcar` in `backend/internal/service/artifact_service.go` and the use case in `backend/internal/biz/artifact_usecase.go`:
  - validate the channel and version;
  - resolve the version synchronously, mapping failure to `UPSTREAM_UNAVAILABLE`;
  - run `Ensure` in the background (detached context with a timeout of 30 minutes, `triggeredBy=<operator id>` from the auth context);
  - return 200 with `state`;
  - map `ReferencedBy` to 409 on delete.

  This makes T061 pass.
- [X] T066 [P] [US3] Add `fetchFlatcar(channel, version)` to `frontend/src/api/artifacts.ts` and `frontend/src/stores/artifacts.ts`. Add `os_family`, `release` and `version` to the `BootArtifact` type in `frontend/src/api/types.ts`. Add the signature file input for Flatcar kinds to `frontend/src/components/ArtifactUploadDialog.vue` and update `frontend/tests/unit/artifact-upload-dialog.spec.ts`.
- [X] T067 [US3] Update `frontend/src/pages/BootFilesPage.vue`:
  - group the table by OS family, then release and version (`v-data-table` group-by);
  - add a "Fetch Flatcar" dialog (channel select and optional version);
  - show live `media_verify` progress and errors from `frontend/src/plugins/sse.ts`.

  This makes T062 pass.

**Checkpoint**: all three stories work on their own and together.

---

## Phase 6: Polish & Cross-Cutting Concerns

- [X] T068 [P] Update `docs/operations.md` with:
  - Flatcar prerequisites (3 GB RAM, iPXE);
  - the `boot_files.flatcar` config (`pinned` pairs);
  - offline mirrors via `base_url`;
  - signed manual uploads;
  - key rotation via `signing_key_file` (the current subkey expires 2027-03-08);
  - debug with `boot.debug`;
  - the 2-NIC and single-NIC production network behaviour;
  - **hardening defaults and `firewall_allow`**;
  - **first-boot verification, `verify_url` reachability and the `verify_timeout` failure meaning**;
  - troubleshooting from the `log_tail` and `verify_report` checks.
- [X] T069 [P] Update `README.md` (supported OS list) and `specs/001-netboot-manager/contracts/boot-protocols.md` (add a pointer to the 002 deltas). Open a follow-up issue note in `specs/002-flatcar/validation-report.md` for the same verification and hardening gap in Ubuntu, and for HTTPS on the boot listener (plan Complexity Tracking).
- [X] T070 Run a security review (constitution IV) of the following, and fix any CRITICAL or HIGH findings:
  - `backend/internal/netboot/ignition/`, `bootfiles/flatcar.go` and `bootfiles/pgp.go`, and `bootsrv/flatcar.go` and `bootsrv/verify.go`;
  - the upload signature path;
  - token handling (purpose separation, TTL extension, burn);
  - path traversal on `/boot/flatcar/{version}/{file}`;
  - shell injection in `install.sh` and `verify.sh`;
  - the verify probe target (only the machine's configured or source address, never a request-supplied host);
  - credential redaction in events and preview.
- [X] T071 Check coverage with `go test -coverprofile` across `./internal/...` (≥80% overall, and ≥90% for `internal/netboot/ignition`), run `make -C backend coverage-check`, and run `npm run coverage` in `frontend/`. Add tests for any gaps.
- [X] T072 Run the linters: `make -C backend lint`, and `npm run lint && npx vue-tsc --noEmit` in `frontend/`. Confirm every file is under 800 lines and every function under 50 lines (constitution).
- [~] T073 Run all of quickstart.md, including the Ubuntu e2e regression (`backend/tests/e2e/install_test.go`), and record the results in `specs/002-flatcar/validation-report.md`. — PARTIAL: automated suites recorded in validation-report.md; quickstart walkthrough and e2e (Flatcar + Ubuntu regression) NOT RUN: no KVM/QEMU on this host.

---

## Dependencies & Execution Order

### Phase Dependencies

- Setup (T001–T003) → Foundational (T004–T022) → US1, US2, US3 → Polish (T068–T073).
- T006 must capture its golden **before** T010–T016 change any code.
- T017 is foundational because both the manual upload (T020, used by US1's T043) and the fetcher (T063, US3) depend on it (C3).

### User Story Dependencies

- **US1 (P1)**: depends only on Foundational. It uses signed files uploaded by hand (T043) and profiles inserted directly.
- **US2 (P1)**: depends only on Foundational. T054 (Flatcar preview) reuses `ignition.RenderInstall` from T035. Either do US1 T032–T035 first, or have a US2 developer take those tasks in parallel.
- **US3 (P2)**: depends only on Foundational. Its output (stored artifacts) is consumed by US1 at runtime, but there is no code dependency.

### Within Each User Story

Tests come first (they must fail), then libraries and rendering, then the server and service wiring, then the integration and e2e runs.

### Parallel Opportunities

- Setup: T002 and T003 can run together.
- Foundational tests: T004–T009 can all run together. After T015, T016, T017 and T021 touch different files. T018 must come before T019 and T020.
- US1: T023–T031 (tests) can run together. So can T032, T033, T042 and T043.
- US2: T046–T051 can run together, and so can T056 and T057.
- US3: T060–T062 can run together, and so can T066.
- After Foundational, US1, US2 and US3 can proceed in parallel on separate branches or by separate developers.

## Parallel Example: User Story 1

```text
Task: "T023 network_test.go"   Task: "T024 harden_test.go"   Task: "T025 render_test.go"
Task: "T027 session tests"    Task: "T028 bootsrv/flatcar_test.go"   Task: "T029 verify_test.go"
Task: "T030 integration flatcar_bootflow_test.go"   Task: "T031 timeline/chip tests"
# then
Task: "T032 network.go"   Task: "T033 harden.go"   Task: "T042 chip+timeline"   Task: "T043 upload --flatcar"
```

## Implementation Strategy

### MVP (US1 only)

1. Phase 1 and Phase 2. Ubuntu is still byte-identical (T006, T022), and signature checks are in place.
2. Phase 3 (US1). Upload the signed Flatcar files (T043), insert a profile over the API, and run the e2e test T045.
3. **Stop and validate**: a real VM installs Flatcar, comes up hardened, passes first-boot verification, and is reachable on its static IP using an SSH key only.

### Incremental delivery

1. MVP (US1).
2. US2: operator-friendly profiles, validation, preview and UI.
3. US3: automated, verified boot files and the UI fetch.
4. Polish: docs, security review, coverage and the full quickstart.
