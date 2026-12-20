-- 004-ubuntu-cloud-image: profile fields of the Ubuntu minimal cloud image,
-- the files a session was started with, and the state of each image.

ALTER TABLE profiles
    ADD COLUMN cloud_image_version text    NOT NULL DEFAULT ''
        CHECK (cloud_image_version = '' OR cloud_image_version ~ '^[0-9]{8}(\.[0-9]+)?$'),
    ADD COLUMN data_mount          text    NOT NULL DEFAULT ''
        CHECK (data_mount = '' OR data_disk_enabled),
    ADD COLUMN guest_agent         boolean NOT NULL DEFAULT false;

-- The checks of 0008 and 0010 name the families they admit: rewrite them.
ALTER TABLE profiles
    DROP CONSTRAINT profiles_flatcar_fields_check,
    DROP CONSTRAINT profiles_flatcar_ssh_key_check,
    DROP CONSTRAINT profiles_lifecycle_fields_check,
    ADD CONSTRAINT profiles_flatcar_fields_check
        CHECK (os_family = 'flatcar' OR (butane_extra = '' AND flatcar_version = ''
               AND (os_family = 'ubuntu_cloud'
                    OR (install_disk = '' AND cardinality(firewall_allow) = 0)))),
    ADD CONSTRAINT profiles_flatcar_ssh_key_check
        CHECK (os_family NOT IN ('flatcar', 'ubuntu_cloud') OR cardinality(ssh_authorized_keys) >= 1),
    ADD CONSTRAINT profiles_lifecycle_fields_check
        CHECK (os_family = 'flatcar' OR (update_source = '' AND update_group = ''
               AND reboot_strategy = 'reboot' AND window_start = '' AND window_length = ''
               AND data_fs = 'ext4' AND compose_version = '' AND cardinality(compose_stacks) = 0
               AND (os_family = 'ubuntu_cloud' OR NOT data_disk_enabled))),
    ADD CONSTRAINT profiles_cloud_release_check
        CHECK (os_family <> 'ubuntu_cloud' OR release = 'noble'),
    ADD CONSTRAINT profiles_cloud_fields_check
        CHECK (os_family = 'ubuntu_cloud'
               OR (cloud_image_version = '' AND data_mount = '' AND NOT guest_agent));

ALTER TABLE boot_artifacts
    ADD CONSTRAINT boot_artifacts_cloud_check
        CHECK ((kind IN ('cloud_image', 'support_packages')) = (os_family IS NOT DISTINCT FROM 'ubuntu_cloud')
               AND (kind NOT IN ('cloud_image', 'support_packages')
                    OR (release IS NOT NULL AND version <> '')));

-- Fixed when the boot script is served; they keep the files of an open
-- session from being deleted.
ALTER TABLE provisioning_sessions
    ADD COLUMN image_version text NOT NULL DEFAULT '',
    ADD COLUMN support_id    text NOT NULL DEFAULT '',
    ADD COLUMN live_version  text NOT NULL DEFAULT '';

CREATE TABLE cloud_images (
    release       text        NOT NULL CHECK (release = 'noble'),
    version       text        NOT NULL CHECK (version ~ '^[0-9]{8}(\.[0-9]+)?$'),
    state         text        NOT NULL
        CHECK (state IN ('downloading', 'verifying', 'preparing', 'ready', 'failed')),
    error         text        NOT NULL DEFAULT '',
    source        text        NOT NULL CHECK (source IN ('fetched', 'uploaded')),
    source_sha256 text        NOT NULL DEFAULT ''
        CHECK (source_sha256 = '' OR source_sha256 ~ '^[0-9a-f]{64}$'),
    disk_bytes    bigint      NOT NULL DEFAULT 0 CHECK (disk_bytes >= 0),
    triggered_by  text        NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (release, version)
);
