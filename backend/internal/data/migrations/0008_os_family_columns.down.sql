-- Refuse to drop Flatcar data silently.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM profiles WHERE os_family = 'flatcar')
       OR EXISTS (SELECT 1 FROM boot_artifacts WHERE os_family = 'flatcar')
       OR EXISTS (SELECT 1 FROM provisioning_sessions WHERE state = 'verifying') THEN
        RAISE EXCEPTION 'cannot migrate down: Flatcar profiles, artifacts or verifying sessions exist';
    END IF;
END $$;

DROP INDEX one_active_session_per_machine;
CREATE UNIQUE INDEX one_active_session_per_machine
    ON provisioning_sessions (machine_id) WHERE state = 'active';

ALTER TABLE provisioning_sessions
    DROP COLUMN install_started_at,
    DROP COLUMN verifying_since;

DROP INDEX IF EXISTS boot_artifacts_version_idx;
ALTER TABLE boot_artifacts
    DROP CONSTRAINT boot_artifacts_release_check,
    DROP CONSTRAINT boot_artifacts_flatcar_version_check,
    ADD COLUMN ubuntu_release ubuntu_release;
UPDATE boot_artifacts SET ubuntu_release = release::ubuntu_release WHERE os_family = 'ubuntu';
ALTER TABLE boot_artifacts
    DROP COLUMN os_family,
    DROP COLUMN release,
    DROP COLUMN version,
    ADD CONSTRAINT boot_artifacts_check CHECK (kind NOT IN ('kernel', 'initrd') OR ubuntu_release IS NOT NULL);

ALTER TABLE profiles
    DROP CONSTRAINT profiles_ubuntu_release_check,
    DROP CONSTRAINT profiles_flatcar_release_check,
    DROP CONSTRAINT profiles_flatcar_fields_check,
    DROP CONSTRAINT profiles_flatcar_version_check,
    DROP CONSTRAINT profiles_flatcar_ssh_key_check,
    ADD COLUMN ubuntu_release ubuntu_release;
UPDATE profiles SET ubuntu_release = release::ubuntu_release;
ALTER TABLE profiles
    ALTER COLUMN ubuntu_release SET NOT NULL,
    DROP COLUMN os_family,
    DROP COLUMN release,
    DROP COLUMN flatcar_version,
    DROP COLUMN install_disk,
    DROP COLUMN firewall_allow,
    DROP COLUMN butane_extra;
