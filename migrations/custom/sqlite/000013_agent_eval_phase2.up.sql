-- Phase 2 agent platformization (SQLite): persistent evaluation_tasks + agent_eval_runs + agent_eval_case_results.

-- 1. Persistent storage for legacy RAG evaluation tasks (POST /api/v1/evaluation)
CREATE TABLE IF NOT EXISTS evaluation_tasks (
    id TEXT PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 0,
    dataset_id TEXT NOT NULL DEFAULT '',
    status INTEGER NOT NULL DEFAULT 0,
    err_msg TEXT NOT NULL DEFAULT '',
    total INTEGER NOT NULL DEFAULT 0,
    finished INTEGER NOT NULL DEFAULT 0,
    config_sha256 TEXT NOT NULL DEFAULT '',
    detail_json TEXT NOT NULL DEFAULT '{}',
    start_time DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_evaluation_tasks_tenant_created
    ON evaluation_tasks (tenant_id, created_at DESC);

-- 2. Agent-level evaluation runs (POST /api/v1/agent-evaluations)
CREATE TABLE IF NOT EXISTS agent_eval_runs (
    id TEXT PRIMARY KEY,
    tenant_id INTEGER NOT NULL DEFAULT 0,
    agent_id TEXT NOT NULL,
    dataset_id TEXT NOT NULL DEFAULT '',
    config_sha256 TEXT NOT NULL DEFAULT '',
    prompt_sha256 TEXT NOT NULL DEFAULT '',
    overrides_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL DEFAULT 'pending',
    runs_per_case INTEGER NOT NULL DEFAULT 1,
    summary_json TEXT NOT NULL DEFAULT '{}',
    error_message TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    completed_at DATETIME
);

CREATE INDEX IF NOT EXISTS idx_agent_eval_runs_tenant_agent
    ON agent_eval_runs (tenant_id, agent_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_agent_eval_runs_tenant_config
    ON agent_eval_runs (tenant_id, config_sha256, created_at DESC);

-- 3. Per-case, per-trial agent evaluation results
CREATE TABLE IF NOT EXISTS agent_eval_case_results (
    id TEXT PRIMARY KEY,
    run_id TEXT NOT NULL,
    tenant_id INTEGER NOT NULL DEFAULT 0,
    case_id TEXT NOT NULL,
    trial_index INTEGER NOT NULL DEFAULT 0,
    query TEXT NOT NULL DEFAULT '',
    expected_answer TEXT NOT NULL DEFAULT '',
    actual_answer TEXT NOT NULL DEFAULT '',
    passed INTEGER NOT NULL DEFAULT 0,
    score REAL NOT NULL DEFAULT 0,
    failure_reasons_json TEXT NOT NULL DEFAULT '[]',
    tool_calls_json TEXT NOT NULL DEFAULT '[]',
    latency_ms INTEGER NOT NULL DEFAULT 0,
    prompt_tokens INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    total_tokens INTEGER NOT NULL DEFAULT 0,
    error_message TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_agent_eval_case_results_run
    ON agent_eval_case_results (run_id, case_id, trial_index);
