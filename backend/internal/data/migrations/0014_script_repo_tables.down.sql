-- Refuse to drop script data silently.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM scripts) THEN
        RAISE EXCEPTION 'cannot migrate down: scripts exist; delete them first';
    END IF;
END $$;

DROP TABLE IF EXISTS script_executions;
DROP TABLE IF EXISTS script_assignments;
DROP TABLE IF EXISTS host_groups;
DROP TABLE IF EXISTS script_versions;
DROP TABLE IF EXISTS scripts;

DROP TYPE IF EXISTS script_execution_outcome;
DROP TYPE IF EXISTS assignment_rerun_rule;
DROP TYPE IF EXISTS assignment_version_mode;
DROP TYPE IF EXISTS assignment_target_kind;
DROP TYPE IF EXISTS script_version_state;
