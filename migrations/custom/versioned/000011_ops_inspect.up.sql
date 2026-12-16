CREATE TABLE IF NOT EXISTS ops_tenant_settings (
    tenant_id BIGINT PRIMARY KEY,
    default_ssh_user VARCHAR(128) NOT NULL DEFAULT 'root',
    default_ssh_password_enc TEXT NOT NULL DEFAULT '',
    default_ssh_port INTEGER NOT NULL DEFAULT 22,
    allowed_cidrs TEXT NOT NULL DEFAULT '',
    max_ssh_calls_single INTEGER NOT NULL DEFAULT 16,
    max_ssh_calls_multi INTEGER NOT NULL DEFAULT 24,
    npc_doc_url TEXT NOT NULL DEFAULT 'https://doc.weixin.qq.com/doc/w3_AIYA4AaJABECNuk6ScWo6RReCYiGw?scode=AGEAIQdLAA0TURpERXAIgANQaKABE',
    updated_by VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS ops_incident_contexts (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    chat_id VARCHAR(128) NOT NULL,
    chat_type VARCHAR(20) NOT NULL DEFAULT 'group',
    project_name VARCHAR(255) NOT NULL DEFAULT '',
    ticket_no VARCHAR(128) NOT NULL DEFAULT '',
    ones_info JSONB NOT NULL DEFAULT '{}'::jsonb,
    endpoint VARCHAR(255) NOT NULL DEFAULT '',
    access_via_npc BOOLEAN NOT NULL DEFAULT FALSE,
    ssh_user VARCHAR(128) NOT NULL DEFAULT '',
    ssh_password_enc TEXT NOT NULL DEFAULT '',
    deploy_mode VARCHAR(32) NOT NULL DEFAULT 'single',
    modules JSONB NOT NULL DEFAULT '[]'::jsonb,
    device_or_point VARCHAR(255) NOT NULL DEFAULT '',
    problem TEXT NOT NULL DEFAULT '',
    requirement TEXT NOT NULL DEFAULT '',
    extra_notes JSONB NOT NULL DEFAULT '[]'::jsonb,
    last_commands JSONB NOT NULL DEFAULT '[]'::jsonb,
    round_count INTEGER NOT NULL DEFAULT 0,
    workspace_rel_path VARCHAR(512) NOT NULL DEFAULT '',
    status VARCHAR(20) NOT NULL DEFAULT 'active',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_ops_incident_tenant_chat UNIQUE (tenant_id, chat_id)
);

CREATE INDEX IF NOT EXISTS idx_ops_incident_tenant_updated
    ON ops_incident_contexts (tenant_id, updated_at DESC);
