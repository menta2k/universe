-- 002-flatcar: enum additions. Kept in their own migration because a value
-- added with ALTER TYPE ... ADD VALUE cannot be used in the same transaction
-- (0008 uses them in CHECK constraints and backfills).
CREATE TYPE os_family AS ENUM ('ubuntu', 'flatcar');
ALTER TYPE artifact_kind ADD VALUE IF NOT EXISTS 'flatcar_image';
ALTER TYPE artifact_kind ADD VALUE IF NOT EXISTS 'signature';
ALTER TYPE session_state ADD VALUE IF NOT EXISTS 'verifying';
ALTER TYPE event_phase ADD VALUE IF NOT EXISTS 'media_verify';
ALTER TYPE event_phase ADD VALUE IF NOT EXISTS 'verify_report';
