-- Phase 1 agent platformization: additive columns + content-addressed config snapshot table + idempotent backfill.

-- 1. IM channel interaction controls (L4)
ALTER TABLE im_channels
    ADD COLUMN IF NOT EXISTS allow_dm BOOLEAN,
    ADD COLUMN IF NOT EXISTS dm_blocked_message TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS auto_ingest_files BOOLEAN,
    ADD COLUMN IF NOT EXISTS blocked_slash_commands JSONB,
    ADD COLUMN IF NOT EXISTS blocked_command_reply TEXT NOT NULL DEFAULT '';

COMMENT ON COLUMN im_channels.knowledge_base_id IS '渠道文件写入目标知识库（IM 收到文件时的自动入库目标；不决定问答检索范围，也不再作为冲突上报目标）';
COMMENT ON COLUMN im_channels.allow_dm IS '是否允许私聊；NULL 表示兼容回退所绑定智能体的旧 OpsPolicy';
COMMENT ON COLUMN im_channels.auto_ingest_files IS '是否自动将 IM 文件入库到渠道文件写入目标知识库；NULL 表示兼容回退所绑定智能体的旧 OpsPolicy';
COMMENT ON COLUMN im_channels.blocked_slash_commands IS '渠道禁用的斜杠命令 JSON 数组；NULL 表示兼容回退所绑定智能体的旧 OpsPolicy';

-- 2. Answer feedback conflict-report verdict & config snapshot traceability (§3.8)
ALTER TABLE answer_feedback
    ADD COLUMN IF NOT EXISTS review_verdict VARCHAR(20) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS verdict_note TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS verdict_by VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS verdict_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS config_sha256 VARCHAR(64) NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_answer_feedback_ops_conflict_stats
    ON answer_feedback (tenant_id, source, agent_id, review_verdict, created_at DESC);

-- 3. Content-addressed effective configuration snapshots (§5.1)
CREATE TABLE IF NOT EXISTS effective_config_snapshots (
    config_sha256 VARCHAR(64) PRIMARY KEY,
    prompt_sha256 VARCHAR(64) NOT NULL DEFAULT '',
    agent_id VARCHAR(36) NOT NULL DEFAULT '',
    tenant_id BIGINT NOT NULL DEFAULT 0,
    snapshot_json JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_effective_config_snapshots_tenant_agent
    ON effective_config_snapshots (tenant_id, agent_id, created_at DESC);

-- 4. One-time idempotent data backfill (§3.4, §3.9, D4, D5, Item 6)
DO $$
DECLARE
    rec RECORD;
    ops_mode TEXT;
    ops_policy JSONB;
    group_shared BOOLEAN;
    block_dm BOOLEAN;
    block_write BOOLEAN;
    dm_msg TEXT;
    enable_ssh BOOLEAN;
    enable_conflict BOOLEAN;
    cur_access TEXT;
    cur_agent_mode TEXT;
    kb_mode TEXT;
    kb_count INTEGER;
BEGIN
    -- 4a. Backfill custom_agents: remote_debug access_level -> read_only (empty only),
    -- ops-tool-enabled agent_mode -> smart-reasoning, and audit D2 single-KB constraint.
    FOR rec IN
        SELECT id, tenant_id, config
        FROM custom_agents
        WHERE deleted_at IS NULL
          AND LOWER(TRIM(COALESCE(config->>'ops_mode', ''))) IN ('qa_only', 'remote_debug', 'custom')
    LOOP
        ops_mode := LOWER(TRIM(COALESCE(rec.config->>'ops_mode', '')));
        ops_policy := COALESCE(rec.config->'ops_policy', '{}'::jsonb);

        enable_ssh := CASE
            WHEN ops_policy ? 'enable_readonly_ssh' AND jsonb_typeof(ops_policy->'enable_readonly_ssh') = 'boolean'
                THEN (ops_policy->>'enable_readonly_ssh')::boolean
            ELSE ops_mode = 'remote_debug'
        END;
        enable_conflict := CASE
            WHEN ops_policy ? 'enable_kb_conflict_report' AND jsonb_typeof(ops_policy->'enable_kb_conflict_report') = 'boolean'
                THEN (ops_policy->>'enable_kb_conflict_report')::boolean
            ELSE ops_mode = 'remote_debug'
        END;

        IF enable_conflict THEN
            kb_mode := COALESCE(rec.config->>'kb_selection_mode', '');
            kb_count := CASE
                WHEN jsonb_typeof(rec.config->'knowledge_bases') = 'array'
                    THEN jsonb_array_length(rec.config->'knowledge_bases')
                ELSE 0
            END;
            IF kb_mode <> 'selected' OR kb_count <> 1 THEN
                RAISE WARNING '[Phase1 Backfill] Agent % (tenant %) enables kb conflict report but has kb_selection_mode=%, kb_count=% (must be selected with 1 KB)',
                    rec.id, rec.tenant_id, kb_mode, kb_count;
            END IF;
        END IF;

        IF ops_mode = 'remote_debug' THEN
            cur_access := TRIM(COALESCE(rec.config->>'access_level', ''));
            IF cur_access = '' THEN
                rec.config := jsonb_set(rec.config, '{access_level}', '"read_only"'::jsonb, true);
                UPDATE custom_agents SET config = rec.config WHERE id = rec.id AND tenant_id = rec.tenant_id;
                RAISE NOTICE '[Phase1 Backfill] Set access_level=read_only on remote_debug agent % (tenant %)', rec.id, rec.tenant_id;
            ELSIF cur_access <> 'read_only' THEN
                RAISE WARNING '[Phase1 Backfill] Remote_debug agent % (tenant %) has explicit access_level=%; preserved without overwrite',
                    rec.id, rec.tenant_id, cur_access;
            END IF;
        END IF;

        IF enable_ssh OR enable_conflict THEN
            cur_agent_mode := TRIM(COALESCE(rec.config->>'agent_mode', ''));
            IF cur_agent_mode <> 'smart-reasoning' THEN
                rec.config := jsonb_set(rec.config, '{agent_mode}', '"smart-reasoning"'::jsonb, true);
                UPDATE custom_agents SET config = rec.config WHERE id = rec.id AND tenant_id = rec.tenant_id;
                RAISE NOTICE '[Phase1 Backfill] Set agent_mode=smart-reasoning on ops agent % (tenant %)', rec.id, rec.tenant_id;
            END IF;
        END IF;
    END LOOP;

    -- 4b. Backfill im_channels bound to ops-enabled agents (D4: only wecom user -> group).
    FOR rec IN
        SELECT c.id, c.tenant_id, c.agent_id, c.platform, c.session_mode,
               c.allow_dm, c.dm_blocked_message, c.auto_ingest_files, c.blocked_slash_commands,
               a.config AS agent_config
        FROM im_channels c
        JOIN custom_agents a
          ON a.id = c.agent_id AND a.tenant_id = c.tenant_id AND a.deleted_at IS NULL
        WHERE c.deleted_at IS NULL
          AND LOWER(TRIM(COALESCE(a.config->>'ops_mode', ''))) IN ('qa_only', 'remote_debug', 'custom')
    LOOP
        ops_mode := LOWER(TRIM(COALESCE(rec.agent_config->>'ops_mode', '')));
        ops_policy := COALESCE(rec.agent_config->'ops_policy', '{}'::jsonb);

        group_shared := CASE
            WHEN ops_policy ? 'group_shared_session' AND jsonb_typeof(ops_policy->'group_shared_session') = 'boolean'
                THEN (ops_policy->>'group_shared_session')::boolean
            ELSE true
        END;
        block_dm := CASE
            WHEN ops_policy ? 'block_im_dm' AND jsonb_typeof(ops_policy->'block_im_dm') = 'boolean'
                THEN (ops_policy->>'block_im_dm')::boolean
            ELSE ops_mode = 'remote_debug'
        END;
        block_write := CASE
            WHEN ops_policy ? 'block_direct_kb_write' AND jsonb_typeof(ops_policy->'block_direct_kb_write') = 'boolean'
                THEN (ops_policy->>'block_direct_kb_write')::boolean
            ELSE ops_mode = 'remote_debug'
        END;
        dm_msg := TRIM(COALESCE(ops_policy->>'dm_blocked_message', ''));

        IF group_shared THEN
            IF LOWER(rec.platform) = 'wecom' AND rec.session_mode = 'user' THEN
                UPDATE im_channels SET session_mode = 'group' WHERE id = rec.id AND tenant_id = rec.tenant_id;
                RAISE NOTICE '[Phase1 Backfill] WeCom channel % (agent %) session_mode user -> group', rec.id, rec.agent_id;
            ELSIF LOWER(rec.platform) <> 'wecom' OR rec.session_mode = 'thread' THEN
                IF rec.session_mode <> 'group' THEN
                    RAISE WARNING '[Phase1 Backfill] Skipped session_mode backfill for channel % (platform=%, session_mode=%)',
                        rec.id, rec.platform, rec.session_mode;
                END IF;
            END IF;
        END IF;

        UPDATE im_channels
        SET allow_dm = COALESCE(allow_dm, NOT block_dm),
            dm_blocked_message = CASE WHEN TRIM(dm_blocked_message) = '' AND dm_msg <> '' THEN dm_msg ELSE dm_blocked_message END,
            auto_ingest_files = COALESCE(auto_ingest_files, NOT block_write),
            blocked_slash_commands = COALESCE(
                blocked_slash_commands,
                CASE WHEN block_write THEN '["/correct","/archive","/save"]'::jsonb ELSE '[]'::jsonb END
            )
        WHERE id = rec.id AND tenant_id = rec.tenant_id;
    END LOOP;
END $$;
