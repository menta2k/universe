# Feature Specification: Script Repository

**Feature Branch**: `005-script-repository`

**Created**: 2026-12-20

**Status**: Draft

**Input**: User description: "Universe acts as a bash script repository: operators store/manage bash scripts in Universe, installed hosts download them over HTTP and run them. Scripts are versioned and integrity-verified; hosts fetch by name/version over the existing boot-HTTP channel; execution is auditable (which host ran which script version, when, with what exit status)."

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Store a script and have a host run it, verified (Priority: P1)

An operator saves a bash script in Universe under a name. Universe assigns it a
version and records its integrity fingerprint. The operator assigns that script
to an installed host. The host obtains the script over the existing boot-HTTP
channel, confirms its integrity before doing anything with it, runs it, and the
host ends up in the state the script was meant to produce.

**Why this priority**: This is the core value — a central, trustworthy place to
keep scripts and a safe way to get them onto real machines and run them. Nothing
else in the feature matters if a host cannot obtain and run a stored script that
is provably the one the operator stored.

**Independent Test**: Store one script, assign it to one host, trigger the host,
and confirm the script ran and its effect is present on the host. Tamper with
the delivered bytes and confirm the host refuses to run it.

**Acceptance Scenarios**:

1. **Given** an operator has saved a script named `harden-ssh`, **When** they assign it to an installed host and the host next checks in, **Then** the host obtains exactly that script version and runs it.
2. **Given** a host has obtained a script, **When** the script's bytes do not match the recorded fingerprint, **Then** the host does not run it and the attempt is recorded as an integrity failure.
3. **Given** a script has already run successfully on a host for a given version, **When** the host checks in again with no new assignment, **Then** the script does not run a second time.

---

### User Story 2 - See which host ran which script version, when, and how it ended (Priority: P1)

After a host runs an assigned script, Universe records an execution entry: the
host, the script name and version, when it started and finished, and the exit
status (success or the failure code). An operator can review this history per
host and per script to confirm rollouts and diagnose failures without logging
into the host.

**Why this priority**: Running scripts on fleet machines without a record is
unsafe and unauditable. The feature's stated purpose explicitly includes
auditability, and operators need proof of what ran where before they trust the
mechanism with anything important. Paired with US1 as the minimum viable slice.

**Independent Test**: Run one assigned script that succeeds and one that fails,
then confirm both appear in the history with the correct host, version, times,
and exit status, and that the failure is clearly marked.

**Acceptance Scenarios**:

1. **Given** a host finished running an assigned script, **When** the operator opens the execution history, **Then** they see the host, script name, version, start/finish time, and exit status.
2. **Given** a script exited non-zero on a host, **When** the operator views that execution, **Then** it is marked as failed with its exit status, and the host is not reported as having completed the script successfully.
3. **Given** a host never reports a result within the expected window, **When** the operator views the execution, **Then** it is shown as still running or timed out rather than as succeeded.

---

### User Story 3 - Version a script and control which version a host gets (Priority: P2)

An operator edits an existing script. Universe keeps the previous version and
adds a new one; earlier versions remain retrievable. When assigning a script to a
host, the operator chooses either a specific pinned version or "the current
published version," so that a host's result is reproducible and an in-flight
rollout is not changed by a later edit.

**Why this priority**: Reproducibility and safe change are core to the project's
principles. Without versioning and pinning, an edit could silently change what a
host runs mid-rollout. Valuable but builds on the P1 store-and-run slice.

**Independent Test**: Save a script, pin a host to version 1, publish version 2,
and confirm the pinned host still runs version 1 while a host set to "current"
runs version 2.

**Acceptance Scenarios**:

1. **Given** a script has versions 1 and 2, **When** a host is pinned to version 1, **Then** the host obtains version 1 even though a newer version exists.
2. **Given** a host is assigned "the current published version," **When** a new version is published, **Then** the host obtains the new version on its next check-in and the change is recorded as a distinct execution.
3. **Given** an operator views a script, **When** they open its history, **Then** every published version and its fingerprint is listed.

---

### User Story 4 - Publish, withdraw, and target scripts safely (Priority: P3)

A saved script is a draft until the operator publishes it; only published
versions can be delivered to hosts. If a published version turns out to be bad,
the operator can withdraw it so hosts stop obtaining it, without deleting the
audit record of hosts that already ran it. Operators can target a script at a
single host or at a group of hosts.

**Why this priority**: Guard rails that prevent half-finished or known-bad
scripts from reaching the fleet, and make rollouts efficient. Important for real
use but the store/run/audit/version slices deliver value without it.

**Independent Test**: Keep a script as a draft and confirm no host can obtain it;
publish it and confirm hosts can; withdraw it and confirm new check-ins no longer
obtain it while the prior execution records remain.

**Acceptance Scenarios**:

1. **Given** a script version is a draft, **When** a host checks in with it assigned, **Then** the host does not obtain or run it.
2. **Given** a published version is withdrawn, **When** a host checks in afterward, **Then** it does not obtain that version, and hosts that already ran it still appear in the history.
3. **Given** a script is targeted at a group of hosts, **When** a new host joins that group, **Then** it obtains the script on its next check-in under the same rules.

---

### Edge Cases

- **Tampered or truncated delivery**: the delivered bytes do not match the recorded fingerprint → the host refuses to run and records an integrity failure (never runs unverified content).
- **Unauthorized host**: a host requests a script it is not assigned, or that is a draft/withdrawn → the request is denied and recorded; no bytes are served.
- **"Current" moves mid-flight**: a host resolves "current" to version N, then version N+1 is published before the host runs → the host runs the version it resolved and verified, and the execution records that exact version.
- **Withdrawn during a rollout**: a version is withdrawn after some hosts ran it and before others did → hosts that have not yet obtained it stop; already-recorded runs are untouched.
- **Host unreachable / offline**: a host cannot reach Universe at check-in → nothing runs; the host retries on its next check-in with no duplicate or partial run.
- **Script fails or hangs**: a script exits non-zero, or never finishes → the result is recorded as failed or timed out with its status; failures are never silently swallowed and never reported as success.
- **Re-run semantics**: the same version is assigned again to a host that already ran it → the system behaves predictably per the chosen re-run rule (default: run once per assigned version; see Assumptions).
- **Large script / many hosts**: a large script or a simultaneous fleet-wide assignment → delivery and recording still complete without loss of records.
- **Name/version collisions**: two operators save under the same name, or a version identifier is reused → the system keeps versions distinct and never overwrites a fingerprinted version in place.
- **Secrets in scripts**: an operator pastes a credential into a script → the content is handled per the project's secrets posture (see Assumptions) and never exposed in logs or history beyond what the operator stored.

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: Operators MUST be able to create a named bash script, save its contents, and update it, through the operator-facing interface.
- **FR-002**: The system MUST assign every saved change an immutable version with a recorded integrity fingerprint; a fingerprinted version MUST never be altered in place (changes create a new version).
- **FR-003**: The system MUST retain prior versions of a script and make each retrievable by its version identifier.
- **FR-004**: A script version MUST be a draft until explicitly published; only published, non-withdrawn versions MUST be eligible for delivery to hosts.
- **FR-005**: Operators MUST be able to withdraw a published version so that hosts stop obtaining it, while preserving the execution records of hosts that already ran it.
- **FR-006**: Operators MUST be able to assign a script to a specific host or to a group of hosts, choosing either a pinned version or "the current published version."
- **FR-007**: An installed host MUST be able to obtain an assigned script over the existing boot-HTTP delivery channel, identified by script name and version.
- **FR-008**: The host MUST verify the obtained script against its recorded fingerprint before running it, and MUST refuse to run it on mismatch.
- **FR-009**: The system MUST only deliver a script to a host that is authorized for it (assigned, published, not withdrawn); all other requests MUST be denied and recorded.
- **FR-010**: Resolution of "the current published version" MUST be fixed at the moment the host resolves it, so a later publish does not change an in-flight run; the executed version MUST be the one that was verified.
- **FR-011**: The host MUST run the verified script and capture at least its exit status and start/finish times.
- **FR-012**: The host MUST report the execution result back to Universe, and the system MUST record: host identity, script name, version, start time, finish time, and exit status (success/failure code).
- **FR-013**: The system MUST represent a run that has not reported a result within an expected window as still-running or timed-out, never as succeeded.
- **FR-014**: By default a given script version MUST run at most once per host per assignment (idempotent delivery); re-running requires a new or explicitly re-issued assignment.
- **FR-015**: Operators MUST be able to review execution history filtered by host and by script, including failures with their exit status.
- **FR-016**: The system MUST record every integrity failure and every denied/unauthorized script request with enough context to diagnose it.
- **FR-017**: The system MUST validate operator input (script name, contents size, version/target selection) and reject invalid input with a clear message, without partially saving.
- **FR-018**: A failed or interrupted delivery or run MUST be safely repeatable: retrying MUST NOT leave a duplicate or partial execution record and MUST NOT run the script twice for the same assignment.

### Key Entities *(include if feature involves data)*

- **Script**: A named, operator-owned bash script. Has a name, description/metadata, an owner, and a current published version pointer. Groups one or more versions.
- **Script Version**: An immutable snapshot of a script's contents. Has a version identifier, the contents, an integrity fingerprint, a state (draft / published / withdrawn), who created it, and when.
- **Assignment / Target**: A link that makes a script (pinned version or "current") eligible for a host or a group of hosts, with the re-run rule. Groups may be an existing host grouping reused from the provisioning model.
- **Execution Record**: One attempt by one host to run one script version. Has host identity, script name, version, start time, finish time, outcome (succeeded / failed-with-status / timed-out / integrity-failed / denied), and a reference to any captured output.
- **Host**: An already-installed machine known to Universe that checks in over the boot-HTTP channel, obtains assigned scripts, runs them, and reports results.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: An operator can store a script and have it run on an assigned, checked-in host without logging into the host, in under 5 minutes end to end.
- **SC-002**: 100% of delivered scripts are integrity-verified before running; a host never runs content whose fingerprint does not match the stored version.
- **SC-003**: For every run, the operator can see which host ran which script version, when it started and finished, and whether it succeeded or failed — with no missing or ambiguous outcomes.
- **SC-004**: A script edited during an active rollout never changes what a host that already resolved a version runs; pinned and in-flight runs remain reproducible 100% of the time.
- **SC-005**: A withdrawn bad version reaches zero additional hosts after withdrawal, while all prior execution records remain intact.
- **SC-006**: Re-triggering after a failed delivery or run produces no duplicate executions and no second run for the same assignment (idempotent).
- **SC-007**: Every failed run and every denied or integrity-failed request is visible in the history with enough detail to diagnose it, with zero silent failures.
- **SC-008**: Assigning a script to a group of N hosts results in all N eligible hosts running it on their next check-in, with one execution record each.

## Assumptions

- **Delivery channel**: Reuses the existing boot-HTTP channel and the existing per-host identity/token mechanism used for netboot provisioning; no new inbound service or new authentication scheme is introduced for v1.
- **Trigger model (key decision to confirm)**: v1 is **pull-based and assignment-driven** — an operator assigns a script to a host/group, and the host obtains and runs it on its next regular check-in (consistent with the project's unattended, idempotent, pull-based provisioning model). Operator-initiated *immediate* push and *recurring/scheduled* re-runs (cron-like) are **out of scope for v1** and noted as future extensions. If the intended model is instead "recurring schedule" or "ad-hoc immediate push," that changes scope and should be set before planning.
- **Host-side runner**: Hosts have (or are given at provisioning time) a small agent/mechanism that performs the check-in, verified fetch, run, and report. Installing that mechanism on already-provisioned hosts, and how it is kept current, is assumed to reuse the first-boot/verification machinery rather than being a separate product.
- **Execution privilege**: Scripts run with the privilege the operator intends for fleet management (root/system context) under the host-side runner; sandboxing or per-script privilege dropping is out of scope for v1.
- **Output capture**: The audit minimum is exit status + timestamps (as stated in the request). Capturing and storing script stdout/stderr (truncated, size-bounded) is a reasonable default included as optional; full unbounded log retention is out of scope for v1.
- **Secrets posture**: Scripts are operator-authored content stored by Universe; operators are responsible for not embedding long-lived plaintext secrets. The system does not inject per-run secrets in v1 (consistent with Constitution IV: one-time secrets/rotation are a provisioning concern, not a script-content concern).
- **Script type**: v1 targets bash scripts for Linux hosts installed by Universe; other interpreters/OSes are out of scope.
- **Grouping**: Host groups reuse an existing grouping concept from the machine/provisioning model where one exists; a new grouping primitive is not required for v1 if one is already available.
- **Integrity vs signatures**: v1 requires a content fingerprint (checksum) verified end to end; cryptographic signing of scripts by an operator key is a reasonable future hardening but not required for v1.
- **Dependency**: Requires the existing machine registry, the boot-HTTP server, and the event/audit recording used by provisioning sessions.
