package database

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRunCustomMigrationsAfterUpstreamSQLite(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "weknora_custom.db")
	opts := MigrationOptions{SQLiteDBPath: dbPath}

	require.NoError(t, RunMigrationsWithOptions("sqlite3://unused", opts))
	require.NoError(t, RunCustomMigrationsWithOptions("sqlite3://unused", opts))
	// Second invocation must be a clean no-op.
	require.NoError(t, RunCustomMigrationsWithOptions("sqlite3://unused", opts))

	db, err := sql.Open("sqlite3", BuildSQLiteMigrateDSN(dbPath))
	require.NoError(t, err)
	defer db.Close()

	var customVersion uint
	var customDirty bool
	require.NoError(t, db.QueryRow("SELECT version, dirty FROM custom_schema_migrations").Scan(&customVersion, &customDirty))
	require.Equal(t, uint(10), customVersion)
	require.False(t, customDirty)

	for _, tbl := range []string{
		"answer_feedback",
		"im_feedback_targets",
		"im_feedback_user_names",
		"knowledge_evolution_proposals",
		"qa_questions",
		"qa_topics",
		"qa_answers",
		"memory_admin_grants",
		"qa_clarification_states",
		"ops_tenant_settings",
		"ops_incident_contexts",
	} {
		var count int
		require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", tbl).Scan(&count))
		require.Equal(t, 1, count, "expected custom table %s to exist", tbl)
	}
}
