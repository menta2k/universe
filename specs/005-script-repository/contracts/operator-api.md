# Contract: Operator API (Script Repository)

Operator-facing endpoints on the admin API (`:8080`), authenticated as today.
Shapes are illustrative (JSON); errors use the project's standard envelope.
All inputs validated at the boundary (FR-017); invalid input → 400, no partial
save.

## Scripts

### `POST /api/v1/scripts`
Create a script (first version is a draft).
```json
// request
{ "name": "harden-ssh", "description": "disable root ssh", "content": "#!/bin/bash\n..." }
// response 201
{ "id": "scr_…", "name": "harden-ssh", "current_version": null,
  "versions": [{ "version": 1, "state": "draft", "content_hash": "…" }] }
```
400 if name invalid/duplicate or content empty/oversized.

### `PUT /api/v1/scripts/{id}`
Save an edit → creates a new `draft` version (never mutates an existing version).
```json
{ "content": "#!/bin/bash\n# v2 …" }      // → { "version": 2, "state": "draft" }
```

### `GET /api/v1/scripts` / `GET /api/v1/scripts/{id}`
List scripts / get one with its versions (name, version, state, content_hash,
created_by, timestamps). Content body returned only on explicit version fetch.

### `GET /api/v1/scripts/{id}/versions/{version}`
Return a specific version's metadata + content.

## Version lifecycle

### `POST /api/v1/scripts/{id}/versions/{version}:publish`
`draft → published`; sets Script.current_version pointer. 409 if already
withdrawn.

### `POST /api/v1/scripts/{id}/versions/{version}:withdraw`
`published → withdrawn`; hosts stop obtaining it; prior executions preserved
(FR-005). If it was `current`, the pointer falls back to the prior published
version (or null).

## Assignments

### `POST /api/v1/scripts/{id}/assignments`
```json
{ "target_kind": "host", "target_id": "mac_…",
  "version_mode": "pinned", "pinned_version": 1, "rerun_rule": "once_per_version" }
```
- `version_mode`: `pinned` (requires `pinned_version`, must be published) or
  `current`.
- `target_kind`: `host` or `group`.
201 with the assignment; 400 on invalid target/version/mode combination.

### `GET /api/v1/scripts/{id}/assignments` / `DELETE …/assignments/{aid}`
List / revoke. Revoke stops future delivery; executions remain.

## Executions (audit)

### `GET /api/v1/executions?machine_id=…&script_id=…&outcome=…`
Filterable list (by host, by script, by outcome). Each item: machine, script
name, version, content_hash, started/finished, outcome, exit_status,
output_excerpt?. Supports the "by host" and "by script" views (FR-015) and the
failures/denials filter (FR-016).

### `GET /api/v1/machines/{id}/executions`
Convenience view: all runs on one host, newest first.
