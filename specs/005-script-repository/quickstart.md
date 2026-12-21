# Quickstart: Script Repository (validation guide)

Runnable scenarios that prove the feature end to end. References
[contracts/](./contracts/) and [data-model.md](./data-model.md) rather than
repeating shapes. Assumes a running Universe (admin API `:8080`, boot-HTTP
`:8082`) with at least one installed host whose runner is present (staged at
provision time).

## Prerequisites

- An installed host known to Universe, checking in over boot-HTTP, with the
  script runner unit + timer active.
- Operator access to the admin API / web UI.
- Backend: `GOMODCACHE=/home/sko/go-local/mod GOFLAGS=-mod=mod` for local builds.

## Scenario 1 — store → assign → verified run → audit (US1 + US2, P1)

1. Create a script and publish v1:
   - `POST /api/v1/scripts` `{ name: "touch-marker", content: "#!/bin/bash\ntouch /run/universe-ran\n" }`
   - `POST /api/v1/scripts/{id}/versions/1:publish`
2. Assign it to the host (pinned v1):
   - `POST /api/v1/scripts/{id}/assignments` `{ target_kind: "host", target_id: "<mac>", version_mode: "pinned", pinned_version: 1 }`
3. Wait for the host's next check-in (or trigger the timer).
4. **Expected**: `/run/universe-ran` exists on the host; `GET /api/v1/machines/{id}/executions` shows one execution: `touch-marker` v1, `succeeded`, `exit_status 0`, with start/finish times.

## Scenario 2 — integrity failure is refused (SC-002, FR-008)

1. With the script assigned, simulate a tampered delivery (serve altered bytes
   whose hash ≠ recorded `content_hash`).
2. **Expected**: the host does **not** run it; execution recorded as
   `integrity_failed`; `/run/universe-ran` absent; nothing marked succeeded.

## Scenario 3 — versioning & pinning (US3, SC-004)

1. Edit the script → v2 (`PUT`), publish v2.
2. Host A pinned to v1, host B assigned `current`.
3. **Expected**: A runs v1, B runs v2; each execution records its exact version;
   A's result is unchanged by the v2 publish.

## Scenario 4 — publish/withdraw gating (US4, SC-005)

1. Assign a script that is still a **draft** → **Expected**: host obtains nothing
   (empty `pending`); no run.
2. Publish, let it run, then **withdraw** v1.
3. **Expected**: a fresh host checking in no longer obtains v1; the earlier
   host's execution record remains intact.

## Scenario 5 — idempotency & stuck runs (SC-006, FR-013/FR-018)

1. Let an assigned script run to completion, then force the host to re-check-in.
2. **Expected**: no second run, no duplicate execution (local done-marker +
   `(assignment, version)` uniqueness).
3. Assign a script that never reports (e.g. host offline after fetch); after the
   timeout window.
4. **Expected**: execution shows `timed_out`, never `succeeded`; a late report
   reconciles idempotently.

## Scenario 6 — failure is surfaced (SC-007)

1. Assign a script that exits non-zero (`#!/bin/bash\nexit 7\n`).
2. **Expected**: execution `failed`, `exit_status 7`; visible in the failures
   filter; host is not reported as having completed it successfully.

## Automated test mapping

- **Unit/integration** (`backend/tests/integration`, testcontainers): assign →
  pending → fetch → report, incl. integrity failure, denial, withdraw, pinning,
  idempotent re-report, sweeper timeout.
- **e2e** (`backend/tests/e2e`, `//go:build e2e`, QEMU): a real host runs the
  runner, fetches+verifies+runs+reports Scenarios 1, 2, 5, 6.
- **Frontend** (`frontend/tests/unit`, vitest): ScriptEditor validation,
  version list/states, assignment form, execution-history rendering + filters.
