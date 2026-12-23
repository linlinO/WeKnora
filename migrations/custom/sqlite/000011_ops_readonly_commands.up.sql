ALTER TABLE ops_tenant_settings ADD COLUMN extra_readonly_commands TEXT NOT NULL DEFAULT '';
ALTER TABLE ops_tenant_settings ADD COLUMN disabled_readonly_commands TEXT NOT NULL DEFAULT '';
