-- 003-flatcar-lifecycle: updates and maintenance windows, the data disk and
-- Docker Compose on Flatcar profiles; per-machine data disk, window override
-- and one-shot wipe flag; the per-session wipe request; media pins.

-- update_source '' is the default, resolved at render time (internal when an
-- update server is configured, else disabled): it is never stored resolved.
ALTER TABLE profiles
    ADD COLUMN update_source     text    NOT NULL DEFAULT ''
        CHECK (update_source IN ('', 'internal', 'public', 'disabled')),
    ADD COLUMN update_group      text    NOT NULL DEFAULT '',
    ADD COLUMN reboot_strategy   text    NOT NULL DEFAULT 'reboot'
        CHECK (reboot_strategy IN ('reboot', 'off')),
    ADD COLUMN window_start      text    NOT NULL DEFAULT '',
    ADD COLUMN window_length     text    NOT NULL DEFAULT '',
    ADD COLUMN data_disk_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN data_fs           text    NOT NULL DEFAULT 'ext4'
        CHECK (data_fs IN ('ext4', 'xfs')),
    ADD COLUMN compose_version   text    NOT NULL DEFAULT ''
        CHECK (compose_version = '' OR compose_version ~ '^[0-9]+\.[0-9]+\.[0-9]+$'),
    ADD COLUMN compose_stacks    text[]  NOT NULL DEFAULT '{}';

ALTER TABLE profiles
    ADD CONSTRAINT profiles_lifecycle_fields_check
        CHECK (os_family = 'flatcar' OR (update_source = '' AND update_group = ''
               AND reboot_strategy = 'reboot' AND window_start = '' AND window_length = ''
               AND NOT data_disk_enabled AND data_fs = 'ext4' AND compose_version = ''
               AND cardinality(compose_stacks) = 0)),
    ADD CONSTRAINT profiles_window_pair_check
        CHECK ((window_start = '') = (window_length = '')),
    ADD CONSTRAINT profiles_compose_stacks_check
        CHECK (cardinality(compose_stacks) = 0 OR compose_version <> ''),
    ADD CONSTRAINT profiles_compose_stacks_max_check
        CHECK (cardinality(compose_stacks) <= 32);

ALTER TABLE machines
    ADD COLUMN data_disk              text    NOT NULL DEFAULT ''
        CHECK (data_disk = '' OR data_disk ~ '^/dev/disk/by-id/[A-Za-z0-9._:+@-]+$'),
    ADD COLUMN window_start_override  text    NOT NULL DEFAULT '',
    ADD COLUMN wipe_data_next_install boolean NOT NULL DEFAULT false;

ALTER TABLE machines
    ADD CONSTRAINT machines_wipe_needs_disk_check
        CHECK (NOT wipe_data_next_install OR data_disk <> '');

ALTER TABLE provisioning_sessions
    ADD COLUMN data_wipe_requested boolean NOT NULL DEFAULT false;

-- Trust-on-first-use SHA-256 for unsigned upstream files.
CREATE TABLE media_pins (
    kind      artifact_kind NOT NULL CHECK (kind IN ('flatcar_update', 'compose_sysext')),
    version   text          NOT NULL CHECK (version ~ '^[0-9]+\.[0-9]+\.[0-9]+$'),
    sha256    text          NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    source    text          NOT NULL CHECK (source IN ('fetched', 'uploaded')),
    pinned_by text          NOT NULL DEFAULT '',
    pinned_at timestamptz   NOT NULL DEFAULT now(),
    PRIMARY KEY (kind, version)
);
