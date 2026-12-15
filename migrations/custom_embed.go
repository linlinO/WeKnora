// Package migrations also embeds fork-specific custom migrations in a separate
// namespace so they never collide with upstream migration sequence numbers.
package migrations

import "embed"

// CustomVersionedFS embeds fork-specific PostgreSQL migration SQL files.
//
//go:embed custom/versioned/*.sql
var CustomVersionedFS embed.FS

// CustomSQLiteFS embeds fork-specific SQLite migration SQL files.
//
//go:embed custom/sqlite/*.sql
var CustomSQLiteFS embed.FS
