CREATE TABLE IF NOT EXISTS ops_tenant_settings (
    tenant_id INTEGER PRIMARY KEY,
    default_ssh_user TEXT NOT NULL DEFAULT 'root',
    default_ssh_password_enc TEXT NOT NULL DEFAULT '',
    default_ssh_port INTEGER NOT NULL DEFAULT 22,
    allowed_cidrs TEXT NOT NULL DEFAULT '',
    max_ssh_calls_single INTEGER NOT NULL DEFAULT 16,
    max_ssh_calls_multi INTEGER NOT NULL DEFAULT 24,
    npc_doc_url TEXT NOT NULL DEFAULT 'https://doc.weixin.qq.com/doc/w3_AIYA4AaJABECNuk6ScWo6RReCYiGw?scode=AGEAIQdLAA0TURpERXAIgANQaKABE',
    updated_by TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS ops_incident_contexts (
    id TEXT PRIMARY KEY,
    tenant_id INTEGER NOT NULL,
    chat_id TEXT NOT NULL,
    chat_type TEXT NOT NULL DEFAULT 'group',
    project_name TEXT NOT NULL DEFAULT '',
    ticket_no TEXT NOT NULL DEFAULT '',
    ones_info TEXT NOT NULL DEFAULT '{}',
    endpoint TEXT NOT NULL DEFAULT '',
    access_via_npc INTEGER NOT NULL DEFAULT 0,
    ssh_user TEXT NOT NULL DEFAULT '',
    ssh_password_enc TEXT NOT NULL DEFAULT '',
    deploy_mode TEXT NOT NULL DEFAULT 'single',
    modules TEXT NOT NULL DEFAULT '[]',
    device_or_point TEXT NOT NULL DEFAULT '',
    problem TEXT NOT NULL DEFAULT '',
    requirement TEXT NOT NULL DEFAULT '',
    extra_notes TEXT NOT NULL DEFAULT '[]',
    last_commands TEXT NOT NULL DEFAULT '[]',
    round_count INTEGER NOT NULL DEFAULT 0,
    workspace_rel_path TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'active',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (tenant_id, chat_id)
);

CREATE INDEX IF NOT EXISTS idx_ops_incident_tenant_updated
    ON ops_incident_contexts (tenant_id, updated_at DESC);
