# Script repository

Universe can act as a versioned, integrity-verified bash-script repository.
Operators store and publish scripts and assign them to a host or a group;
installed hosts pull their assigned scripts over the existing boot-HTTP channel,
verify each against its stored SHA-256 before running, run it, and report the
result. Every run is auditable: which host ran which script version, when, and
how it ended.

This is a pull/assignment model: hosts fetch on a timer. There is no push and no
recurring schedule in v1 — an assignment runs once per version on a host (or
once ever, depending on its rerun rule).

## Enabling the feature

The feature is off by default (secure by default). Enable it in the netbootd
config under `boot_files`:

```yaml
boot_files:
  script_repo:
    enabled: true
    max_script_bytes: 1048576   # reject larger scripts (default 1 MiB)
    execution_timeout: "30m"    # a fetched-but-unreported run is swept to timed_out
    token_ttl: "720h"           # host script-token lifetime; refreshed on each check-in
    run_interval: "10m"         # how often the staged runner polls
```

On the Proxmox installer, pass `SCRIPT_REPO=1` to
[`deploy/proxmox/install-guest.sh`](../deploy/proxmox/install-guest.sh); it
writes the block above.

When enabled, netbootd serves the operator API under `/api/v1/scripts` (admin,
session-cookie auth) and the host delivery routes under `/boot/scripts/{token}`
(machine channel, per-host script token).

## Storing, versioning, publishing

Every save creates a new immutable version; existing versions are never mutated.
A version is `draft` until published, then `published`, then optionally
`withdrawn` (terminal). Only a `published` version is ever delivered. The
script's **current** version is the latest published, non-withdrawn one.

```bash
# Create a script (its contents become version 1, a draft).
curl -sb cookies "$API/api/v1/scripts" -H 'Content-Type: application/json' \
  -d '{"name":"harden-ssh","description":"tighten sshd","content":"#!/bin/bash\n..."}'

# Save an edit as a new draft version.
curl -sb cookies -X PUT "$API/api/v1/scripts/$ID" -H 'Content-Type: application/json' \
  -d '{"content":"#!/bin/bash\n# v2\n..."}'

# Publish a draft (advances the current pointer); withdraw a published version.
curl -sb cookies -X POST "$API/api/v1/scripts/$ID/versions/1/publish"
curl -sb cookies -X POST "$API/api/v1/scripts/$ID/versions/1/withdraw"

# List scripts, or fetch one with its versions and current pointer.
curl -sb cookies "$API/api/v1/scripts"
curl -sb cookies "$API/api/v1/scripts/$ID"
```

Script names are slugs: lowercase letters, digits and dashes, 1–63 characters.

## Assigning

An assignment makes a script eligible for a target. The target is a **host** (a
machine id) or a **group** (see below). The version mode is **pinned** (a fixed,
published version) or **current** (always the latest published). A pinned
assignment requires the version to be published at assign time.

```bash
# Pin version 1 to one host.
curl -sb cookies "$API/api/v1/scripts/$ID/assignments" -H 'Content-Type: application/json' \
  -d '{"target_kind":"host","target_id":"'$MACHINE_ID'","version_mode":"pinned","pinned_version":1}'

# Follow "current" for a whole group.
curl -sb cookies "$API/api/v1/scripts/$ID/assignments" -H 'Content-Type: application/json' \
  -d '{"target_kind":"group","target_id":"'$GROUP_ID'","version_mode":"current"}'

# List or revoke assignments.
curl -sb cookies "$API/api/v1/scripts/$ID/assignments"
curl -sb cookies -X DELETE "$API/api/v1/scripts/$ID/assignments/$ASSIGNMENT_ID"
```

Revoking stops new delivery; prior execution records are kept.

### Host groups

A group is a static, named set of machines. Group membership is resolved at each
host check-in, so adding a machine to a group makes it pick up the group's
assignments on its next poll.

```bash
curl -sb cookies "$API/api/v1/host-groups" -H 'Content-Type: application/json' \
  -d '{"name":"webservers","members":["'$M1'","'$M2'"]}'
curl -sb cookies "$API/api/v1/host-groups"
curl -sb cookies -X PUT "$API/api/v1/host-groups/$GROUP_ID/members" \
  -H 'Content-Type: application/json' -d '{"members":["'$M1'","'$M2'","'$M3'"]}'
```

## Reading the audit

Every fetch marks a run in flight; every report finalizes it. A run that is
fetched but never reported within `execution_timeout` is swept to `timed_out`.
Outcomes: `running`, `succeeded` (exit 0 only), `failed`, `timed_out`,
`integrity_failed` (bytes did not match the pinned hash — the host refused to
run them), `denied` (the host was not authorized, or the version was not
deliverable).

```bash
# All runs of one script, or filtered by host / outcome.
curl -sb cookies "$API/api/v1/executions?script_id=$ID"
curl -sb cookies "$API/api/v1/executions?outcome=failed"
curl -sb cookies "$API/api/v1/machines/$MACHINE_ID/executions"
```

Recording is idempotent: a terminal row is never overwritten, so a late or
duplicate report never changes a finished run, and an integrity failure or
timeout stays terminal.

## Integrity and the host runner

The server pins each pending item's content hash. The host runner fetches the
bytes, recomputes the SHA-256, and **refuses to run on any mismatch**, reporting
`integrity_failed`. The runner keeps a per-(assignment, version) done-marker so
a finished item is never re-run after a crash mid-cycle.

> **Trust boundary.** Delivered scripts run as **root** on the host (via the
> systemd service). The safeguards are: only authenticated operators can publish;
> the host authorizes every fetch/report against a live assignment for its own
> token; and the host verifies each script against the server-pinned SHA-256 and
> refuses to run on mismatch. Treat publishing as equivalent to root access on
> every targeted host, and keep the per-host token file (mode 0600) secret.

The runner is rendered server-side (`internal/netboot/scriptrun`) as four files
staged on the installed host: the runner script, an env file holding the host's
long-lived script token (mode 0600), and a systemd service + timer that polls on
an interval.

**Ubuntu cloud-image** and **Flatcar** provisioning stage the runner
automatically: when the feature is enabled, the install flow mints a per-host
`script` token (lifetime `token_ttl`), writes the four files into the installed
system, and enables the timer. The token identifies only the machine and is
refreshed on every check-in (a sliding window), so a host that keeps polling
keeps its token; a host offline longer than `token_ttl` loses it and must be
re-provisioned. The runner reaches the boot server at the same
production-reachable base first-boot verification uses. (Flatcar stages the
runner's service and timer as Ignition systemd units; cloud-image copies them in
via its install script — the result is the same.)

> **Other OS families.** The legacy Ubuntu autoinstall path does not yet stage
> the runner at provision; for it, stage out of band (the
> `scriptrun.RenderStaging` / `Staging.CloudInitWriteFiles` helpers emit the
> files + enable commands for a provision path to inject). Validate the
> cloud-image and Flatcar paths on a real host (Proxmox) as part of the release.

## See also

- Spec and design: [`specs/005-script-repository/`](../specs/005-script-repository/)
- Day-2 operations: [`docs/operations.md`](operations.md)
