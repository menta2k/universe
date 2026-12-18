# Research: 003-flatcar-lifecycle

Sources were checked on 2026-12-18. The current Flatcar stable release is 4757.2.5. Items marked UNVERIFIED were not confirmed from a fetched page.

## R1. Scope decisions (from the user)

- **Decision:** the recommended options from the lifecycle analysis:
  - keep the data disk, with a one-shot wipe;
  - a self-hosted Nebraska;
  - standalone hosts (locksmith windows, no FLUO or kured);
  - Compose pinned per profile, with no sysupdate;
  - stack files placed by operators;
  - a per-profile window with a per-machine start override.
- **Rationale:** these choices put data safety and offline operation first, with the least new moving parts.
- **Alternatives considered:** Kubernetes coordination (FLUO/kured), the public update server, Compose auto-update and netbootd-delivered stacks. All are deferred.

## R2. Data disk layout and Ignition reuse semantics

- **Decision:** netbootd renders:
  - `storage.disks: [{device: <data_disk>, wipe_table: <wipe>, partitions: [{number: 1, label: nb-data, size_mib: 0}]}]`;
  - `storage.filesystems: [{device: <data_disk>-part1, format: <data_fs>, label: nb-data, path: /var/mnt/data, wipe_filesystem: <wipe>, with_mount_unit: true}]`;
  - bind-mount units `var-lib-docker.mount`, `var-lib-containerd.mount` and `var-lib-apps.mount`, from `/var/mnt/data/{docker,containerd,apps}`, with `RequiresMountsFor=/var/mnt/data` and a oneshot `netbootd-data-dirs.service` that runs `mkdir -p` first;
  - `docker.service` and `containerd.service` drop-ins with `RequiresMountsFor=/var/lib/docker /var/lib/containerd`.
- **Rationale:**
  - Ignition "Filesystem Reuse Semantics" (https://github.com/coreos/ignition/blob/main/docs/operator-notes.md#filesystem-reuse-semantics):
    - With `wipeFilesystem: false`, an existing filesystem is reused only if its format matches, along with its label and UUID if those are set in the config.
    - A different format fails the boot.
    - A different label with the same format fails with `ErrBadFilesystem`. This comes from the source, `internal/exec/stages/disks/filesystems.go`.
    - A device with a partition table but no filesystem counts as "no filesystem", so Ignition runs `wipefs -a` and then mkfs. That would erase a foreign partition table on a whole-disk target.
  - So we always target a partition, and the install-time **preflight** (R3) rejects anything Ignition would fail on or silently destroy.
  - Docker 28 keeps images in `/var/lib/docker`. A future containerd image store would use `/var/lib/containerd`, so both go on the data disk.
- **Alternatives considered:**
  - A whole-disk filesystem: rejected because of the `wipefs` behaviour.
  - LVM: unnecessary complexity.
  - Mounting the data disk directly at `/var/lib/docker`: it gives no apps directory and is harder to extend.

## R3. Data-disk preflight and the wipe flag

- **Decision:** `install.sh` runs a preflight before `flatcar-install`, using `lsblk`, `blkid` and `wipefs -n` in the live image.
  - It resolves `data_disk` with `readlink -f`.
  - It fails with `data_disk_missing` if the device is absent, and with `data_disk_same_as_install` if it resolves to the install disk.
  - It classifies the disk:
    - **blank**: no partition table and no signatures;
    - **netbootd**: GPT with exactly one partition whose partlabel is `nb-data`, holding a filesystem labelled `nb-data` of the profile's `data_fs`;
    - **foreign**: anything else, including `nb-data` with the wrong filesystem type.
  - Without a wipe request, a foreign disk fails with `data_disk_foreign` and `found=<fs type/label or "partition table: gpt N parts">`.
  - Failures post to `/boot/report` before any write happens.
- **Wipe flag:** it is consumed in the provisioning transaction: the machine is updated and the session inserted in the same transaction. It travels in the token payload, and the renderer sets `wipe_table` and `wipe_filesystem` to true only for that session.
- **Rationale:** this satisfies FR-004 and SC-002, and it puts a clear failure in the session instead of an Ignition emergency shell on first boot. Clearing the flag when the session opens means a destructive action never repeats implicitly.
- **Alternatives considered:**
  - Clearing the flag on completion: a failed attempt could re-wipe unexpectedly.
  - Letting Ignition fail on first boot: the error is only visible on the console.

## R4. update.conf and reboot windows

- **Decision:** render `/etc/flatcar/update.conf`, mode 0644, with:
  - `GROUP=<update_group or channel>`;
  - `SERVER=<url|disabled>`; for `public`, the key is omitted so the built-in default applies;
  - `REBOOT_STRATEGY=reboot|off`;
  - `LOCKSMITHD_REBOOT_WINDOW_START=<start>` and `LOCKSMITHD_REBOOT_WINDOW_LENGTH=<len>`, only when a window is set.
- **Facts confirmed:**
  - `SERVER=disabled` is the documented way to turn off updates.
  - `REBOOT_STRATEGY` accepts `etcd-lock|reboot|off`.
  - The window start is `HH:MM` or `"Thu 04:00"`, using short day names in any case, and the length is a Go duration.
  - locksmithd still ships and is enabled in 4757.2.5.
  - Sources: https://www.flatcar.org/docs/latest/updates-releases/releases/update-strategies/ and https://github.com/flatcar/locksmith/blob/flatcar-master/README.md#reboot-windows
- **Rationale:** these are Flatcar-native mechanisms, and the file is written once by Ignition and survives OS updates (it lives in `/etc`).
- **Regression baseline (T002):** the 002 goldens are kept in `ignition/testdata/baseline_002/`. The only intended difference in 003 renders, for profiles with no lifecycle fields set, is the added `/etc/flatcar/update.conf` file (SC-008).
- **Alternatives considered:**
  - `etcd-lock`: needs etcd; out of scope.
  - A custom reboot timer: duplicates locksmithd.

## R5. Update payloads and Nebraska

- **Facts:**
  - The Omaha payload is `https://update.release.flatcar-linux.net/amd64-usr/<version>/flatcar_production_update.gz`. Only a `.sha256` is published next to it; there is **no `.sig`**.
  - The signed `flatcar_production_update.bin.bz2` and `.sig` in the channel directory are not what Nebraska serves.
  - docker and containerd are included in the rootfs/payload, so they need no extra files.
  - `oem-*.gz` files are only for cloud images, and `flatcar-<ext>.gz` only for opt-in extensions. Neither is needed for bare metal.
  - Nebraska flags: `-host-flatcar-packages -flatcar-packages-path=<dir> -nebraska-url=<url>`. The directory is served statically at `/flatcar/`.
  - The syncer needs internet. Offline hosting means copying the payload into the directory and registering it in the UI ("Add Package": URL, filename, size, base64 SHA-1 `hash`, base64 SHA-256).
  - Sources: Nebraska `backend/pkg/config/config.go`, https://www.flatcar.org/docs/latest/updates-releases/nebraska/managing-updates/ ("Hosting without synchronization").
  - The embedded payload signature that update_engine checks on the host is UNVERIFIED in the docs. The e2e will include a tampered-payload check when run on KVM.
- **Decision:**
  - netbootd fetches the payload, verifies it against the `.sha256` (HTTPS, with the 002 fetcher's redirect and TLS rules), pins it in `media_pins`, and stores it.
  - When `package_dir` is set, it hard-links the payload there as `flatcar-amd64-<version>.gz`, falling back to a copy, and writes `flatcar-amd64-<version>.json` with the Add Package values. The UI shows the same values.
  - Registering the package and assigning it to a channel happens in Nebraska.
  - `deploy/nebraska/` ships a compose file running Nebraska with those flags and the shared directory.
- **Alternatives considered:**
  - Calling Nebraska's API to register automatically: it needs Nebraska auth configuration and couples netbootd to its API version. Deferred.
  - The syncer: needs internet.
  - Implementing Omaha in netbootd: rejected (plan Complexity Tracking).

## R6. Compose system extension

- **Facts:**
  - sysext-bakery publishes per-version tags `docker-compose-<ver>`; the latest is **5.8.1**, since Compose is now at 5.x.
  - Assets are `docker-compose-<ver>-x86-64.raw` and `SHA256SUMS`. There is **no signature**.
  - `https://extensions.flatcar.org/extensions/docker-compose/` serves `SHA256SUMS` and redirects image downloads to GitHub.
  - The extension-release uses `ID=_any`, so there is no `SYSEXT_LEVEL`, and the image loads on every OS version.
  - The binary is at `/usr/local/lib/docker/cli-plugins/docker-compose`, which is the first system plugin directory the docker CLI searches.
  - Ignition 3.4 `verification.hash` accepts `sha256-<hex>`.
  - Sources: the bakery repo (`docker-compose.sysext/create.sh`, `lib/generate.sh`) and its GitHub releases, `docker/cli` `cli-plugins/manager/manager_unix.go`, and https://github.com/coreos/ignition/blob/main/docs/configuration-v3_4.md
- **Decision:**
  - The default `base_url` is `https://extensions.flatcar.org/extensions/docker-compose/`.
  - The fetcher reads `SHA256SUMS`, downloads the image (HTTPS-only redirects, at most 5, 512 MiB cap), checks it, and pins the hash on the first fetch (`media_pins`). Later fetches must match the pin.
  - Hosts get it from `GET /boot/sysext/compose/<version>`, with `verification.hash: sha256-<pin>`, stored at `/opt/extensions/docker-compose/docker-compose-<v>-x86-64.raw` and linked from `/etc/extensions/docker-compose.raw`.
  - No sysupdate config is rendered.
- **Alternatives considered:** a static binary in `/opt/bin` (`docker compose` would not work without extra configuration) and Compose in a container (needs an image mirror).

## R7. Running stacks

- **Decision:** a template unit `netbootd-compose@.service` with:
  - `Requires=docker.service`;
  - `After=docker.service network-online.target systemd-sysext.service`;
  - `RequiresMountsFor=/var/lib/apps`;
  - `ConditionPathExists=/var/lib/apps/%i/compose.yaml`;
  - `Type=oneshot`, `RemainAfterExit=yes`, `WorkingDirectory=/var/lib/apps/%i`;
  - `ExecStart=/usr/bin/docker compose up -d --remove-orphans`, `ExecStop=/usr/bin/docker compose stop`;
  - `TimeoutStartSec=15min`.

  One `enabled: true` instance per stack, `netbootd-compose@<name>.service`.
- **Rationale:**
  - A condition that fails skips the stack cleanly (FR-014).
  - `stop` keeps containers, so they come back after a reboot (US3).
  - The stack name pattern is safe as a systemd instance name and a path segment.
- **Alternatives considered:**
  - One unit per stack, generated in full: needlessly verbose.
  - `restart: always` in Docker alone: needs stacks to have been started once by hand, and gives no ordering against mounts.

## R8. Verify checks

- **Decision:** `verify.sh` adds:
  - `data_disk_mounted`: `findmnt -no SOURCE /var/mnt/data` resolves to `<data_disk>-part1`, and that device's parent disk is not the root disk;
  - `docker_on_data_disk`: `findmnt -T /var/lib/docker` and `findmnt -T /var/lib/containerd` are both backed by the data filesystem;
  - `compose_available`: `docker compose version --short` equals the profile version;
  - `update_conf`: `GROUP` and `SERVER` in `/etc/flatcar/update.conf` equal the rendered values, and `locksmithd` is active unless the strategy is `off`.

  The server's `requiredChecks` gains a profile argument.
- **Rationale:** constitution III requires verification before "ready", and SC-001 and SC-005 depend on these facts.

## R9. Reserved paths for butane_extra

- **Decision:** add these reserved path prefixes:
  - `/etc/flatcar/`, `/etc/extensions/`, `/opt/extensions/`, `/etc/sysupdate.`, `/etc/sysupdate.d/`;
  - `/etc/docker/`, `/etc/containerd/`;
  - `/var/mnt/data`, `/var/lib/docker`, `/var/lib/containerd`, `/var/lib/apps`;
  - `/etc/systemd/system/docker.service`, `/etc/systemd/system/containerd.service`;
  - `/etc/systemd/system/locksmithd.service`, `/etc/systemd/system/update-engine.service`;
  - `/etc/systemd/system/var-`.

  Add these reserved unit names and prefixes: `docker.service`, `containerd.service`, `locksmithd.service`, `update-engine.service`, `systemd-sysupdate`, `systemd-sysext.service`, and `var-` (mount units). The `netbootd-` prefix already covers the compose and data-dir units.
- **Rationale:** FR-016. The 002 rules already reject `storage.disks` and `filesystems` in snippets.
