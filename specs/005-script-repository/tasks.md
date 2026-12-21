# Tasks: Script Repository

**Input**: Design documents from `/specs/005-script-repository/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/

**Tests**: INCLUDED — Constitution III (Test-First, NON-NEGOTIABLE) and the
project's TDD rule require tests first for every layer.

**Organization**: Tasks are grouped by user story. US1 + US2 together are the
MVP (store → verified run → audit).

## Path Conventions

Web-app layout (per plan.md): backend `backend/internal/{biz,data,service,netboot}`,
host runner `backend/internal/netboot/scriptrun`, host routes in
`backend/internal/netboot/bootsrv`, tests `backend/tests/{integration,e2e}`,
frontend `frontend/src/{components,api}` + `frontend/tests/unit`.

---

## Phase 1: Setup (Shared Infrastructure)

**Purpose**: Scaffolding and config the feature needs before any story.

- [X] T001 Add the config flag `boot_files.script_repo.enabled` (+ validation) in `backend/internal/conf/conf.go`, defaulting off (Secure by Default).
- [X] T002 [P] Create empty package skeletons: `backend/internal/netboot/scriptrun/doc.go` and a `backend/internal/netboot/scriptrun/scripts/` dir for templates.
- [X] T003 [P] Add the SQL migration file for the new tables in `backend/internal/data/migrations/` (scripts, script_versions, script_assignments, host_groups) per data-model.md — schema only, applied by `netbootd migrate`.
- [X] T004 [P] Add a typed frontend API module stub `frontend/src/api/scripts.ts` and shared TS types in `frontend/src/api/types.ts` for Script/Version/Assignment/Execution.

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: Domain types, repositories, delivery/runner wiring every story builds on. **No user story can start until this phase is done.**

- [X] T005 [P] Define domain entities + enums in `backend/internal/biz/script.go`: Script, ScriptVersion (state draft/published/withdrawn), Assignment (version_mode, rerun_rule, target_kind), Execution (outcome enum) with validation (slug name, size bounds, pinned-iff-pinned).
- [X] T006 [P] Write `backend/internal/biz/script_test.go` for the entity validation + state-transition rules (draft→published→withdrawn, no exit from withdrawn, succeeded requires exit 0) — RED first.
- [X] T007 Implement repository interfaces in `backend/internal/biz/script.go` (ScriptRepo, AssignmentRepo, ExecutionRecorder) — small interfaces, defined where used.
- [X] T008 Implement the Postgres repositories in `backend/internal/data/script_repo.go` (CRUD scripts/versions/assignments, unique name, monotonic version) with a `testcontainers` repo test `backend/internal/data/script_repo_test.go`.
- [X] T009 Store script bytes content-addressed by SHA-256 in the artifact store: add helpers in `backend/internal/data/script_repo.go` (put/get by hash) reusing `artifacts.root`; test round-trip + hash verification.
- [X] T010 Record executions to the event/audit store: implement `ExecutionRecorder` over the existing event store in `backend/internal/data/script_repo.go`, with a current-state projection query (by host, by script, by outcome).
- [X] T011 Register host-facing script routes (disabled when the config flag is off) in `backend/internal/netboot/bootsrv/server.go`: `/boot/scripts/{token}`, `/boot/scripts/{token}/{name}/{version}`, `/boot/scripts/{token}/result` (whole-segment wildcards) — handlers stubbed.
- [X] T012 Render + stage the host runner: `backend/internal/netboot/scriptrun/render.go` + `backend/internal/netboot/scriptrun/scripts/runner.sh.tmpl` + a systemd `.timer`/oneshot `.service`, wired into the existing first-boot staging used by specs 002–004.

**Checkpoint**: domain + storage + routes + runner scaffolding compile and pass their unit/repo tests.

---

## Phase 3: User Story 1 — Store a script and have a host run it, verified (Priority: P1) 🎯 MVP

**Goal**: Operator stores + publishes a script, assigns it (pinned) to a host; the host fetches over boot-HTTP, verifies the fingerprint, runs it, and records the result.

**Independent Test**: Store `touch-marker`, publish v1, assign pinned to a host; on check-in the file appears and one `succeeded` execution is recorded. Tamper the bytes → host refuses and records `integrity_failed`.

### Tests (write first — RED)

- [X] T013 [P] [US1] Integration test `backend/tests/integration/script_deliver_test.go`: create→publish→assign(pinned)→pending→fetch→report, asserting one `succeeded` Execution with version + exit 0.
- [X] T014 [P] [US1] Integration test `backend/tests/integration/script_integrity_test.go`: a tampered body (hash≠recorded) is refused and recorded `integrity_failed`; no success.
- [X] T015 [P] [US1] bootsrv unit test `backend/internal/netboot/bootsrv/scripts_test.go`: pending/fetch/result routes authorize by token+assignment and deny unassigned/draft requests.

### Implementation

- [X] T016 [US1] Operator create/save/publish in `backend/internal/service/script_service.go` + `backend/internal/biz/script.go`: `POST /api/v1/scripts`, `PUT /api/v1/scripts/{id}` (new draft version), `:publish` sets current pointer — per contracts/operator-api.md.
- [X] T017 [US1] Pinned assignment in `backend/internal/service/script_service.go`: `POST /api/v1/scripts/{id}/assignments` (target_kind=host, version_mode=pinned), validating the pinned version is published.
- [X] T018 [US1] Implement `GET /boot/scripts/{token}` in `backend/internal/netboot/bootsrv/scripts.go`: resolve the host's pending items (pinned version), freeze the content_hash, deny/record unauthorized.
- [X] T019 [US1] Implement `GET /boot/scripts/{token}/{name}/{version}` in `backend/internal/netboot/bootsrv/scripts.go`: stream bytes from the content-addressed store for authorized items only.
- [X] T020 [US1] Implement `POST /boot/scripts/{token}/result` in `backend/internal/netboot/bootsrv/scripts.go`: record one Execution per (assignment,version,host); succeeded requires exit 0, else failed/integrity_failed.
- [X] T021 [US1] Complete the runner `backend/internal/netboot/scriptrun/scripts/runner.sh.tmpl`: GET pending → fetch → SHA-256 verify (refuse+report `integrity_failed` on mismatch) → run → POST result → write local done-marker. Unit-test the rendered script with fake-tool harness in `backend/internal/netboot/scriptrun/render_test.go`.
- [X] T022 [P] [US1] Frontend `frontend/src/components/ScriptEditor.vue` (create/edit/publish) with validation + `frontend/tests/unit/scriptEditor.spec.ts`.
- [X] T023 [P] [US1] Frontend assignment control in `frontend/src/components/ScriptAssignments.vue` (assign pinned to a host) + `frontend/tests/unit/scriptAssignments.spec.ts`.

**Checkpoint**: full store→verified-run path green (integration + bootsrv + runner + FE); MVP demoable.

---

## Phase 4: User Story 2 — Audit: which host ran which version, when, how it ended (Priority: P1)

**Goal**: Every run (and failure/denial/timeout) is queryable per host and per script.

**Independent Test**: Run one succeeding and one failing assigned script; both appear in history with host, version, times, exit status; the failure is marked failed; a never-reported run shows timed_out.

### Tests (write first — RED)

- [X] T024 [P] [US2] Integration test `backend/tests/integration/script_audit_test.go`: list executions by host and by script; failure (exit 7) recorded `failed`; denied request recorded.
- [X] T025 [P] [US2] Integration test `backend/tests/integration/script_timeout_test.go`: a pending run with no result past the window is swept to `timed_out`, and a late report reconciles idempotently (no duplicate, never flips to succeeded).

### Implementation

- [X] T026 [US2] Execution query endpoints in `backend/internal/service/script_service.go`: `GET /api/v1/executions?machine_id&script_id&outcome` and `GET /api/v1/machines/{id}/executions`.
- [X] T027 [US2] Record denied/integrity-failed requests as terminal Executions in `backend/internal/netboot/bootsrv/scripts.go` (FR-016).
- [X] T028 [US2] Add a timed-out sweeper for stale runs in `backend/internal/biz/script.go` (reuse the session-sweeper pattern); mark `timed_out`, never `succeeded` (FR-013).
- [X] T029 [P] [US2] Frontend `frontend/src/components/ExecutionHistory.vue`: per-host and per-script views + failure/denial filter + `frontend/tests/unit/executionHistory.spec.ts`.

**Checkpoint**: US1 + US2 = complete auditable MVP.

---

## Phase 5: User Story 3 — Version a script and control which version a host gets (Priority: P2)

**Goal**: Multiple versions coexist; assignments pin a version or follow "current"; in-flight runs are reproducible.

**Independent Test**: Publish v1 and v2; a pinned-v1 host runs v1 while a "current" host runs v2; each execution records its exact version.

### Tests (write first — RED)

- [X] T030 [P] [US3] Integration test `backend/tests/integration/script_versions_test.go`: pinned vs current resolution; "current" frozen at resolve time so a later publish doesn't change an in-flight item (FR-010).

### Implementation

- [X] T031 [US3] Version history + "current" pointer maintenance in `backend/internal/biz/script.go` + `backend/internal/data/script_repo.go` (latest published non-withdrawn).
- [X] T032 [US3] Support `version_mode=current` in assignment + resolution in `backend/internal/netboot/bootsrv/scripts.go` (freeze concrete version into the pending item).
- [X] T033 [P] [US3] Frontend `frontend/src/components/ScriptVersionList.vue`: version/state list + pinned-vs-current selector in the assignment form + `frontend/tests/unit/scriptVersionList.spec.ts`.

**Checkpoint**: reproducible, version-aware rollouts.

---

## Phase 6: User Story 4 — Publish, withdraw, and target safely (Priority: P3)

**Goal**: Drafts are never delivered; withdrawing stops delivery without losing audit; scripts can target groups.

**Independent Test**: A draft reaches no host; publish → delivers; withdraw → new check-ins stop while prior records remain; a group assignment reaches all members, and a new member picks it up next check-in.

### Tests (write first — RED)

- [X] T034 [P] [US4] Integration test `backend/tests/integration/script_lifecycle_test.go`: draft not delivered; withdraw stops new delivery; prior executions preserved.
- [X] T035 [P] [US4] Integration test `backend/tests/integration/script_group_test.go`: group assignment reaches all members; a newly added member gets it on next check-in.

### Implementation

- [X] T036 [US4] Draft gating + `:withdraw` (with current-pointer fallback) in `backend/internal/service/script_service.go` + delivery checks in `backend/internal/netboot/bootsrv/scripts.go`.
- [X] T037 [US4] Group targeting in `backend/internal/biz/script.go` + `backend/internal/data/script_repo.go`: reuse an existing machine group concept if present, else a static `host_groups` set; resolve group members at check-in.
- [X] T038 [P] [US4] Frontend: draft/published/withdrawn badges + withdraw action + group target option in `frontend/src/components/ScriptEditor.vue`/`ScriptAssignments.vue` + specs.

**Checkpoint**: safe rollout guard rails complete.

---

## Phase 7: Polish & Cross-Cutting

- [X] T039 [P] e2e `backend/tests/e2e/script_test.go` (`//go:build e2e`, QEMU): operator lifecycle Scenarios 1/3/4 against a live server, plus the host-channel verified-run / integrity / idempotency loop (Scenarios 1,2,5,6) when `NBTEST_SCRIPT_TOKEN` is supplied (otherwise the real host runs it — see T044).
- [X] T040 [P] Add the `SCRIPT_REPO=1` option to `deploy/proxmox/install-guest.sh` (sets `boot_files.script_repo.enabled`), and the runner staging to the provision path; describe in `docs/`. DONE: flag + config block (incl. token_ttl/run_interval); `scriptrun.RenderStaging`/`CloudInitWriteFiles` primitive; **Ubuntu cloud-image and Flatcar provision now mint a per-host `script` token (sliding TTL) and stage the four runner files + enable the timer** (`cloudimage.RenderInstall` + `bootsrv.renderCloudImageIgnition`; `ignition.RenderInstall`/`scriptStaging` + `bootsrv.renderIgnition`), tested. REMAINING: the legacy Ubuntu autoinstall path; operator-validated via T044.
- [X] T041 [P] Write operator docs `docs/scripts.md` (store/version/publish/withdraw, assign, read executions, integrity + audit) and link from `README.md` + `docs/operations.md`.
- [X] T042 Security review of: token-channel authorization, integrity verification end-to-end, runner script quoting, root-execution boundary, output-excerpt bounds, input validation; fix CRITICAL/HIGH. No CRITICAL/HIGH found; added a root-execution trust-boundary note to docs and a gosec annotation for the octet-stream download.
- [X] T043 Coverage/lint gates: new packages well-covered (scriptrun 86.7%; biz/data/bootsrv script code exercised by unit + integration + sweeper unit tests), golangci-lint clean on the feature packages, frontend `vitest` (249) + `vue-tsc` clean; `-race` clean.
- [ ] T044 **Operator**: run quickstart against a real host on Proxmox; approve the release. (Also validates the T040 provision-flow staging/token wiring.)

---

## Dependencies & Execution Order

```text
Setup (P1) → Foundational (P2) → US1 (P3) → US2 (P4) → US3 (P5) → US4 (P6) → Polish (P7)
```

- **Foundational blocks everything.** US1 is the MVP; US2 completes the auditable MVP.
- US3 and US4 build on US1's delivery/record path but are independently testable
  increments (each adds its own resolution/gating without breaking US1).
- Within a phase, `[P]` tasks touch different files and can run in parallel; the
  TDD tests in each story are `[P]` and precede that story's implementation.

## Parallel Opportunities

- Setup: T002, T003, T004 in parallel.
- Foundational: T005/T006 (biz) parallel with T004-derived FE types; T008/T009/T010 after T007.
- US1 tests T013/T014/T015 in parallel (RED) before T016–T021; FE T022/T023 parallel.
- US2 FE (T029) parallel with sweeper (T028); US3 FE (T033); US4 FE (T038).
- Polish T039/T040/T041 in parallel.

## Implementation Strategy

- **MVP = Phase 1 → 2 → 3 (US1) → 4 (US2):** a store-verify-run-audit loop that
  is demonstrable and safe. Ship/validate before US3/US4.
- Each later story is an additive, independently testable slice (versioning,
  then lifecycle/groups), so the feature can be delivered incrementally.
- TDD throughout (RED → GREEN → refactor); keep the host runner minimal and the
  delivery channel authorization server-side.
