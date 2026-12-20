# Contract: Admin API

Changes to `/api/v1`. Authentication, the error format and paging stay as they are.

## Profiles

`POST /api/v1/profiles`, `PUT /api/v1/profiles/{id}`: new fields `cloud_image_version`, `data_mount`, and `guest_agent` (`optional bool`, so that "omitted" differs from "false").

```json
{
  "name": "web-vm", "os_family": "ubuntu_cloud", "release": "noble",
  "install_disk": "/dev/sda", "ssh_authorized_keys": ["ssh-ed25519 AAAA… ops"],
  "default_dns": ["192.0.2.53"], "firewall_allow": ["tcp/443"],
  "packages": ["nginx-light"], "late_commands": ["systemctl enable --now nginx"],
  "data_disk_enabled": true, "data_mount": "/data", "guest_agent": true
}
```

Field errors (422 `VALIDATION_FAILED`):

| Field | Message |
|---|---|
| any setting of another family | `not supported for ubuntu_cloud` |
| `release` | `must be noble` |
| `cloud_image_version` | `not stored; available: …` |
| `data_mount` | `is a system folder`, `needs data_disk_enabled` or `must be an absolute path` |
| `data_fs` | `must be ext4` |
| `install_disk` | `must be a /dev/disk/by-id/ path when the data disk is enabled` |
| `ssh_authorized_keys` | `at least one key is required` |
| `os_family` on update | `cannot be changed; clone the profile with a new os_family instead` (as today) |

`POST /api/v1/profiles/{id}/preview` (optional `machine_id`) returns for this family: `user_data`, `network_config`, `meta_data`, `install_script`, `cmdline` and `warnings` (`user_data`, `cmdline` and `warnings` exist today). Password hashes and tokens are replaced with `[redacted]`.

Warnings: no DNS; DHCP fallback; data disk enabled but not set on the machine; set on the machine but not enabled; no image ready; window override ignored.

## Provisioning

`POST /api/v1/machines/{id}/provision` returns 422 when:
- the profile enables the data disk and the machine has none (`data_disk`);
- data disk and install disk are the same path (`data_disk`);
- the machine has a raw `network_config` (`network_config`).

The wipe flag is used up in the same transaction that opens the session, as in 003.

## Boot files

| Call | Result |
|---|---|
| `POST /api/v1/artifacts/cloud-image:fetch` `{"version": ""}` | 200 `{version, state}`, as for Flatcar. Empty means newest. `state`: `accepted`, `in_progress` or `already_present`. Also refreshes the support packages. 502 if Ubuntu can't be reached. |
| `GET /api/v1/artifacts/cloud-images` | list of `{release, version, state, error, size_bytes, disk_bytes, source, in_use, updated_at}`, newest first |
| `POST /api/v1/artifacts` (existing upload) with `kind=cloud_image`, `version` | parts `file` (qcow2), `sums` (`SHA256SUMS`), `signature` (`SHA256SUMS.gpg`). 400 `SIGNATURE_INVALID` if the signature or hash doesn't match, as for Flatcar uploads. Returns `{version, state}`. Preparation continues in the background. |
| `DELETE /api/v1/artifacts/{id}` | 409 when in use (data-model.md) |

## Web UI

- **Profile editor**: third choice "Ubuntu cloud image (VM)", with the sections System, Login, Network & firewall, Data disk, Packages & commands. A note says that it is meant for virtual machines.
- **Machine dialog**: data disk and wipe fields appear for Flatcar and cloud image profiles, with the existing confirmation for the wipe.
- **Boot Files**: an "Ubuntu cloud image" group with state, version, error and a Fetch button, refreshed through the existing event stream.
- **Session timeline**: names the new events, the image version and each check.
