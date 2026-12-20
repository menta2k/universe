# Data Model: 004-ubuntu-cloud-image

Downgrading is refused with a clear message while `ubuntu_cloud` profiles exist.

Migrations: **0011_cloud_image_enums** (enum values only, in their own transaction, like 0007 and 0009) and **0012_cloud_image_columns**. Existing rows don't change.

## Enums

| Enum | New values |
|---|---|
| `os_family` | `ubuntu_cloud` |
| `artifact_kind` | `cloud_image`, `support_packages` |
| `event_phase` | `media_prepare` |

## Profile

| Field | Type | Default | Rules for `ubuntu_cloud` |
|---|---|---|---|
| `os_family` | enum | | `ubuntu_cloud`; can't change later |
| `release` | text | | `noble` |
| `cloud_image_version` **new** | text | `''` (newest ready) | `^[0-9]{8}(\.[0-9]+)?$`, and stored when the profile is saved |
| `data_mount` **new** | text | `''` (= `/data`) | see below; only with the data disk enabled |
| `guest_agent` **new** | bool | false in the database | the API uses `true` when it is omitted for this family |
| `install_disk` | text | `/dev/sda` | same rules as Flatcar. With the data disk enabled it must be a `/dev/disk/by-id/` path, because two disks are certain then |
| `ssh_authorized_keys` | text[] | | at least one, one key per entry |
| `firewall_allow` | text[] | `{}` | same rules as Flatcar |
| `data_disk_enabled` | bool | false | allowed |
| `data_fs` | enum | `ext4` | `ext4` only |
| `late_commands` | text[] | `{}` | shown as "First-boot commands"; single lines |
| `packages` | text[] | `{}` | Debian package names |
| `install_username`, `install_password_hash`, `default_dns`, `timezone` | | | as today |

Rejected with "not supported for ubuntu_cloud": `storage_layout`, `network_config`, `keyboard_*`, `locale`, `user_data_template`, `kernel_cmdline_extra`, `butane_extra`, `flatcar_version`, `update_source`, `update_group`, `reboot_strategy`, `window_*`, `compose_*`. Values equal to the default are accepted, as today.

**`data_mount`**: an absolute path without `.` or `..` segments, `^(/[A-Za-z0-9_][A-Za-z0-9._-]*)+$`, at most 200 characters. Either a top-level folder that isn't a system folder (and folders below it, such as `/data/db`), or a folder below `/srv`, `/mnt` or `/opt`, except `/opt/netbootd`.

**Database checks** rewritten to admit the new family: `profiles_flatcar_fields_check`, `profiles_lifecycle_fields_check`, `profiles_flatcar_ssh_key_check`. New: `profiles_cloud_release_check` and `profiles_cloud_fields_check` (new columns at their defaults for other families).

## Machine

No new fields. `data_disk` and `wipe_data_next_install` now also apply to `ubuntu_cloud`. `window_start_override` is ignored, with a preview warning. `network_config` (raw netplan) isn't supported: provisioning is refused with a message pointing to the production network fields.

## Artifacts

| Kind | Stored name | `os_family` / `release` / `version` |
|---|---|---|
| `cloud_image` | `ubuntu-noble-minimal-<version>.raw.zst` | `ubuntu_cloud` / `noble` / `20261211` |
| `support_packages` | `ubuntu-noble-support-<id>.tar` | `ubuntu_cloud` / `noble` / first 12 hex digits of the content hash |

- `sha256` of the artifact is the checksum the installer compares (FR-008).
- **Delete is refused (409)** for: an image pinned by a profile; the newest image, if an unpinned profile exists; any file an open session uses; the newest support set and the newest complete stable Flatcar set, while any `ubuntu_cloud` profile exists.

### `cloud_images` (new table)

Facts about an image that a plain artifact doesn't have.

| Column | Type | Notes |
|---|---|---|
| `release`, `version` | text, PK | |
| `state` | text | `downloading` → `verifying` → `preparing` → `ready`, or `failed` |
| `error` | text | reason for the operator |
| `source` | text | `fetched` or `uploaded` |
| `source_sha256` | text | published hash of the qcow2; a later fetch of the same version must match |
| `disk_bytes` | bigint | size of the disk after unpacking, for the size check |
| `triggered_by`, `created_at`, `updated_at` | | |

At startup, rows in a working state become `failed` with "interrupted by a restart". A new fetch starts from scratch.

## Provisioning session

| Field | Type | Meaning |
|---|---|---|
| `image_version`, `support_id`, `live_version` **new** | text, default `''` | fixed when the boot script is served; they protect these files from deletion while the session is open |
| `data_wipe_requested` | bool | as in 003, now also for `ubuntu_cloud` |

States: `active` → `verifying` → `completed` or `failed`, with the Flatcar timeouts.

**Token payload** (Valkey): adds `image_version` and `support_id`. `flatcar_version` holds the live system's version. All are omitted for other families.

## Required first-boot checks

| Check | When |
|---|---|
| `cloud_init`, `ssh_listening`, `ssh_keys_only`, `firewall_active`, `networkd_active`, `root_disk`, `root_grown`, `hostname` | always |
| `prod_address` | a production network is set |
| `data_disk_mounted` | the data disk is enabled |
| `guest_agent` | the option is on (installed; running only if Proxmox offers the device, reported as detail) |
| `packages` | packages are listed |
| `commands` | commands are listed |

`requiredChecks` becomes a lookup by family. The Flatcar list doesn't change.

## Configuration

```yaml
boot_files:
  cloud_image:
    enabled: false          # fetch image, support packages and Flatcar stable at startup
    base_url: ""            # default https://cloud-images.ubuntu.com/minimal/releases
    archive_url: ""         # default https://archive.ubuntu.com/ubuntu
    signing_key_file: ""    # override of the embedded image key
    archive_key_file: ""    # override of the embedded archive key
```

The archive URL may be plain HTTP, because the signature chain protects the content. The image URL must be HTTPS (R2).
