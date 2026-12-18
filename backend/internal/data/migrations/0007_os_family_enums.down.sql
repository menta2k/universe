-- PostgreSQL cannot remove enum values; artifact_kind keeps 'flatcar_image' and
-- 'signature', session_state keeps 'verifying' and event_phase keeps
-- 'media_verify'/'verify_report' (unused once 0008 is down).
DROP TYPE IF EXISTS os_family;
