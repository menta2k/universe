-- 005-script-repository: operators store/version/publish bash scripts; hosts
-- fetch assigned, published versions over the boot-HTTP channel, verify them
-- against the stored SHA-256 fingerprint, run them, and report the result.
-- Script bytes live in the artifact store keyed by content hash; these tables
-- hold the metadata, assignments, groups, and the execution audit records.

CREATE TYPE script_version_state   AS ENUM ('draft', 'published', 'withdrawn');
CREATE TYPE assignment_target_kind AS ENUM ('host', 'group');
CREATE TYPE assignment_version_mode AS ENUM ('pinned', 'current');
CREATE TYPE assignment_rerun_rule  AS ENUM ('once_per_version', 'once');
CREATE TYPE script_execution_outcome AS ENUM (
    'running', 'succeeded', 'failed', 'timed_out', 'integrity_failed', 'denied');

-- A named, operator-owned script; groups its versions. current_version is the
-- latest published, non-withdrawn version number (0 = none deliverable).
CREATE TABLE scripts (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name            text NOT NULL UNIQUE CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    description     text NOT NULL DEFAULT '' CHECK (char_length(description) <= 1000),
    owner           uuid REFERENCES operators(id) ON DELETE SET NULL,
    current_version int  NOT NULL DEFAULT 0 CHECK (current_version >= 0),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- An immutable snapshot of a script's contents. version is monotonic per
-- script, starting at 1, never reused. content_hash is the artifact-store key.
CREATE TABLE script_versions (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    script_id     uuid NOT NULL REFERENCES scripts(id) ON DELETE CASCADE,
    version       int  NOT NULL CHECK (version >= 1),
    content_hash  text NOT NULL CHECK (content_hash ~ '^[0-9a-f]{64}$'),
    size_bytes    bigint NOT NULL CHECK (size_bytes > 0),
    state         script_version_state NOT NULL DEFAULT 'draft',
    created_by    uuid REFERENCES operators(id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    published_at  timestamptz,
    withdrawn_at  timestamptz,
    UNIQUE (script_id, version)
);

-- A static named set of machines, targetable by an assignment (R7). Reused
-- across assignments; membership is explicit in v1.
CREATE TABLE host_groups (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name               text NOT NULL UNIQUE CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    member_machine_ids uuid[] NOT NULL DEFAULT '{}',
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);

-- Makes a script eligible for a host or group. pinned_version is set iff the
-- mode is 'pinned'. revoked_at stops future delivery without losing audit.
CREATE TABLE script_assignments (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    script_id      uuid NOT NULL REFERENCES scripts(id) ON DELETE CASCADE,
    target_kind    assignment_target_kind  NOT NULL,
    target_id      uuid NOT NULL,
    version_mode   assignment_version_mode NOT NULL,
    pinned_version int,
    rerun_rule     assignment_rerun_rule NOT NULL DEFAULT 'once_per_version',
    created_by     uuid REFERENCES operators(id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    revoked_at     timestamptz,
    CHECK ((version_mode = 'pinned') = (pinned_version IS NOT NULL))
);

CREATE INDEX script_assignments_target_idx
    ON script_assignments (target_kind, target_id) WHERE revoked_at IS NULL;

-- One attempt by one host to run one resolved version. Unique per
-- (assignment, machine, version) so a run happens at most once and a repeat
-- report reconciles idempotently (FR-014, FR-018). integrity_failed/denied are
-- terminal; succeeded requires exit_status 0; a never-reported run is swept to
-- timed_out (FR-013).
CREATE TABLE script_executions (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    assignment_id  uuid NOT NULL REFERENCES script_assignments(id) ON DELETE CASCADE,
    machine_id     uuid NOT NULL REFERENCES machines(id) ON DELETE CASCADE,
    script_id      uuid NOT NULL REFERENCES scripts(id) ON DELETE CASCADE,
    script_name    text NOT NULL,
    version        int  NOT NULL CHECK (version >= 1),
    content_hash   text NOT NULL CHECK (content_hash ~ '^[0-9a-f]{64}$'),
    outcome        script_execution_outcome NOT NULL DEFAULT 'running',
    exit_status    int,
    output_excerpt text NOT NULL DEFAULT '',
    started_at     timestamptz,
    finished_at    timestamptz,
    reported_at    timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    CHECK (outcome <> 'succeeded' OR exit_status = 0),
    UNIQUE (assignment_id, machine_id, version)
);

CREATE INDEX script_executions_machine_idx ON script_executions (machine_id, created_at DESC);
CREATE INDEX script_executions_script_idx  ON script_executions (script_id, created_at DESC);
CREATE INDEX script_executions_outcome_idx ON script_executions (outcome);
