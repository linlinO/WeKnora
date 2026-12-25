-- Phase 2 agent platformization: persistent evaluation_tasks + agent_eval_runs + agent_eval_case_results.

-- 1. Persistent storage for legacy RAG evaluation tasks (POST /api/v1/evaluation)
CREATE TABLE IF NOT EXISTS evaluation_tasks (
    id VARCHAR(128) PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    dataset_id VARCHAR(128) NOT NULL DEFAULT '',
    status INTEGER NOT NULL DEFAULT 0,
    err_msg TEXT NOT NULL DEFAULT '',
    total INTEGER NOT NULL DEFAULT 0,
    finished INTEGER NOT NULL DEFAULT 0,
    config_sha256 VARCHAR(64) NOT NULL DEFAULT '',
    detail_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    start_time TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_evaluation_tasks_tenant_created
    ON evaluation_tasks (tenant_id, created_at DESC);

-- 2. Agent-level evaluation runs (POST /api/v1/agent-evaluations)
CREATE TABLE IF NOT EXISTS agent_eval_runs (
    id VARCHAR(64) PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    agent_id VARCHAR(64) NOT NULL,
    dataset_id VARCHAR(128) NOT NULL DEFAULT '',
    config_sha256 VARCHAR(64) NOT NULL DEFAULT '',
    prompt_sha256 VARCHAR(64) NOT NULL DEFAULT '',
    overrides_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    runs_per_case INTEGER NOT NULL DEFAULT 1,
    summary_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    error_message TEXT NOT NULL DEFAULT '',
    created_by VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    completed_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_agent_eval_runs_tenant_agent
    ON agent_eval_runs (tenant_id, agent_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_agent_eval_runs_tenant_config
    ON agent_eval_runs (tenant_id, config_sha256, created_at DESC);

-- 3. Per-case, per-trial agent evaluation results
CREATE TABLE IF NOT EXISTS agent_eval_case_results (
    id VARCHAR(64) PRIMARY KEY,
    run_id VARCHAR(64) NOT NULL,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    case_id VARCHAR(128) NOT NULL,
    trial_index INTEGER NOT NULL DEFAULT 0,
    query TEXT NOT NULL DEFAULT '',
    expected_answer TEXT NOT NULL DEFAULT '',
    actual_answer TEXT NOT NULL DEFAULT '',
    passed BOOLEAN NOT NULL DEFAULT FALSE,
    score DOUBLE PRECISION NOT NULL DEFAULT 0,
    failure_reasons_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    tool_calls_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    latency_ms BIGINT NOT NULL DEFAULT 0,
    prompt_tokens INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    total_tokens INTEGER NOT NULL DEFAULT 0,
    error_message TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_agent_eval_case_results_run
    ON agent_eval_case_results (run_id, case_id, trial_index);
