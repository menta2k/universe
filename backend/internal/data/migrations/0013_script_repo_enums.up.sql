-- 005-script-repository: event_phase additions for the script-delivery audit
-- timeline. In their own migration because a value added with
-- ALTER TYPE ... ADD VALUE cannot be used in the same transaction; the
-- application records these phases at runtime (0014 and the app use the new
-- tables, not these values, so no in-transaction use occurs here).
ALTER TYPE event_phase ADD VALUE IF NOT EXISTS 'script_served';
ALTER TYPE event_phase ADD VALUE IF NOT EXISTS 'script_result';
