-- Phase 1 agent platformization (SQLite): additive columns + content-addressed snapshot table + idempotent backfill.

-- 1. IM channel interaction controls (L4)
ALTER TABLE im_channels ADD COLUMN allow_dm INTEGER;
ALTER TABLE im_channels ADD COLUMN dm_blocked_message TEXT NOT NULL DEFAULT '';
ALTER TABLE im_channels ADD COLUMN auto_ingest_files INTEGER;
ALTER TABLE im_channels ADD COLUMN blocked_slash_commands TEXT;
ALTER TABLE im_channels ADD COLUMN blocked_command_reply TEXT NOT NULL DEFAULT '';

-- 2. Answer feedback conflict-report verdict & config snapshot traceability (§3.8)
ALTER TABLE answer_feedback ADD COLUMN review_verdict TEXT NOT NULL DEFAULT '';
ALTER TABLE answer_feedback ADD COLUMN verdict_note TEXT NOT NULL DEFAULT '';
ALTER TABLE answer_feedback ADD COLUMN verdict_by TEXT NOT NULL DEFAULT '';
ALTER TABLE answer_feedback ADD COLUMN verdict_at DATETIME;
ALTER TABLE answer_feedback ADD COLUMN config_sha256 TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_answer_feedback_ops_conflict_stats
    ON answer_feedback (tenant_id, source, agent_id, review_verdict, created_at DESC);

-- 3. Content-addressed effective configuration snapshots (§5.1)
CREATE TABLE IF NOT EXISTS effective_config_snapshots (
    config_sha256 TEXT PRIMARY KEY,
    prompt_sha256 TEXT NOT NULL DEFAULT '',
    agent_id TEXT NOT NULL DEFAULT '',
    tenant_id INTEGER NOT NULL DEFAULT 0,
    snapshot_json TEXT NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_effective_config_snapshots_tenant_agent
    ON effective_config_snapshots (tenant_id, agent_id, created_at DESC);

-- 4a. Backfill remote_debug agents with empty access_level -> read_only (never overwrite explicit non-empty values).
UPDATE custom_agents
SET config = json_set(config, '$.access_level', 'read_only')
WHERE deleted_at IS NULL
  AND LOWER(TRIM(COALESCE(json_extract(config, '$.ops_mode'), ''))) = 'remote_debug'
  AND TRIM(COALESCE(json_extract(config, '$.access_level'), '')) = '';

-- 4b. Backfill ops-tool-enabled agents' agent_mode -> smart-reasoning.
UPDATE custom_agents
SET config = json_set(config, '$.agent_mode', 'smart-reasoning')
WHERE deleted_at IS NULL
  AND (
    LOWER(TRIM(COALESCE(json_extract(config, '$.ops_mode'), ''))) = 'remote_debug'
    OR json_extract(config, '$.ops_policy.enable_readonly_ssh') = 1
    OR json_extract(config, '$.ops_policy.enable_kb_conflict_report') = 1
  )
  AND TRIM(COALESCE(json_extract(config, '$.agent_mode'), '')) != 'smart-reasoning';

-- 4c. Backfill WeCom channels' session_mode user -> group when agent's resolved GroupSharedSession is true (D4).
UPDATE im_channels
SET session_mode = 'group'
WHERE deleted_at IS NULL
  AND LOWER(platform) = 'wecom'
  AND session_mode = 'user'
  AND EXISTS (
    SELECT 1 FROM custom_agents a
    WHERE a.id = im_channels.agent_id
      AND a.tenant_id = im_channels.tenant_id
      AND a.deleted_at IS NULL
      AND LOWER(TRIM(COALESCE(json_extract(a.config, '$.ops_mode'), ''))) IN ('qa_only', 'remote_debug', 'custom')
      AND COALESCE(json_extract(a.config, '$.ops_policy.group_shared_session'), 1) = 1
  );

-- 4d. Backfill allow_dm, dm_blocked_message, auto_ingest_files, blocked_slash_commands for ops-enabled agents.
UPDATE im_channels
SET allow_dm = COALESCE(
      allow_dm,
      CASE
        WHEN (
          SELECT COALESCE(
            json_extract(a.config, '$.ops_policy.block_im_dm'),
            CASE WHEN LOWER(TRIM(COALESCE(json_extract(a.config, '$.ops_mode'), ''))) = 'remote_debug' THEN 1 ELSE 0 END
          )
          FROM custom_agents a
          WHERE a.id = im_channels.agent_id AND a.tenant_id = im_channels.tenant_id AND a.deleted_at IS NULL
        ) = 1 THEN 0 ELSE 1
      END
    ),
    dm_blocked_message = CASE
      WHEN TRIM(dm_blocked_message) = '' THEN COALESCE(
        (SELECT TRIM(COALESCE(json_extract(a.config, '$.ops_policy.dm_blocked_message'), ''))
         FROM custom_agents a
         WHERE a.id = im_channels.agent_id AND a.tenant_id = im_channels.tenant_id AND a.deleted_at IS NULL),
        ''
      )
      ELSE dm_blocked_message
    END,
    auto_ingest_files = COALESCE(
      auto_ingest_files,
      CASE
        WHEN (
          SELECT COALESCE(
            json_extract(a.config, '$.ops_policy.block_direct_kb_write'),
            CASE WHEN LOWER(TRIM(COALESCE(json_extract(a.config, '$.ops_mode'), ''))) = 'remote_debug' THEN 1 ELSE 0 END
          )
          FROM custom_agents a
          WHERE a.id = im_channels.agent_id AND a.tenant_id = im_channels.tenant_id AND a.deleted_at IS NULL
        ) = 1 THEN 0 ELSE 1
      END
    ),
    blocked_slash_commands = COALESCE(
      blocked_slash_commands,
      CASE
        WHEN (
          SELECT COALESCE(
            json_extract(a.config, '$.ops_policy.block_direct_kb_write'),
            CASE WHEN LOWER(TRIM(COALESCE(json_extract(a.config, '$.ops_mode'), ''))) = 'remote_debug' THEN 1 ELSE 0 END
          )
          FROM custom_agents a
          WHERE a.id = im_channels.agent_id AND a.tenant_id = im_channels.tenant_id AND a.deleted_at IS NULL
        ) = 1 THEN '["/correct","/archive","/save"]' ELSE '[]'
      END
    )
WHERE deleted_at IS NULL
  AND EXISTS (
    SELECT 1 FROM custom_agents a
    WHERE a.id = im_channels.agent_id
      AND a.tenant_id = im_channels.tenant_id
      AND a.deleted_at IS NULL
      AND LOWER(TRIM(COALESCE(json_extract(a.config, '$.ops_mode'), ''))) IN ('qa_only', 'remote_debug', 'custom')
  );
