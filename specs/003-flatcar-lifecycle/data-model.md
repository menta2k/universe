# Data Model: 003-flatcar-lifecycle

Migrations **0009_lifecycle_enums** (enum values only, in their own transaction, as 0007 did) and **0010_lifecycle_columns** add the changes below. Every new column has a default, so existing rows stay valid. Every Flatcar-only column is constrained to its default on Ubuntu profiles.

## Profile (Flatcar fields added)

| Field | Type / values | Default | Rules |
|---|---|---|---|
| `update_source` | text: `''` \| `internal` \| `public` \| `disabled` | `''` = **default**, stored as-is for new and existing profiles | `''` is resolved at render, preview and verify time by `ResolveUpdateSource`: `internal` when `boot_files.flatcar.update_server_url` is configured, else `disabled`. So adding the URL later switches default profiles to the internal server with no data change (spec Assumptions). An explicit `internal` requires the URL (FR-011). `public` gives a preview warning. |
| `update_group` | text | `''` (render uses the profile's channel) | `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`, or a UUID |
| `reboot_strategy` | enum `reboot` \| `off` | `reboot` | |
| `window_start` | text | `''` | `^((Mon\|Tue\|Wed\|Thu\|Fri\|Sat\|Sun) )?([01][0-9]\|2[0-3]):[0-5][0-9]$` |
| `window_length` | text (Go duration) | `''` | 30m ≤ d ≤ 168h. Set if and only if `window_start` is set. |
| `data_disk_enabled` | bool | false | |
| `data_fs` | enum `ext4` \| `xfs` | `ext4` | |
| `compose_version` | text | `''` | `^[0-9]+\.[0-9]+\.[0-9]+$`, and must have a stored, pinned `compose_sysext` (FR-013) |
| `compose_stacks` | text[] | `{}` | ≤ 32, unique, `^[a-z0-9][a-z0-9_-]{0,62}$`. Non-empty requires `compose_version`. |

- **Ubuntu profiles:** every field above must be at its default, and the API rejects others with "not supported for ubuntu".
- **Database constraint:** `profiles_lifecycle_fields_check`.

## Machine (fields added)

| Field | Type | Default | Rules |
|---|---|---|---|
| `data_disk` | text | `''` | `^/dev/disk/by-id/[A-Za-z0-9._:+@-]+$`. Must not equal the install disk of the machine's profile (checked at provision time and in the preflight). |
| `window_start_override` | text | `''` | same pattern as `window_start` |
| `wipe_data_next_install` | bool | false | Setting it records `data_wipe_armed` (detail: `triggered_by`, `data_disk`). |

- **Provision with a data-disk profile and an empty `data_disk`:** the API returns 422 `VALIDATION_FAILED` on field `data_disk` (FR-002).

## Provisioning session (field added)

| Field | Type | Meaning |
|---|---|---|
| `data_wipe_requested` | bool, default false | Copied from the machine when the session opens. In the **same transaction**, the machine's `wipe_data_next_install` is reset to false. If it was true, a `data_wipe_consumed` event is recorded with `triggered_by` set to the provisioning operator. |

The token payload (Valkey) carries `DataWipe bool` so the renderer does not need a database read.

## Artifacts

### New kinds

- **`flatcar_update`:** the Flatcar update payload. Stored as `flatcar-<version>-flatcar_production_update.gz`; the hash is pinned in `media_pins` (there is no `.sig` upstream). `os_family=flatcar`, `release=<channel>`, `version=<flatcar version>`.
- **`compose_sysext`:** a Compose system-extension image. Stored as `docker-compose-<version>-x86-64.raw`, the upstream name. `os_family` is NULL, `release` is NULL, and `version=<compose version>`.

### Update payload set

A Flatcar version is "update-ready" when its `flatcar_update` artifact is stored and matches its pin. Publishing it hard-links the file into `package_dir` as `flatcar-amd64-<version>.gz`, Nebraska's own naming, and writes `flatcar-amd64-<version>.json` beside it with `url`, `filename`, `size`, `hash` (base64 SHA-1) and `sha256` (base64), the values Nebraska's "Add Package" form needs. Being update-ready is independent of the 002 "install-complete" set.

### Delete rules

These extend the in-use guard:
- a `compose_sysext` referenced by any profile's `compose_version` cannot be deleted (409);
- a `flatcar_update` can be deleted at any time; Nebraska keeps its own copy.

## media_pins (new table)

| Column | Type | Notes |
|---|---|---|
| `kind` | text PK part | `compose_sysext` \| `flatcar_update` |
| `version` | text PK part | Compose or Flatcar version |
| `sha256` | text | hex. Matched against upstream SHA256SUMS or `.sha256` on the first fetch; used for Ignition `verification.hash` (sha256 is supported in spec 3.4) |
| `source` | enum `fetched` \| `uploaded` | |
| `pinned_by` | text | operator id, or `startup` |
| `pinned_at` | timestamptz | |

- **Pin lifetime:** a pin outlives its artifact, so deleting the image and re-fetching it must match the pin.
- **Removing a pin:** an explicit admin API call, only when no profile references the version. The call is recorded as an event.

## Events (new phases and details)

| Phase | Outcome | Detail |
|---|---|---|
| `data_wipe_armed` | ok | `triggered_by`, `data_disk` |
| `data_wipe_consumed` | ok | `triggered_by`, `session_id`, `data_disk` |
| `media_verify` (reused) | ok / error | adds `kind` (`flatcar_update` \| `compose_sysext`), `version`, and `sha256` (Compose) |
| `install_report` (reused) | error | `reason` ∈ `data_disk_missing` \| `data_disk_same_as_install` \| `data_disk_not_a_disk` \| `data_disk_probe_failed` \| `data_disk_foreign`, with `found` (e.g. `xfs label=backup`, `gpt partition table`) |
| `verify_report` (reused) | ok / error | new checks: `data_disk_mounted`, `docker_on_data_disk`, `compose_available`, `update_conf` |

## Required verify checks

`requiredChecks(profile, machine)` replaces the 002 machine-only form:

- the 002 checks;
- `prod_address`, when the machine has a production network;
- `update_conf`, always for Flatcar;
- `data_disk_mounted` and `docker_on_data_disk`, when `data_disk_enabled`;
- `compose_available`, when `compose_version != ''`.

## Configuration (netbootd.yaml)

```yaml
boot_files:
  flatcar:
    update_server_url: ""      # e.g. http://nebraska.lan:8000/v1/update/ ; empty: internal source unavailable
    package_dir: ""            # Nebraska's flatcar-packages-path; empty: payloads stored but not published
    fetch_update_payloads: true
  compose:
    auto_fetch: false
    versions: []               # e.g. ["2.34.0"]
    base_url: ""               # default: sysext-bakery GitHub release download base (research R6)
```
