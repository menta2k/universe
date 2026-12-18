DROP TABLE IF EXISTS media_pins;
ALTER TABLE provisioning_sessions DROP COLUMN IF EXISTS data_wipe_requested;
ALTER TABLE machines
    DROP CONSTRAINT IF EXISTS machines_wipe_needs_disk_check,
    DROP COLUMN IF EXISTS data_disk,
    DROP COLUMN IF EXISTS window_start_override,
    DROP COLUMN IF EXISTS wipe_data_next_install;
ALTER TABLE profiles
    DROP CONSTRAINT IF EXISTS profiles_lifecycle_fields_check,
    DROP CONSTRAINT IF EXISTS profiles_window_pair_check,
    DROP CONSTRAINT IF EXISTS profiles_compose_stacks_check,
    DROP CONSTRAINT IF EXISTS profiles_compose_stacks_max_check,
    DROP COLUMN IF EXISTS update_source,
    DROP COLUMN IF EXISTS update_group,
    DROP COLUMN IF EXISTS reboot_strategy,
    DROP COLUMN IF EXISTS window_start,
    DROP COLUMN IF EXISTS window_length,
    DROP COLUMN IF EXISTS data_disk_enabled,
    DROP COLUMN IF EXISTS data_fs,
    DROP COLUMN IF EXISTS compose_version,
    DROP COLUMN IF EXISTS compose_stacks;
