# Research: Flatcar Container Linux Installation

The sources were read on 2026-12-18: Flatcar's bare-metal docs (the PXE, iPXE and
installing-to-disk pages), the `flatcar/init` `bin/flatcar-install` script, matchbox
`examples/profiles/flatcar-install.json` and `examples/ignition/flatcar-install.yaml`,
the Flatcar image-signing-key page, and the module cache for `github.com/coreos/ignition/v2@v2.28.0`.

## R1. Boot chain and kernel arguments

- **Decision**: iPXE does the following:
  - `kernel <boot>/boot/file/<key>/kernel initrd=initrd flatcar.first_boot=1 ignition.config.url=<boot>/boot/ignition/<token> console=tty0 console=ttyS0 <kernel_cmdline_extra>`
  - then `initrd <boot>/boot/file/<key>/initrd` and `boot`.
  - `<key>` is `flatcar-<version>`.
  - `flatcar.autologin` is added only when the daemon runs with `boot.debug: true`.
- **Rationale**: these are the arguments Flatcar's PXE and iPXE docs list. We use
  `ignition.config.url`, the documented name. matchbox still uses the older
  `flatcar.config.url` alias. Reusing the existing `/boot/file/{key}/{kind}` route keeps
  the Content-Length streaming iPXE needs. iPXE names the initrd after the URL basename
  (`initrd`), the same as for Ubuntu.
- **Alternatives**:
  - Appending an OEM cpio (`config.ign` packed into the initramfs). This would need
    per-session cpio generation, so we rejected it.
  - `flatcar.config.url`, the legacy alias. Rejected.
- **Memory**: Flatcar documents "a minimum of 3 GB of RAM" for PXE boot. The e2e VM uses 3 GB.

## R2. Two-stage install, inline target config

- **Decision**: the install config (stage 1, Ignition) contains:
  - `/opt/netbootd/target.ign`: the stage-2 config, embedded inline as file contents.
  - `/opt/netbootd/install.sh`: the install script.
  - `netbootd-install.service`: `Type=oneshot`, `After=network-online.target`.

  The script does the following:
  1. Detects the production NIC (R5) and substitutes its MAC into `target.ign`.
  2. Runs `flatcar-install -d <disk> -V <version> -b <boot>/boot/flatcar -i /opt/netbootd/target.ign`.
  3. Runs `udevadm settle`.
  4. On success, POSTs `status=ok` (the session moves to `verifying`, R12) and reboots. On any failure, a trap POSTs
     `status=failed` with `log_tail` = the last 200 lines of the unit's journal, and the
     machine stays up for debugging.
- **Rationale**:
  - This is the same pattern as matchbox. Its example fetches the target config with
    `curl`; we inline it, as decided in plan review.
  - The installed OS never needs netbootd to get its configuration. It contacts netbootd
    only once, to report first-boot verification (R12), and through an address that can
    be configured.
  - The install token is burned at report time, as it is for Ubuntu (FR-015).
  - **Token lifetime (U3)**: the install token is issued at iPXE time with the normal
    `seed_token_ttl` (30m). A successful `GET /boot/ignition/{token}` re-sets its expiry
    to `boot.flatcar_install_timeout` (default 90m), so a slow image download still
    reports in time. The Ubuntu TTL is unchanged.
- **Alternatives**: serving the target config from a separate endpoint fetched after
  reboot. It needs a longer-lived token and the boot network to be reachable, so we
  rejected it.

## R3. flatcar-install mirror layout

- **Decision**: serve `GET /boot/flatcar/{version}/{file}` for the files
  `flatcar_production_image.bin.bz2` and `flatcar_production_image.bin.bz2.sig`, and pass
  `-b <boot>/boot/flatcar -V <version>`.
- **Rationale**:
  - The script builds `IMAGE_URL="${BASE_URL}/${VERSION_ID}/${IMAGE_NAME}"` and
    `SIG_URL=…/${IMAGE_NAME}.sig`.
  - It wget-spiders both URLs, so HEAD must work.
  - Passing an explicit `-V` avoids the `current/version.txt` lookup.
  - `flatcar-install` checks the image with gpg against its built-in key. We serve the
    original `.sig`, so a second, independent check happens on the target.
  - The route serves with `http.ServeContent`, which handles HEAD, Range and
    Content-Length.
- **Alternatives**: `-f <local image>`. It skips signature verification and would need the
  image inside the live environment, so we rejected it.

## R4. Butane → Ignition in-process

- **Decision**:
  - Import `github.com/coreos/ignition/v2/butane/config` and use
    `config.TranslateBytes(src, common.TranslateBytesOptions{})`.
  - The source is `variant: flatcar`, `version: 1.1.0`.
  - The `butane/config/flatcar/v1_1` package emits Ignition spec **3.4.0**
    (`config/v3_4/types`).
  - **Any** entry in the returned `report.Report` (warning or error) fails the render.
- **Rationale**:
  - Standalone `github.com/coreos/butane` was archived on 2026-12-04 and merged into
    the Ignition repo. Ignition v2.28.0 ships `butane/` and needs `go 1.25.0`, which
    matches our `go.mod`.
  - Treating warnings as fatal follows "never serve a partial or ambiguous document"
    (FR-013).
- **Alternatives**:
  - Archived `coreos/butane` v0.29.0. It is unmaintained, so we rejected it.
  - Hand-building Ignition JSON structs. That is more code and loses Butane sugar such as
    `storage.files.contents.inline`, so we rejected it.
  - Letting Ignition ≥ 2.27 parse Butane natively at boot. Flatcar stable's Ignition
    version is unverified, and validation would happen too late, so we rejected it.
- **Risk / verify**: the e2e test asserts that current Flatcar stable accepts spec 3.4.0.
  Flatcar has shipped Ignition v2.14+ with spec 3.4 support since 3510.x. This is
  unverified here and is caught by e2e.

## R5. Production network in the installed OS

- **Decision**:
  - Keep the 001 semantics for `Machine.InstallNetwork`
    (`{address, gateway, dns}`).
  - The target config writes `/etc/systemd/network/00-netbootd-prod.network`, with
    `[Match] MACAddress=__PROD_MAC__`, `[Network] Address/Gateway/DNS`.
  - It also writes `/etc/systemd/network/00-netbootd-prov.network`, with
    `[Match] MACAddress=<boot mac>` and `[Link] Unmanaged=yes`, so the provisioning NIC
    gets no IP and no route.
  - At install time, `install.sh` detects PROD as the first physical NIC whose MAC
    differs from the boot MAC, using the same loop as the Ubuntu late-command.
  - **If no second NIC exists**, PROD is the boot NIC and the prov unit is dropped. This
    covers single-NIC machines that still need their own static IP.
  - DNS falls back to `profile.DefaultDNS`.
  - If `InstallNetwork` is unset, the target config adds no network units, and the
    Flatcar default (DHCP on all NICs) applies.
- **Rationale**:
  - This keeps parity with Ubuntu's 2-NIC production pattern.
  - Single-NIC machines also get their own static IP, as asked in plan review.
  - The substitution happens on the JSON text before `flatcar-install` copies it. The
    placeholder is an ASCII token that cannot appear elsewhere.
- **Alternatives**:
  - Matching only the boot MAC. That breaks 2-NIC machines, where the production NIC
    differs, so we rejected it.
  - Kernel `ip=` arguments. They only apply to the initramfs and live environment, not
    the installed OS, so we rejected them.
- **Not applied to Flatcar**: `Machine.NetworkConfig` (netplan override) and
  `Profile.NetworkConfig` are netplan-shaped. For Flatcar profiles they are rejected by
  validation (profile) or ignored with a preview warning (machine).

## R6. Users and credentials

- **Decision**:
  - When `install_username` is empty, the target config adds SSH keys and the optional
    password hash to the built-in `core` user.
  - Otherwise it creates the named user with `groups: [sudo, docker]` and the same keys
    and hash.
  - `storage.files /etc/hostname` = machine name.
  - The Ubuntu one-time installer password is not used. The live environment has no
    login unless `flatcar.autologin` is set in debug mode.
- **Rationale**: Flatcar's conventions. `core` is the default admin user. Only the
  sha512-crypt hash already stored for the profile is emitted.

## R7. Media download and verification

- **Decision**:
  - Fetch from `https://{channel}.release.flatcar-linux.net/amd64-usr/{version|current}/`.
    This is configurable via `boot_files.flatcar.base_url` for internal mirrors.
  - Resolve `current` from `version.txt` (`FLATCAR_VERSION=`). That URL redirects to
    `flatcar.cdn.cncf.io`, so follow up to 5 redirects with HTTPS only.
  - Download `flatcar_production_pxe.vmlinuz`, `flatcar_production_pxe_image.cpio.gz`,
    `flatcar_production_image.bin.bz2`, and the `.sig` of each, to a temp dir.
  - Verify each file with `ProtonMail/go-crypto/openpgp.CheckDetachedSignature`. The
    keyring is the embedded `Flatcar_Image_Signing_Key.asc` (primary fingerprint
    `F88CFEDEFF29A5B4D9523864E25D9AED0593B34A`), which `boot_files.flatcar.signing_key_file`
    can override.
  - Downloads are 3 payloads plus their 3 `.sig` files. Only after all 3 signatures
    pass, store 4 artifacts with SHA-256 through the artifact store: kernel, initrd,
    install image, and the install image `.sig` (the mirror must serve it). The PXE
    `.sig` files are discarded after the check.
  - **Manual uploads (C3)**: the existing upload endpoint requires a `signature` part
    for `os_family=flatcar` kinds `kernel`, `initrd` and `flatcar_image`. The upload is
    verified with the same keyring before anything is stored. A missing or bad signature
    returns `400 SIGNATURE_INVALID` and nothing is kept.
- **Rationale**:
  - Both PXE files are signed upstream.
  - Pin the primary key. Its signing subkeys rotate (current subkey expires 2027-03-08), and
    an override file allows updating the key without a release.
  - Verifying all files before storing any means a failure leaves nothing behind (FR-007).
- **Alternatives**:
  - `golang.org/x/crypto/openpgp`. It is deprecated and frozen, so we rejected it.
  - Shelling out to `gpg`. It adds a runtime dependency and keyring state, so we
    rejected it.
  - DIGESTS files. They are not published for the PXE files, so we rejected them.

## R8. Channel and version resolution per session

- **Decision**:
  - A profile stores `release` = channel (`stable|beta|alpha`) and an optional
    `flatcar_version`.
  - At iPXE time the boot server resolves the version:
    - the pinned version if one is set;
    - otherwise, the highest version (semantic sort) of locally stored Flatcar artifacts
      for that channel.
  - The resolved version is stored in the token `SeedPayload` (`flatcar_version`), and the
    install config and mirror use it.
  - **Pinned versions are looked up by version alone (U1)**, whatever channel they were
    fetched under, because a version number is unique across Flatcar channels. The
    stored `release` (channel) only matters for picking the "newest in channel" when a
    profile has no pin. Config pins are `{channel, version}` pairs, because the channel
    picks the download host.
  - If no complete artifact set exists, the boot server records
    `ipxe_script/error reason=missing_boot_files` and returns `#!ipxe\necho netbootd: missing Flatcar boot files\nsleep 30\nexit` (the edge case in the spec).
- **Rationale**: this gives one consistent version for the whole install even when
  `current` moves, and needs no session schema change.

## R9. Schema migration strategy

- **Decision**: migration 0007 does the following:
  - `CREATE TYPE os_family AS ENUM ('ubuntu','flatcar')`.
  - `profiles`: adds `os_family` (default `ubuntu`), `release text`, `flatcar_version`,
    `install_disk` and `butane_extra`. It backfills `release` from `ubuntu_release::text`,
    then drops `ubuntu_release`.
  - `artifacts`: adds `os_family` (nullable), `release`, `version` and
    `kind += 'flatcar_image','signature'`. It backfills from `ubuntu_release`, drops it,
    and adds a unique index on `(os_family, release, version, kind)`.
  - CHECK constraints per family.
  - The down migration reverses this, and only allows it when no Flatcar rows exist.
- **Rationale**: one generic column avoids nullable per-family columns. Protos keep
  `ubuntu_release` (field 4/2/3) as a deprecated mirror of `release` for Ubuntu rows, so
  existing clients work unchanged.
- **Note**: `ALTER TYPE … ADD VALUE` cannot run inside a transaction on older Postgres.
  golang-migrate runs each file in one transaction, so 0007 splits into `0007_os_family`
  (enum values) and `0008_os_family_columns`.

## R10. Extra Butane snippet

- **Decision**:
  - `butane_extra` must be a complete Butane doc with `variant: flatcar` and
    `version: 1.1.0`, and must translate cleanly.
  - It is merged into the **target** config through
    `ignition.config.merge: [{inline: <translated JSON>}]`.
  - Validation rejects snippets whose translated config defines any of the following:
    - `passwd.users` named the install user or `core`;
    - `storage.files` under `/etc/systemd/network/00-netbootd-*`, `/etc/ssh/sshd_config`,
      `/var/lib/nftables/rules-save` or `/opt/netbootd/*`;
    - `/etc/hostname`;
    - `systemd.units` named `netbootd-*`, `nftables.service` or `sshd.*` (including mask/disable).
- **Rationale**: this lets operators add units and files without silently overriding
  generated identity or network (an edge case in the spec). Merge is native Ignition
  behaviour.

## R11. Hardening of the installed system (constitution IV, C2)

- **Decision**: the target config always includes the following:
  - **SSH**: `/etc/ssh/sshd_config` is replaced. Flatcar lets Ignition write it, and the
    shipped file is a symlink into `/usr`, so Ignition overwrites it with a regular file.
    The new file sets:
    - `PasswordAuthentication no`, `KbdInteractiveAuthentication no` and
      `AuthenticationMethods publickey`;
    - `PermitRootLogin no`, `UsePAM yes` and `Subsystem sftp internal-sftp`;
    - `ClientAliveInterval 180`.
  - **Firewall**:
    - `/var/lib/nftables/rules-save` holds table `inet netbootd`. Its input chain uses
      `policy drop` and accepts `iif lo`, `ct state established,related`, ICMP/ICMPv6,
      `tcp dport 22` and each `firewall_allow` entry. It has no forward chain, so Docker's
      own chains keep working.
    - `nftables.service` is enabled. We believe Flatcar ships it and that it loads
      `/var/lib/nftables/rules-save`. **Verify**: the e2e asserts the service state and
      `nft list table inet netbootd`, because this layout is not confirmed from docs.
  - **Accounts**: Flatcar profiles must have at least one SSH key. A password hash, if
    set, is only usable at the local console, because sshd refuses passwords.
  - **Minimal packages**: inherent to Flatcar, with no package manager. Nothing extra to do.
- **Profile field**: `firewall_allow` (text[], at most 64 entries). Each entry must
  match `^(tcp|udp)/\d{1,5}(-\d{1,5})?$`, with ports in 1–65535 and the range ordered.
  The default is empty.
- **Rationale**: these are the constitution IV hardening rules. Dropping inbound traffic
  while leaving forwarding alone keeps published container ports (DNAT plus FORWARD)
  working. Operators open host-level ports explicitly.
- **Alternatives**:
  - iptables-restore. It is legacy, so we rejected it.
  - Leaving the firewall to the extra Butane snippet. That is not secure by default, so
    we rejected it. The snippet also cannot override these files or units (R10).

## R12. First-boot verification (constitution III, C1)

- **Decision**:
  - **State**: the session state gains `verifying` (enum value, plus
    `sessions.verifying_since`).
    - `POST /boot/report/{install-token}` with `status=ok` on a Flatcar session sets
      `verifying` and `verifying_since=now()`. The machine stays `installing`, and the
      install token is burned.
    - BootInfo only resolves `active` sessions, so a netboot while `verifying` gets
      `exit` (local disk).
  - **Verify token**: when the install config is rendered, a second single-use token is
    issued. Its payload has `{session_id, machine_id, purpose: "verify"}` and its TTL is
    `flatcar_install_timeout + verify_timeout`. Re-rendering on an Ignition retry reuses
    the token already issued for the session (stored in the install-token payload). It is
    embedded only in the target config, as an `Environment=` line of the verify unit.
  - **First-boot unit**: `netbootd-verify.service` runs oneshot,
    `After=network-online.target sshd.socket nftables.service`, with
    `ConditionPathExists=!/var/lib/netbootd/verified`. `/opt/netbootd/verify.sh`
    collects checks as JSON `[{name, ok, detail}]`:
    1. `ssh_listening`: `ss -Hltn 'sport = :22'` is non-empty.
    2. `firewall_active`: `systemctl is-active nftables` and `nft list table inet netbootd`.
    3. `networkd_active`: `systemctl is-active systemd-networkd`.
    4. `root_disk`: the disk holding `/` has the same **stable disk identity** that
       `install.sh` recorded before installing (R13). Kernel names like `sda` are never
       compared.
    5. `hostname`: `hostname` equals the machine name.
    6. `prod_address`: only when a production network is set. The address is on an
       interface and the default route goes via the gateway.

    The script POSTs to `<verify_base>/boot/verify/{verify-token}` (curl, 10 retries with
    backoff, `--max-time 10`). It then creates the stamp and removes its token-bearing
    files.
  - **Server side**: `POST /boot/verify/{token}` requires the `verify` purpose, a JSON
    body of at most 16 KiB, and a session in `verifying`. The server then:
    - records the `verify_report` event;
    - **probes TCP 22** on the production address (or, when none is set, the request's
      source IP), with a 5s timeout;
    - if every check and the probe pass, sets the session to `completed` and the machine
      to `installed`. Otherwise it sets both to `failed`, with evidence naming the failed
      checks;
    - burns the token.
  - **Install timeout (F1)**: see R14. The existing stale-session sweep no longer applies
    to a Flatcar session once its install has started.
  - **Timeout**: the sweeper fails `verifying` sessions with
    `verifying_since < now() - boot.verify_timeout` (default 30m), with reason
    `verify_timeout`.
  - **Reachability**: `boot.verify_url` (default: the external boot URL) lets operators
    give an address that production networks can route to.
- **Rationale**: this meets "every bootstrap MUST end with automated post-install
  verification (SSH reachability, expected services, disk layout, network identity)
  before the server is marked ready". Checking inside the host covers state that only
  the host can see. The server-side probe proves SSH is reachable from outside. A
  first-boot failure (for example, an Ignition error) shows up as a missing report.
- **Alternatives**:
  - Only the server SSHes in with a provisioning key. That means netbootd holds a
    private key with root-equivalent access to every host, so we rejected it.
  - Treating the install report as final. That violates constitution III, so we
    rejected it.
- **Scope**: Flatcar only. Ubuntu keeps `report ok → completed`. The same gap for Ubuntu
  is follow-up work outside this feature.

## R13. Stable disk identity for the `root_disk` check (U4)

- **Problem**: kernel disk names (`/dev/sda`, `/dev/nvme0n1`) depend on probe order and can
  change between the live environment and the installed system's first boot, especially
  with several disks or a USB stick attached. Comparing names would fail correct
  installs at random. The disk GUID (PTUUID) can't be used either: it comes from the
  Flatcar image, and Flatcar randomizes it on first boot.
- **Decision**: one shared POSIX shell function, `disk_identity <dev>`, is embedded in
  both `install.sh` and `verify.sh` so both sides compute the identity the same way. It
  prints the first non-empty of these, read from `udevadm info --query=property --name=<dev>`:
  1. `wwn:` followed by `ID_WWN_WITH_EXTENSION`, or `ID_WWN` when that is empty;
  2. `serial:` followed by `ID_SERIAL` (on NVMe this includes model and serial; on
     virtio it is the configured serial);
  3. `path:` followed by `ID_PATH` (the bus location, stable for the same hardware and
     slot).

  If all three are empty, it prints nothing.
  - `install.sh` resolves `readlink -f <install_disk>`, computes its identity before
    running `flatcar-install`, and substitutes it into `target.ign` in place of the
    placeholder `__ROOT_DISK_ID__`, the same way as `__PROD_MAC__`. If the identity is
    empty, the install fails: it reports `status=failed` with
    `log_tail="netbootd: cannot determine stable identity of <disk>"`. This is better
    than reaching a verification that can't be trusted.
  - `verify.sh` finds the disk holding `/` with `findmnt -no SOURCE /`, then
    `lsblk -no PKNAME`, giving `/dev/<pkname>`. It computes `disk_identity` and compares
    it with the embedded value. The check detail records both values.
- **Rationale**: WWN and serial belong to the disk itself, and `ID_PATH` is a reliable
  fallback for VMs and controllers that expose neither. All three come from udev, which
  is present in both the Flatcar live image and the installed OS. Because the identity
  is recorded at install time, operators can keep giving `/dev/sda` while verification
  stays robust. The UI hint suggests `/dev/disk/by-id/...` for multi-disk hosts.
- **Alternatives**:
  - Comparing `readlink -f` names. That is the flaky behaviour described above, so we
    rejected it.
  - PTUUID or partition UUIDs. Flatcar randomizes them on first boot, so we rejected
    them.
  - Disk size plus model. That is ambiguous with identical disks, so we rejected it.

## R14. Install timeout instead of stale timeout for Flatcar (F1)

- **Problem**: the 001 sweeper fails any `active` session whose `started_at` is older than
  `netboot.stale_session_timeout` (default 60m). `started_at` is set when the operator
  starts the session, not when the machine boots. A Flatcar install that is still
  downloading a ~500 MB image when that time runs out would be marked stale, even
  though its install token was deliberately extended to `flatcar_install_timeout`
  (90m, R2).
- **Decision**:
  - Add `sessions.install_started_at timestamptz NULL`. The first successful
    `GET /boot/ignition/{token}` sets it (`SET … WHERE install_started_at IS NULL`, so
    Ignition retries don't move it). This happens in the same handler that extends the
    install token.
  - The active-session sweep becomes two queries over `state='active'`:
    - `install_started_at IS NULL AND started_at < now() - stale_session_timeout`: the
      unchanged 001 behaviour, with reason `stale timeout`. It covers Ubuntu sessions
      and Flatcar sessions that never fetched their config;
    - `install_started_at IS NOT NULL AND install_started_at < now() - flatcar_install_timeout`:
      the session becomes `failed` with reason `install_timeout`.
  - `verifying` sessions keep their own `verify_timeout` clock (R12).
  - The install token TTL and the sweep deadline now come from the same setting and the
    same starting point (the Ignition fetch), so they always agree. Config validation
    adds no constraint between `stale_session_timeout` and `flatcar_install_timeout`.
- **Rationale**: each phase is timed from the moment it actually starts. Ubuntu behaviour
  is unchanged (it never sets `install_started_at`). An install that hangs mid-way still
  fails within a bounded time (`flatcar_install_timeout`), satisfying "never leave a
  server in an ambiguous state".
- **Alternatives**:
  - Raising `stale_session_timeout` globally. That also delays detection of a machine
    that never boots, so we rejected it.
  - Refreshing `started_at`. It is used for reporting and history, so we rejected it.
