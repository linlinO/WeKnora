DROP INDEX IF EXISTS idx_effective_config_snapshots_tenant_agent;
DROP TABLE IF EXISTS effective_config_snapshots;

DROP INDEX IF EXISTS idx_answer_feedback_ops_conflict_stats;
ALTER TABLE answer_feedback
    DROP COLUMN IF EXISTS config_sha256,
    DROP COLUMN IF EXISTS verdict_at,
    DROP COLUMN IF EXISTS verdict_by,
    DROP COLUMN IF EXISTS verdict_note,
    DROP COLUMN IF EXISTS review_verdict;

ALTER TABLE im_channels
    DROP COLUMN IF EXISTS blocked_command_reply,
    DROP COLUMN IF EXISTS blocked_slash_commands,
    DROP COLUMN IF EXISTS auto_ingest_files,
    DROP COLUMN IF EXISTS dm_blocked_message,
    DROP COLUMN IF EXISTS allow_dm;
