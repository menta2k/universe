# Contract: Host-facing delivery channel + runner

Machine-facing routes on the boot-HTTP server, gated by the per-host token (same
mechanism as netboot seed/verify). The server authorizes every request against
the host's assignments and version state; unauthorized/draft/withdrawn → denied
and recorded (FR-009, FR-016). Go `ServeMux` whole-segment wildcards (`{name}`,
`{version}` as full segments).

## `GET /boot/scripts/{token}`  — pending assignments

Returns the host's pending items (resolved and frozen per data-model "current"
rule). An item is pending when a non-revoked assignment targets the host and has
no terminal Execution for its resolved version yet.

```json
{
  "host": "node-17",
  "pending": [
    { "assignment_id": "asg_…", "name": "harden-ssh", "version": 1,
      "content_hash": "sha256:…", "rerun_rule": "once_per_version" }
  ]
}
```
Empty `pending` when nothing to do (host does nothing — FR-014).

## `GET /boot/scripts/{token}/{name}/{version}`  — fetch bytes

Streams the script bytes for an item the host is authorized for. The runner
MUST hash the body and compare to `content_hash` before running; mismatch →
refuse + report `integrity_failed` (FR-008). 403/404 (recorded as `denied`) if
the host is not assigned this script/version, or it is draft/withdrawn.

## `POST /boot/scripts/{token}/result`  — report

```json
{ "assignment_id": "asg_…", "name": "harden-ssh", "version": 1,
  "content_hash": "sha256:…",
  "started_at": "2026-12-20T20:00:00Z", "finished_at": "2026-12-20T20:00:04Z",
  "outcome": "succeeded", "exit_status": 0,
  "output_excerpt": "…(truncated)…" }
```
- `outcome` ∈ `succeeded|failed|integrity_failed`. Server records one Execution
  per `(assignment, version, host)`; a repeat POST for an already-recorded run
  is accepted idempotently (FR-018).
- `succeeded` requires `exit_status = 0`; otherwise recorded as `failed`.
- A pending run with no result before the timeout is swept to `timed_out`
  (FR-013) — the host reporting late still reconciles idempotently.

## Host runner behavior (reference)

Installed at provision time via the existing first-boot staging. On each timer
tick:
1. `GET /boot/scripts/{token}`.
2. For each pending item not already marked done locally
   (`/var/lib/netbootd/scripts/<assignment>-<version>.done`):
   a. `GET …/{name}/{version}`; compute SHA-256; **refuse + report
      `integrity_failed`** on mismatch.
   b. Run the verified script, capturing exit status, start/finish, bounded
      output.
   c. `POST …/result`; on success write the local done-marker so a crash never
      re-runs a finished item.
3. Idempotent, unattended, no server→host push (research R1/R2/R5).
