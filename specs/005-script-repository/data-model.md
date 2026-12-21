# Data Model: Script Repository (Phase 1)

Entities, fields, relationships, validation, and state. Storage mapping per
[research.md](./research.md) R6 (PostgreSQL for metadata, artifact store for
bytes, event store for executions).

## Entity: Script

A named, operator-owned bash script; groups its versions.

| Field | Type | Notes |
|---|---|---|
| id | id | surrogate key |
| name | string | unique per repository; `^[a-z0-9][a-z0-9-]{0,62}$` |
| description | string | optional, bounded length |
| owner | string | operator who created it (from auth context) |
| current_version_id | id? | → the latest published, non-withdrawn ScriptVersion; null if none |
| created_at / updated_at | timestamp | |

**Validation**: name matches slug pattern and is unique; description ≤ limit.
**Relationships**: 1→N ScriptVersion; 1→N Assignment.

## Entity: ScriptVersion

An immutable snapshot of a script's contents.

| Field | Type | Notes |
|---|---|---|
| id | id | |
| script_id | id | → Script |
| version | int | monotonic per script, starts at 1 |
| content_hash | string | SHA-256 hex of the bytes; also the artifact-store key |
| size_bytes | int | bounded (reject oversized) |
| state | enum | `draft` \| `published` \| `withdrawn` |
| created_by | string | operator |
| created_at | timestamp | |
| published_at / withdrawn_at | timestamp? | |

**Validation**: content non-empty and ≤ max size; `content_hash` matches stored
bytes; a fingerprinted row is never mutated (new edit → new version). `version`
strictly increases and is never reused.
**State transitions**: `draft → published → withdrawn`. No transition out of
`withdrawn`. Only `published` is deliverable.
**Relationships**: N→1 Script; referenced by Execution.

## Entity: Assignment

Makes a script eligible for a host or group.

| Field | Type | Notes |
|---|---|---|
| id | id | |
| script_id | id | → Script |
| target_kind | enum | `host` \| `group` |
| target_id | id | machine id or group id |
| version_mode | enum | `pinned` \| `current` |
| pinned_version | int? | required when `version_mode = pinned` |
| rerun_rule | enum | `once_per_version` (default) \| `once` |
| created_by | string | operator |
| created_at | timestamp | |
| revoked_at | timestamp? | assignment withdrawn by operator |

**Validation**: `pinned_version` set iff `pinned`; pinned version must exist and
be published at resolve time; `target_id` must reference an existing host/group.
**Relationships**: N→1 Script; resolves to a concrete ScriptVersion at check-in.

## Entity: HostGroup *(if no existing grouping is reused — see R7)*

| Field | Type | Notes |
|---|---|---|
| id | id | |
| name | string | slug, unique |
| member_machine_ids | id[] | explicit membership (static, v1) |

**Relationships**: referenced by Assignment (`target_kind = group`). Prefer an
existing machine tag/group concept if present.

## Entity: Execution

One attempt by one host to run one resolved version. Emitted to the event/audit
store; a current-state projection may be kept for fast listing.

| Field | Type | Notes |
|---|---|---|
| id | id | |
| assignment_id | id | → Assignment (the authorization that produced it) |
| machine_id | id | the host |
| script_id / script_name | id / string | denormalized name for legible audit |
| version | int | the concrete, verified version that ran |
| content_hash | string | what was verified/run |
| started_at / finished_at | timestamp? | finished null while running |
| outcome | enum | `running` \| `succeeded` \| `failed` \| `timed_out` \| `integrity_failed` \| `denied` |
| exit_status | int? | process exit code when `failed`/`succeeded` |
| output_excerpt | string? | optional, truncated/size-bounded |
| reported_at | timestamp? | when the host posted the result |

**Validation / invariants**:
- Unique per `(assignment_id, machine_id, version)` — enforces run-once and
  idempotent re-report (FR-014, FR-018).
- `integrity_failed` and `denied` are terminal and never become `succeeded`.
- `outcome = succeeded` requires a reported `exit_status = 0`.
- A row with no `reported_at` past the timeout window → set `timed_out` by the
  sweeper (FR-013); never silently `succeeded`.
**Relationships**: N→1 Assignment; N→1 Script; N→1 Machine (host).

## Resolution rule ("current")

At host check-in, for each non-revoked Assignment targeting the host (directly or
via group) whose `(version)` has no terminal Execution yet:
1. resolve the concrete version — `pinned_version`, or the Script's
   `current_version_id` (latest published, non-withdrawn) for `current`;
2. if none deliverable (draft-only / withdrawn), skip (nothing pending);
3. freeze that version into the pending item with its `content_hash`.
The frozen version is what the host verifies and runs; a later publish does not
change an already-resolved pending item (FR-010).

## Audit queries

- **By host**: all Executions for a machine_id, newest first.
- **By script**: all Executions across versions of a script_id.
- **Failures/denials**: Executions where outcome ∈ {failed, timed_out,
  integrity_failed, denied}.
