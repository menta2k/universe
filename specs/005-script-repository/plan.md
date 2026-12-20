# Implementation Plan: Script Repository

**Branch**: `005-script-repository` | **Date**: 2026-12-20 | **Spec**: [spec.md](./spec.md)

**Input**: Feature specification from `/specs/005-script-repository/spec.md`

## Summary

Universe becomes a versioned, integrity-verified repository of bash scripts that
installed hosts fetch over the existing boot-HTTP channel and run, with every run
recorded for audit. Operators store/version/publish scripts and assign them
(pinned version or "current published") to a host or group. On its regular
check-in a host pulls its pending assignments, verifies each script against its
stored fingerprint before running, executes it, and posts the result (host,
script, version, start/finish, exit status) back to Universe. Delivery, host
identity, and audit all reuse the mechanisms built for netboot provisioning
(bootsrv token channel, machine registry, event store); the only new host-side
piece is a small runner installed at provision time via the existing first-boot
machinery. v1 is pull/assignment-driven — immediate push and recurring schedules
are deferred.

## Technical Context

**Language/Version**: Go 1.25 (backend), TypeScript + Vue 3 (frontend)

**Primary Dependencies**: go-kratos (API), existing `internal/netboot/bootsrv`
(boot-HTTP delivery + token payloads), `internal/biz` (domain), `internal/data`
(PostgreSQL/TimescaleDB repos), Vuetify 3; host-side runner is a small POSIX
`bash` + `curl` unit reusing the first-boot/verify pattern from specs 002–004.

**Storage**: PostgreSQL (scripts, versions, assignments), TimescaleDB-backed
event/execution records (reuse the existing event store for audit); script
bytes stored in the artifact store (`artifacts.root`) keyed by content hash.

**Testing**: `go test` table-driven + `testcontainers` integration + `//go:build
e2e` QEMU e2e (host actually fetches+runs+reports); `vitest` + `vue-tsc` frontend.

**Target Platform**: Linux hosts installed by Universe (amd64/arm64 as provisioned);
operator UI in-browser.

**Project Type**: Web service (Go backend + Vue frontend) with a machine-facing
HTTP delivery channel and a host-side runner.

**Performance Goals**: A fleet-wide assignment to N hosts yields one verified run
+ one execution record per host on each host's next check-in; delivery streams
script bytes without buffering the whole file; check-in resolution is O(assignments
for that host).

**Constraints**: No new inbound service or auth scheme — reuse the bootsrv token
channel and per-machine identity. A host MUST NOT run unverified bytes. Runs are
idempotent per assigned version (no duplicate/partial executions on retry).

**Scale/Scope**: Fleet-scale (hundreds–low thousands of hosts); scripts are small
(KBs–low MBs). Four user stories, ~18 functional requirements.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

- **I. Declarative, Reproducible Provisioning** — PASS. Scripts are versioned,
  immutable once fingerprinted, and never edited in place; a host's run is
  reproducible via pinned versions and fixed "current" resolution (FR-002,
  FR-003, FR-010). Assignments are declarative records, not hand-run commands.
- **II. Unattended & Idempotent Netinstall** — PASS. Runs happen on the host's
  unattended check-in; each assigned version runs at most once per host and
  retries never duplicate or partially apply (FR-014, FR-018). Failures are
  recoverable by re-check-in.
- **III. Test-First & Verified Bootstrap (NON-NEGOTIABLE)** — PASS. TDD across
  all layers; the host verifies every script against its fingerprint before
  running and refuses on mismatch (FR-008), mirroring the verified-bootstrap
  rule. e2e proves a real host fetches, verifies, runs, and reports.
- **IV. Secure by Default** — PASS with attention. Content integrity verified
  end-to-end (checksum); delivery authorized per-host via the existing one-time
  token channel; input validated at the operator boundary; no long-lived
  plaintext secrets introduced (FR-008, FR-009, FR-016, FR-017). **Attention:**
  scripts run as root on hosts — see Complexity Tracking for the trust boundary
  and the v1 decision to rely on operator authorship + integrity + access control
  rather than sandboxing.
- **V. Observability & Auditability** — PASS. Every run, integrity failure, and
  denied request is recorded with host/script/version/time/outcome and surfaced
  to operators (FR-012, FR-013, FR-015, FR-016); reuses the provisioning event
  store.

**Result**: PASS (one justified attention item tracked below). No gate blocks
Phase 0.

## Project Structure

### Documentation (this feature)

```text
specs/005-script-repository/
├── plan.md              # This file
├── research.md          # Phase 0 output
├── data-model.md        # Phase 1 output
├── quickstart.md        # Phase 1 output
├── contracts/           # Phase 1 output (HTTP + host runner contracts)
├── checklists/
│   └── requirements.md  # from /speckit-specify
└── tasks.md             # Phase 2 output (/speckit-tasks)
```

### Source Code (repository root)

```text
backend/
├── internal/
│   ├── biz/                      # domain: Script, ScriptVersion, Assignment,
│   │                             #   Execution; publish/withdraw/resolve rules
│   ├── data/                     # Postgres repos + migrations; artifact-store
│   │                             #   content-addressed script bytes
│   ├── service/                  # operator API (create/update/publish/assign,
│   │                             #   list executions)
│   └── netboot/
│       ├── bootsrv/              # new host-facing routes: pending assignments,
│       │                         #   script fetch by name/version, result report
│       └── scriptrun/            # render the host-side runner (unit + script),
│                                 #   staged via the existing first-boot machinery
└── tests/
    ├── integration/              # testcontainers: assign→deliver→report flow
    └── e2e/                      # //go:build e2e: real host fetch+verify+run+report

frontend/
├── src/
│   ├── components/               # ScriptEditor, ScriptVersionList,
│   │                             #   ScriptAssignments, ExecutionHistory
│   └── api/                      # typed client for the script endpoints
└── tests/unit/                   # vitest specs for the above

deploy/
└── (config): boot_files/script_repo enable flag + docs
```

**Structure Decision**: Reuse the established Go web-service layout (biz/data/
service/netboot) and the Vue component/test layout from specs 001–004. The only
new backend package is `internal/netboot/scriptrun` (renders the host runner,
analogous to `cloudimage`/`ignition`), plus new routes in the existing `bootsrv`
server and new repos/migrations in `data`. No new top-level projects.

## Complexity Tracking

| Violation / Attention | Why Needed | Simpler Alternative Rejected Because |
|-----------|------------|-------------------------------------|
| Scripts run as **root** on hosts with no sandbox (v1) | Fleet-management scripts (package installs, service config, disk ops) inherently need root; sandboxing bash meaningfully is a large, separate effort | A restricted/unprivileged runner would block the actual use cases and give false assurance; v1 instead leans on three real controls — operator authorship, end-to-end integrity verification, and per-host authorization — and defers sandboxing/signing as future hardening. Tracked, not silently accepted. |
| New host-side **runner** component | A host must pull, verify, run, and report on its own schedule; nothing existing does this for arbitrary scripts | Reusing the one-shot verify unit alone cannot handle repeated, assignment-driven fetch/report; the runner is deliberately minimal (bash + curl + a systemd timer/unit) and installed via the existing first-boot path rather than as a new product. |
