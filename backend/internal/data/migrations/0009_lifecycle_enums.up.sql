-- 003-flatcar-lifecycle: enum additions, in their own migration because a
-- value added with ALTER TYPE ... ADD VALUE cannot be used in the same
-- transaction (0010 and the application use them).
ALTER TYPE artifact_kind ADD VALUE IF NOT EXISTS 'flatcar_update';
ALTER TYPE artifact_kind ADD VALUE IF NOT EXISTS 'compose_sysext';
ALTER TYPE event_phase ADD VALUE IF NOT EXISTS 'data_wipe_armed';
ALTER TYPE event_phase ADD VALUE IF NOT EXISTS 'data_wipe_consumed';
