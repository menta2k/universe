# Contract: Machine-facing protocols

All routes are on the boot listener. Token errors return 403 and are recorded, as today.

## 1. Boot script: `GET /boot/ipxe/{mac}`

For `ubuntu_cloud` it starts the Flatcar live kernel with the same arguments as a Flatcar install, boot card pinning included. The image, support set and live system versions are chosen here and stored in the token. All three are also saved on the session.

If any of the three is missing, the script prints `netbootd: missing boot files (<what>)`, waits 30 s and exits. The event is `ipxe_script` / `error` with `reason=missing_boot_files` and `missing`.

## 2. Install config: `GET /boot/ignition/{token}`

Same route and token rules as Flatcar. For `ubuntu_cloud`, the Ignition document contains `install.sh`, the files to place on the target, and the install unit. It is rendered and validated completely before anything is sent.

## 3. Files

| Route | Content |
|---|---|
| `GET /boot/cloud-image/{version}/disk.raw.zst` | prepared image; HEAD and Range supported |
| `GET /boot/cloud-image/support/{id}.tar` | support packages |

Versions and IDs are checked against their patterns and looked up in the database; no path comes from the request. Neither file is secret. The hashes are in the install script.

## 4. `install.sh`

| Step | Failure `reason` |
|---|---|
| Install disk exists and is a whole disk | `install_disk_missing` |
| Install disk is named by a stable path (`/dev/disk/by-id/` or `by-path/`), or the VM has only one disk | `install_disk_ambiguous` |
| Install disk is at least `disk_bytes` | `install_disk_too_small` |
| Data disk preflight (003, unchanged) | `data_disk_missing`, `data_disk_same_as_install`, `data_disk_not_a_disk`, `data_disk_probe_failed`, `data_disk_foreign` |
| *First write happens here* | |
| Write the image | `image_write_failed` |
| Compare the hash | `image_hash_mismatch` |
| Move the backup partition table, mount root | `target_mount_failed` |
| Check and install support packages | `support_packages_failed` |
| Write settings | `settings_failed` |
| Data disk: keep, or format if blank or wipe requested | `data_disk_format_failed` |
| Unmount, sync, report `status=ok`, restart | |

Any failure sends `status=failed`, `reason`, `found` and a log tail to `/boot/report/{token}`. The VM isn't restarted.

## 5. Files placed on the installed system

| Path | Mode | Content |
|---|---|---|
| `/var/lib/cloud/seed/nocloud/{meta-data,user-data,network-config}` | 0600 | seed; `instance-id` is the session ID |
| `/etc/cloud/cloud.cfg.d/95-netbootd.cfg` | 0644 | `datasource_list: [NoCloud, None]` |
| `/etc/nftables.conf` | 0644 | firewall |
| `/etc/ssh/sshd_config.d/10-netbootd.conf` | 0644 | keys only, no root |
| `/etc/apt/apt.conf.d/52netbootd` | 0644 | no automatic restart |
| `/etc/fstab` (one line added), `/etc/systemd/system/netbootd-data-grow.service`, ordering drop-ins | 0644 | data disk, only if enabled |
| `/opt/netbootd/commands.sh` | 0700 | first-boot commands, only if set |
| `/opt/netbootd/verify.sh`, `/etc/netbootd/verify.env` | 0700, 0600 | verification; the env file holds the token |
| `/etc/systemd/system/netbootd-verify.service` | 0644 | runs once after cloud-init |

The rendered settings may contain only characters that are safe for their format. All values in scripts are single-quoted by the renderer. User data is produced by a YAML encoder, never by joining strings.

## 6. Verification: `POST /boot/verify/{token}`

Existing format: `{"checks":[{"name","ok","detail"}]}`. Names are in data-model.md. Universe also connects to SSH on the production address, or on the sender's address without one.

After a successful delivery, the service removes `verify.env`, `verify.sh` and itself. The seed stays (root only), so that cloud-init recognizes the same machine at later boots.

## 7. Events

| Phase | Detail |
|---|---|
| `media_verify` | `kind`, `version`, `file`, `error` |
| `media_prepare` **new** | `version`, `size_bytes`, `sha256`, `error` |
| `ipxe_script`, `seed_served`, `file_served`, `install_report`, `verify_report` | existing, with `os_family=ubuntu_cloud` and `image_version` |
