# Research: Script Repository (Phase 0)

Decisions that resolve the plan's open points. Each: Decision / Rationale /
Alternatives considered.

## R1. Trigger model — pull, assignment-driven

**Decision**: v1 is pull-based. An operator creates an *assignment* (script +
pinned-or-current version → host or group). On its regular check-in the host asks
Universe for its *pending* assignments, fetches and verifies each, runs it, and
reports the result. No server→host push; no recurring schedule.

**Rationale**: Matches the project's unattended, pull-based provisioning model
(Constitution II) and the existing bootsrv token channel — no new inbound service
or auth. A host behind NAT/firewall needs no reachability. Idempotency is natural:
"pending" = assigned-and-not-yet-recorded-for-this-version.

**Alternatives considered**: (a) Operator-initiated immediate push — needs a
reverse channel/agent socket and reachability; deferred as a future "run now"
nicety layered on the same assignment model. (b) Host-side cron/recurring —
useful for drift remediation but expands scope (schedules, overlap, backoff);
deferred. Both are additive to the v1 record shape, so deferring them costs no
rework.

## R2. Host check-in & runner mechanism

**Decision**: A minimal host-side runner installed at provision time via the
existing first-boot machinery (the same staging path specs 002–004 use for
`verify.sh`/units). It is `bash` + `curl` driven by a systemd `.timer` +
oneshot `.service`. Each tick: GET pending assignments (by host token), and for
each, fetch → verify → run → POST result. A local marker records
already-completed `assignment+version` so a crash mid-cycle never re-runs a
finished one.

**Rationale**: Reuses proven, auditable first-boot staging; no new package to
distribute; the token already identifies the host. A timer gives the "regular
check-in" without a long-running daemon.

**Alternatives considered**: A compiled agent (heavier to ship/update, overkill
for v1); reusing the one-shot verify unit (can't do repeated fetch/report).

## R3. Delivery route shape & authorization

**Decision**: Two host-facing bootsrv routes, both gated by the per-host token:
`GET /boot/scripts/{token}` → the host's pending assignments (script name,
version, content hash, re-run rule); `GET /boot/scripts/{token}/{name}/{version}`
→ the script bytes. The server serves a version only if it is published, not
withdrawn, and assigned to that host; everything else is denied and recorded.

**Rationale**: Mirrors the existing cloud-image/support routes (token in path,
server authorizes, Go `ServeMux` whole-segment wildcards). Keeps authorization on
the server; the host never enumerates.

**Alternatives considered**: Content-hash-only fetch (`/boot/scripts/{token}/
{hash}`) — cleaner caching but hides name/version from the audited request; keep
name+version in the path for legible audit and let the hash be the integrity
check. A single combined endpoint returning bytes inline — breaks streaming for
larger scripts.

## R4. Integrity verification

**Decision**: Each version has a SHA-256 content fingerprint computed at save.
The pending-assignments response carries the expected hash; the runner hashes the
fetched bytes and refuses to run on mismatch, recording an integrity failure.
Bytes are stored content-addressed in the artifact store under the hash.

**Rationale**: End-to-end integrity (Constitution IV) with the same hashing the
artifact store already uses; content-addressing gives natural dedup and immutable
versions (FR-002).

**Alternatives considered**: Operator PGP signing of scripts (stronger provenance)
— deferred as future hardening; the checksum chain over the authorized token
channel is sufficient for v1 and avoids key-management scope.

## R5. Result reporting, idempotency & stuck runs

**Decision**: The host POSTs a JSON result to `POST /boot/scripts/{token}/result`
(assignment id, version, started/finished timestamps, exit status, optional
truncated output). The server records one Execution per `(assignment, version,
host)`; a repeat POST for an already-recorded run is accepted idempotently (no
duplicate). A server-side sweeper (like the existing session sweeper) marks a run
that has not reported within a timeout as `timed_out`, never `succeeded`.

**Rationale**: Reuses the verify-report pattern (host POSTs JSON to a token
route) and the sweeper pattern for liveness (FR-013). Keying executions by
`(assignment, version)` enforces run-once (FR-014) and safe retries (FR-018).

**Alternatives considered**: Server polling the host for status (needs
reachability); storing full unbounded output (retention blow-up) — cap/truncate
output in v1.

## R6. Storage & audit sink

**Decision**: `scripts`, `script_versions`, `script_assignments` in PostgreSQL;
script bytes in the artifact store keyed by hash. Execution records go to the
existing TimescaleDB-backed event/audit store used by provisioning sessions, with
a queryable view by host and by script.

**Rationale**: Matches existing repositories/migrations and the event store built
for auditability (Constitution V); no new storage technology.

**Alternatives considered**: A separate executions table only — the event store
already gives time-series querying, retention, and the operator timeline; emit
execution events there and keep a lightweight current-state row if needed.

## R7. Host grouping / targeting

**Decision**: Reuse the existing machine identity and any existing tag/group
concept from the machine registry for group assignments; if only per-machine
exists today, v1 supports per-host assignment plus a simple static group
(named set of machine ids). New hosts entering a group pick up its scripts on
next check-in (FR-006, US4).

**Rationale**: Avoids inventing a grouping primitive; keeps targeting declarative.

**Alternatives considered**: Dynamic/selector-based groups (by OS family, labels)
— useful later; v1 uses explicit membership to keep rollout semantics obvious.

## R8. Publish / withdraw lifecycle

**Decision**: A version is `draft` on save, `published` when the operator
publishes, `withdrawn` when pulled. Only `published` is deliverable; `withdrawn`
stops new delivery but preserves prior Execution records (FR-004, FR-005). A
script's "current" pointer tracks the latest published, non-withdrawn version;
"current" is resolved to a concrete version at host check-in and frozen for that
run (FR-010).

**Rationale**: Prevents half-finished/known-bad scripts reaching the fleet while
keeping the audit trail intact; mirrors the cloud-image "ready/pinned" posture.

**Alternatives considered**: Delete-on-withdraw (loses audit); auto-publish on
save (no guard rail) — both rejected.
