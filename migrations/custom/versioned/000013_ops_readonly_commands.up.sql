ALTER TABLE ops_tenant_settings
    ADD COLUMN IF NOT EXISTS extra_readonly_commands TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS disabled_readonly_commands TEXT NOT NULL DEFAULT '';
