-- 002-flatcar: OS family + generic release on profiles and boot artifacts,
-- Flatcar profile fields, and session timestamps for install/verify timeouts.

-- Profiles ----------------------------------------------------------------
ALTER TABLE profiles
    ADD COLUMN os_family       os_family NOT NULL DEFAULT 'ubuntu',
    ADD COLUMN release         text,
    ADD COLUMN flatcar_version text   NOT NULL DEFAULT '',
    ADD COLUMN install_disk    text   NOT NULL DEFAULT '',
    ADD COLUMN firewall_allow  text[] NOT NULL DEFAULT '{}',
    ADD COLUMN butane_extra    text   NOT NULL DEFAULT '';

UPDATE profiles SET release = ubuntu_release::text;
ALTER TABLE profiles ALTER COLUMN release SET NOT NULL;
ALTER TABLE profiles DROP COLUMN ubuntu_release;

ALTER TABLE profiles
    ADD CONSTRAINT profiles_ubuntu_release_check
        CHECK (os_family <> 'ubuntu' OR release IN ('jammy', 'noble')),
    ADD CONSTRAINT profiles_flatcar_release_check
        CHECK (os_family <> 'flatcar' OR release IN ('stable', 'beta', 'alpha')),
    ADD CONSTRAINT profiles_flatcar_fields_check
        CHECK (os_family = 'flatcar' OR (install_disk = '' AND butane_extra = ''
               AND flatcar_version = '' AND cardinality(firewall_allow) = 0)),
    ADD CONSTRAINT profiles_flatcar_version_check
        CHECK (flatcar_version = '' OR flatcar_version ~ '^[0-9]+\.[0-9]+\.[0-9]+$'),
    ADD CONSTRAINT profiles_flatcar_ssh_key_check
        CHECK (os_family <> 'flatcar' OR cardinality(ssh_authorized_keys) >= 1);

-- Boot artifacts ----------------------------------------------------------
-- Flatcar files are stored as "flatcar-<version>-<upstream name>" so the
-- existing filename uniqueness and flat on-disk layout still hold.
ALTER TABLE boot_artifacts
    ADD COLUMN os_family os_family,
    ADD COLUMN release   text,
    ADD COLUMN version   text NOT NULL DEFAULT '';

UPDATE boot_artifacts
   SET os_family = 'ubuntu', release = ubuntu_release::text
 WHERE ubuntu_release IS NOT NULL;

ALTER TABLE boot_artifacts DROP CONSTRAINT IF EXISTS boot_artifacts_check;
ALTER TABLE boot_artifacts DROP COLUMN ubuntu_release;
ALTER TABLE boot_artifacts
    ADD CONSTRAINT boot_artifacts_release_check
        CHECK (kind NOT IN ('kernel', 'initrd', 'flatcar_image', 'signature') OR release IS NOT NULL),
    ADD CONSTRAINT boot_artifacts_flatcar_version_check
        CHECK (os_family IS DISTINCT FROM 'flatcar' OR version ~ '^[0-9]+\.[0-9]+\.[0-9]+$');

CREATE INDEX boot_artifacts_version_idx ON boot_artifacts (version) WHERE version <> '';

-- Sessions ----------------------------------------------------------------
ALTER TABLE provisioning_sessions
    ADD COLUMN install_started_at timestamptz,
    ADD COLUMN verifying_since    timestamptz;

-- A verifying session still owns its machine: at most one open (active or
-- verifying) session per machine.
DROP INDEX one_active_session_per_machine;
CREATE UNIQUE INDEX one_active_session_per_machine
    ON provisioning_sessions (machine_id) WHERE state IN ('active', 'verifying');
