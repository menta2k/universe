-- PostgreSQL cannot remove enum values: artifact_kind keeps 'flatcar_update'
-- and 'compose_sysext', event_phase keeps 'data_wipe_armed' and
-- 'data_wipe_consumed' (unused once 0010 is down). Intentionally a no-op.
SELECT 1;
