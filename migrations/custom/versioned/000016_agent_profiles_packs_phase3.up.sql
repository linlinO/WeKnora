-- Phase 3 agent platformization: versioned model_profiles & retrieval_profiles (append-only revisions)
-- and generalized channel_context_states.

-- 1. ModelProfile pointer table
CREATE TABLE IF NOT EXISTS model_profiles (
    id VARCHAR(64) PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    name VARCHAR(255) NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    current_revision INTEGER NOT NULL DEFAULT 1,
    created_by VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_model_profiles_tenant
    ON model_profiles (tenant_id, deleted_at, updated_at DESC);

-- 2. ModelProfile immutable revisions (append-only; NEVER UPDATE historical rows)
CREATE TABLE IF NOT EXISTS model_profile_revisions (
    profile_id VARCHAR(64) NOT NULL,
    revision INTEGER NOT NULL,
    content_sha256 VARCHAR(64) NOT NULL DEFAULT '',
    primary_model_id VARCHAR(128) NOT NULL DEFAULT '',
    query_model_id VARCHAR(128) NOT NULL DEFAULT '',
    temperature DOUBLE PRECISION NOT NULL DEFAULT 0.7,
    max_completion_tokens INTEGER NOT NULL DEFAULT 0,
    reasoning_effort VARCHAR(32) NOT NULL DEFAULT '',
    llm_call_timeout_sec INTEGER NOT NULL DEFAULT 0,
    routing_policy JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_by VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (profile_id, revision)
);

CREATE INDEX IF NOT EXISTS idx_model_profile_revisions_sha
    ON model_profile_revisions (content_sha256);

-- 3. RetrievalProfile pointer table
CREATE TABLE IF NOT EXISTS retrieval_profiles (
    id VARCHAR(64) PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    name VARCHAR(255) NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    current_revision INTEGER NOT NULL DEFAULT 1,
    created_by VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_retrieval_profiles_tenant
    ON retrieval_profiles (tenant_id, deleted_at, updated_at DESC);

-- 4. RetrievalProfile immutable revisions (append-only; NEVER UPDATE historical rows)
CREATE TABLE IF NOT EXISTS retrieval_profile_revisions (
    profile_id VARCHAR(64) NOT NULL,
    revision INTEGER NOT NULL,
    content_sha256 VARCHAR(64) NOT NULL DEFAULT '',
    strategy VARCHAR(32) NOT NULL DEFAULT 'chunk_rag',
    rerank_model_id VARCHAR(128) NOT NULL DEFAULT '',
    allow_search_without_rerank BOOLEAN NOT NULL DEFAULT FALSE,
    embedding_top_k INTEGER NOT NULL DEFAULT 10,
    keyword_threshold DOUBLE PRECISION NOT NULL DEFAULT 0.3,
    vector_threshold DOUBLE PRECISION NOT NULL DEFAULT 0.5,
    rerank_top_k INTEGER NOT NULL DEFAULT 5,
    rerank_threshold DOUBLE PRECISION NOT NULL DEFAULT 0.5,
    faq_priority_enabled BOOLEAN NOT NULL DEFAULT TRUE,
    faq_direct_answer_threshold DOUBLE PRECISION NOT NULL DEFAULT 0.9,
    faq_score_boost DOUBLE PRECISION NOT NULL DEFAULT 1.2,
    enable_query_expansion BOOLEAN NOT NULL DEFAULT TRUE,
    enable_rewrite BOOLEAN NOT NULL DEFAULT TRUE,
    boundary_strategy VARCHAR(32) NOT NULL DEFAULT '',
    fallback_strategy VARCHAR(32) NOT NULL DEFAULT 'model',
    fallback_response TEXT NOT NULL DEFAULT '',
    citation_enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_by VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (profile_id, revision)
);

CREATE INDEX IF NOT EXISTS idx_retrieval_profile_revisions_sha
    ON retrieval_profile_revisions (content_sha256);

-- 5. Generalized channel context state (replaces hard-coded per-bot tables for new extractors)
CREATE TABLE IF NOT EXISTS channel_context_states (
    id VARCHAR(64) PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    channel_id VARCHAR(64) NOT NULL DEFAULT '',
    chat_id VARCHAR(128) NOT NULL DEFAULT '',
    agent_id VARCHAR(64) NOT NULL DEFAULT '',
    extractor_id VARCHAR(64) NOT NULL DEFAULT '',
    slots_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_channel_context_states_key
    ON channel_context_states (tenant_id, channel_id, chat_id, agent_id, extractor_id);

CREATE INDEX IF NOT EXISTS idx_channel_context_states_tenant_chat
    ON channel_context_states (tenant_id, chat_id, updated_at DESC);
