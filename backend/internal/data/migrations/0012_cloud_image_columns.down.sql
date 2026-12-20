-- Refuse to drop cloud image data silently.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM profiles WHERE os_family = 'ubuntu_cloud')
       OR EXISTS (SELECT 1 FROM boot_artifacts WHERE os_family = 'ubuntu_cloud') THEN
        RAISE EXCEPTION 'cannot migrate down: Ubuntu cloud image profiles or files exist; delete them first';
    END IF;
END $$;

DROP TABLE cloud_images;
ALTER TABLE provisioning_sessions
    DROP COLUMN image_version,
    DROP COLUMN support_id,
    DROP COLUMN live_version;
ALTER TABLE boot_artifacts DROP CONSTRAINT boot_artifacts_cloud_check;
ALTER TABLE profiles
    DROP CONSTRAINT profiles_cloud_fields_check,
    DROP CONSTRAINT profiles_cloud_release_check,
    DROP CONSTRAINT profiles_flatcar_fields_check,
    DROP CONSTRAINT profiles_flatcar_ssh_key_check,
    DROP CONSTRAINT profiles_lifecycle_fields_check,
    DROP COLUMN cloud_image_version,
    DROP COLUMN data_mount,
    DROP COLUMN guest_agent,
    ADD CONSTRAINT profiles_flatcar_fields_check
        CHECK (os_family = 'flatcar' OR (install_disk = '' AND butane_extra = ''
               AND flatcar_version = '' AND cardinality(firewall_allow) = 0)),
    ADD CONSTRAINT profiles_flatcar_ssh_key_check
        CHECK (os_family <> 'flatcar' OR cardinality(ssh_authorized_keys) >= 1),
    ADD CONSTRAINT profiles_lifecycle_fields_check
        CHECK (os_family = 'flatcar' OR (update_source = '' AND update_group = ''
               AND reboot_strategy = 'reboot' AND window_start = '' AND window_length = ''
               AND NOT data_disk_enabled AND data_fs = 'ext4' AND compose_version = ''
               AND cardinality(compose_stacks) = 0));
