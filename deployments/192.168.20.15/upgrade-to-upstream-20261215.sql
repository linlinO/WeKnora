-- ============================================================================
-- Smooth Production Database Upgrade Script (192.168.20.15)
-- Target: Upgrading from fork commit 109c2bc (base 33c0333ec + custom 109..118)
--         to merged upstream/main (v0.9.1+ with migrations/custom/ decoupled)
-- ============================================================================
-- Run this ONCE against the PostgreSQL database BEFORE starting the newly
-- built WeKnora app container. Always take a pg_dump backup first!
--
-- Example:
--   pg_dump -Fc -U postgres -d weknora > weknora_pre_upgrade_20261215.dump
--   psql -v ON_ERROR_STOP=1 -U postgres -d weknora -f deployments/192.168.20.15/upgrade-to-upstream-20261215.sql
-- ============================================================================

BEGIN;

-- 1. Guard: confirm this database is indeed at the legacy fork state
--    (schema_migrations = 118, dirty = false, and custom table answer_feedback exists,
--     while upstream 000109 column sessions.host_workspace_dir does NOT exist yet).
DO $$
DECLARE
    cur_ver BIGINT;
    cur_dirty BOOLEAN;
    has_custom_table BOOLEAN;
    has_upstream_109 BOOLEAN;
BEGIN
    SELECT version, dirty INTO cur_ver, cur_dirty FROM schema_migrations LIMIT 1;
    SELECT EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = 'public' AND table_name = 'answer_feedback'
    ) INTO has_custom_table;
    SELECT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = 'public' AND table_name = 'sessions' AND column_name = 'host_workspace_dir'
    ) INTO has_upstream_109;

    IF cur_dirty THEN
        RAISE EXCEPTION 'Aborting: schema_migrations is dirty at version %. Please inspect first.', cur_ver;
    END IF;
    IF NOT has_custom_table THEN
        RAISE EXCEPTION 'Aborting: custom table answer_feedback not found. This does not look like the legacy fork DB.';
    END IF;
    IF has_upstream_109 THEN
        RAISE EXCEPTION 'Aborting: upstream 000109 (sessions.host_workspace_dir) already exists; upgrade script already ran?';
    END IF;
    IF cur_ver <> 118 THEN
        RAISE EXCEPTION 'Aborting: expected legacy schema_migrations version 118, found %.', cur_ver;
    END IF;
END $$;

-- 2. Record the 10 already-applied fork custom migrations (formerly 000109..000118,
--    now migrations/custom/versioned/000001..000010) in custom_schema_migrations.
CREATE TABLE IF NOT EXISTS custom_schema_migrations (
    version BIGINT NOT NULL PRIMARY KEY,
    dirty BOOLEAN NOT NULL
);
DELETE FROM custom_schema_migrations;
INSERT INTO custom_schema_migrations (version, dirty) VALUES (10, FALSE);

-- 3. Rewind upstream schema_migrations to 108 (the last upstream migration applied
--    in base commit 33c0333ec), so the new WeKnora binary automatically applies
--    upstream 000109..000144 cleanly on startup.
UPDATE schema_migrations SET version = 108, dirty = FALSE;

-- 4. Migrate existing IM-credential WeCom Drive data sources (created before this merge)
--    from type = 'wecom_drive' to 'wecom_drive_im' so they coexist with official 'wecom_drive'.
UPDATE data_sources
SET
    type = 'wecom_drive_im',
    config = CASE
        WHEN jsonb_typeof(config) = 'object' THEN jsonb_set(config, '{type}', '"wecom_drive_im"', true)
        ELSE config
    END,
    updated_at = NOW()
WHERE type = 'wecom_drive'
  AND config::text LIKE '%im_channel_id%';

-- Also update existing knowledges.source_type if tagged by the legacy IM WeCom Drive sync
UPDATE knowledges
SET source_type = 'wecom_drive_im'
WHERE source_type = 'wecom_drive'
  AND metadata::text LIKE '%"channel":"wecom_drive"%'
  AND EXISTS (
      SELECT 1 FROM data_sources WHERE type = 'wecom_drive_im'
  );

COMMIT;
