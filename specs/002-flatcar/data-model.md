# Data Model: Flatcar Container Linux Installation

These are changes relative to `specs/001-netboot-manager/data-model.md`. Entities not
listed here are unchanged.

## Enums

- `os_family` (new): `ubuntu`, `flatcar`.
- `artifact_kind` (extended): `kernel`, `initrd`, `ipxe_bin`, `other`, **`flatcar_image`**, **`signature`**.
- `session_state` (extended): `active`, `completed`, `failed`, `stale`, **`verifying`** (Flatcar only, research R12).
- `ubuntu_release`: no longer used as a column type after migration 0008. Values are kept as text in `release`.

## Profile (extended)

| Field | Type | Applies to | Rules |
|---|---|---|---|
| os_family | os_family | all | NOT NULL, default `ubuntu`; immutable after create (clone to change) |
| release | text | all | ubuntu: `jammy` \| `noble`; flatcar: `stable` \| `beta` \| `alpha` |
| flatcar_version | text | flatcar | `''` or `^\d+\.\d+\.\d+$`; empty = newest stored for channel |
| install_disk | text | flatcar | `^/dev/[A-Za-z0-9/_.:+-]+$`, no `..` segment, ≤ 255 chars (allows `/dev/disk/by-path/pci-0000:00:1f.2-ata-1`), default `/dev/sda`; must be `''` for ubuntu |
| firewall_allow | text[] | flatcar | ≤ 64 entries, each `^(tcp\|udp)/\d{1,5}(-\d{1,5})?$`, ports 1–65535, ranges ordered; must be empty for ubuntu (research R11) |
| butane_extra | text | flatcar | `''` or valid Butane (variant flatcar, version 1.1.0), ≤ 64 KiB, no conflicts (research R10) |
| storage_layout, network_config, packages, late_commands, user_data_template, keyboard_layout, keyboard_variant, locale, timezone | (unchanged) | ubuntu | for flatcar: must be empty/default; otherwise field error `"not supported for flatcar"` |
| install_username, password hash, ssh_authorized_keys, default_dns, kernel_cmdline_extra | (unchanged) | all | same rules as 001; empty username ⇒ `ubuntu` / `core` per family. **Flatcar: ≥ 1 SSH key required**; the password is for console login only (FR-005, FR-022) |

DB constraints (migration 0008):
- `CHECK (os_family <> 'ubuntu' OR release IN ('jammy','noble'))`
- `CHECK (os_family <> 'flatcar' OR release IN ('stable','beta','alpha'))`
- `CHECK (os_family = 'flatcar' OR (install_disk = '' AND butane_extra = '' AND flatcar_version = '' AND cardinality(firewall_allow) = 0))`
- `CHECK (os_family <> 'flatcar' OR cardinality(ssh_authorized_keys) >= 1)`

Making os_family immutable keeps assigned machines and history unambiguous. To switch an
existing profile to the other family, clone it and choose the new family.

## BootArtifact (extended)

| Field | Type | Notes |
|---|---|---|
| os_family | os_family NULL | NULL for `ipxe_bin`/`other` without a release |
| release | text NULL | ubuntu codename, or flatcar channel the version was fetched for |
| version | text NOT NULL default `''` | flatcar version, e.g. `4757.2.5`; `''` for ubuntu |
| kind | artifact_kind | + `flatcar_image`, `signature` |
| filename | text | globally UNIQUE; flatcar files are stored as `flatcar-<version>-<upstream name>` (flat layout); `/boot/flatcar/{version}/{file}` maps the upstream name back to it |

The unique key is `(os_family, release, version, kind, filename)`. A complete Flatcar set
for a version is kernel, initrd, flatcar_image, and the `signature` for the image (the
PXE `.sig` files are verified at fetch time and are not stored).

Lookup rules (research R8):
- A pinned version matches on `version` alone, whatever `release` it was fetched under.
- An unpinned profile takes the highest `version` among complete sets with
  `release = channel`.

Flatcar uploads must include a verified signature (research R7). The `signature` row for
the install image is stored. PXE signatures are verified, then discarded.

The boot file lookup key is the string `<release>` for Ubuntu and `flatcar-<version>`
for Flatcar. `ReferencedByRelease` becomes `ReferencedBy(os_family, release, version)`:
- A Flatcar version is referenced when a profile pins it (matched by version alone).
- A version is also referenced when it is the newest stored version of a channel that an
  unpinned profile uses.

## SeedPayload (Valkey token, extended)

| Field | Notes |
|---|---|
| session_id, machine_id, password_hash | unchanged |
| os_family | `ubuntu` \| `flatcar` |
| flatcar_version | version resolved at iPXE time; the install config + mirror use only this |
| purpose | `install` (default, empty for existing tokens) \| `verify` |
| verify_token | install tokens only: the verify token issued at first Ignition render, reused on retries |

TTLs:
- An install token starts at `seed_token_ttl`. A successful Ignition fetch extends it to
  `boot.flatcar_install_timeout` (default 90m).
- A verify token lasts `flatcar_install_timeout + verify_timeout`.
- Both are single-use at their terminal POST.

## Session (extended)

| Field | Type | Notes |
|---|---|---|
| state | session_state | + `verifying` |
| install_started_at | timestamptz NULL | Flatcar only: set once, at the first successful Ignition fetch; the sweeper uses it for `flatcar_install_timeout` instead of the stale timeout (research R14) |
| verifying_since | timestamptz NULL | set when a Flatcar install report is ok; the sweeper uses it for `verify_timeout` |

## Machine, Event

The schema does not change. Flatcar uses existing event phases. New `detail` keys:
`os_family`, `flatcar_version`, and `reason=missing_boot_files`. A new phase,
`media_verify` (outcome ok/error, detail: channel, version, file, `triggered_by` =
operator id or `startup` or `upload`), comes from the fetcher and the upload path.
Another new phase, `verify_report` (outcome ok/error, detail: `checks[]`,
`ssh_probe`), comes from first-boot verification.

## State transitions

Ubuntu is unchanged:

`active` → (report ok) `completed`, machine `installed`

`active` → (report failed / sweeper timeout) `failed`

Flatcar:

```text
active ──install report ok──▶ verifying ──verify ok + ssh probe ok──▶ completed (machine installed)
  │                              ├──verify with a failed check / probe fail──▶ failed (machine failed)
  │                              └──sweeper: verifying_since older than verify_timeout──▶ failed (reason verify_timeout)
  ├──install report failed──▶ failed
  ├──sweeper, no Ignition fetch yet: started_at older than stale_session_timeout──▶ failed (stale timeout)
  └──sweeper, after Ignition fetch: install_started_at older than flatcar_install_timeout──▶ failed (install_timeout)
```

While a session is `verifying`, the machine netboots to local disk (`exit`). Cancelling
a `verifying` session sets `failed`, the same as cancelling an `active` one.
