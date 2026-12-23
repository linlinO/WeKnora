ALTER TABLE ops_tenant_settings
    DROP COLUMN IF EXISTS extra_readonly_commands,
    DROP COLUMN IF EXISTS disabled_readonly_commands;
