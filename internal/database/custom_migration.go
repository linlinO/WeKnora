package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/migrations"
	"github.com/golang-migrate/migrate/v4"
	migratedb "github.com/golang-migrate/migrate/v4/database"
	postgresmigrate "github.com/golang-migrate/migrate/v4/database/postgres"
	sqlite3migrate "github.com/golang-migrate/migrate/v4/database/sqlite3"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

// CustomMigrationsTable stores the fork's custom migration sequence independently
// from upstream's schema_migrations table so upstream and fork migrations never collide.
const CustomMigrationsTable = "custom_schema_migrations"

func openCustomPostgresMigrateDriver(dsn string) (migratedb.Driver, error) {
	connDSN, cfg, err := parsePostgresMigrateConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MigrationsTable = CustomMigrationsTable
	sqlDB, err := sql.Open("postgres", connDSN)
	if err != nil {
		return nil, fmt.Errorf("failed to open postgres db for custom migration: %w", err)
	}
	ctx := context.Background()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("failed to acquire postgres connection for custom migration: %w", err)
	}
	px, err := postgresmigrate.WithConnection(ctx, conn, cfg)
	if err != nil {
		_ = conn.Close()
		_ = sqlDB.Close()
		return nil, fmt.Errorf("failed to create postgres custom migrate driver: %w", err)
	}
	return &ownedMigrateDriver{Driver: px, sqlDB: sqlDB}, nil
}

func openCustomSQLiteMigrateDriver(dbPath string) (migratedb.Driver, *sql.DB, error) {
	if err := validateWritableSQLitePath(dbPath); err != nil {
		return nil, nil, err
	}
	sqlDB, err := sql.Open("sqlite3", BuildSQLiteMigrateDSN(dbPath))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to open sqlite db for custom migration: %w", err)
	}
	dbDriver, err := sqlite3migrate.WithInstance(sqlDB, &sqlite3migrate.Config{
		MigrationsTable: CustomMigrationsTable,
	})
	if err != nil {
		_ = sqlDB.Close()
		return nil, nil, fmt.Errorf("failed to create sqlite3 custom migrate driver: %w", err)
	}
	return dbDriver, sqlDB, nil
}

// RunCustomMigrationsWithOptions applies fork-specific embedded migrations using
// the dedicated custom_schema_migrations tracking table.
func RunCustomMigrationsWithOptions(dsn string, opts MigrationOptions) error {
	ctx := context.Background()
	isSQLite := opts.SQLiteDBPath != "" || strings.HasPrefix(dsn, "sqlite3://")

	var (
		dbDriver    migratedb.Driver
		sqliteSQLDB *sql.DB
		dbName      string
		err         error
	)
	if isSQLite {
		dbPath := opts.SQLiteDBPath
		if dbPath == "" {
			dbPath = sqlitePathFromMigrateDSN(dsn)
		}
		dbName = "sqlite3"
		dbDriver, sqliteSQLDB, err = openCustomSQLiteMigrateDriver(dbPath)
	} else {
		dbName = "postgres"
		dbDriver, err = openCustomPostgresMigrateDriver(dsn)
	}
	if err != nil {
		return err
	}

	fsys := migrations.CustomVersionedFS
	subdir := "custom/versioned"
	if isSQLite {
		fsys = migrations.CustomSQLiteFS
		subdir = "custom/sqlite"
	}
	srcDriver, err := iofs.New(fsys, subdir)
	if err != nil {
		_ = dbDriver.Close()
		return fmt.Errorf("failed to create embedded custom migration source: %w", err)
	}
	m, err := migrate.NewWithInstance("iofs", srcDriver, dbName, dbDriver)
	if err != nil {
		_ = srcDriver.Close()
		_ = dbDriver.Close()
		return fmt.Errorf("failed to create custom migrate instance: %w", err)
	}
	defer m.Close()

	oldVersion, oldDirty, versionErr := m.Version()
	if versionErr != nil && !errors.Is(versionErr, migrate.ErrNilVersion) {
		return fmt.Errorf("failed to get custom migration version: %w", versionErr)
	}
	if oldDirty {
		if opts.AutoRecoverDirty {
			if err := recoverFromDirtyState(ctx, m, oldVersion); err != nil {
				return fmt.Errorf("failed to recover dirty custom migration: %w", err)
			}
		} else {
			return fmt.Errorf("custom_schema_migrations is dirty at version %d", oldVersion)
		}
	}

	if err := m.Up(); err != nil {
		if errors.Is(err, migrate.ErrNoChange) {
			logger.Infof(ctx, "Custom database migrations up to date (version: %d)", oldVersion)
			return nil
		}
		return fmt.Errorf("custom migration up failed: %w", err)
	}

	newVersion, _, _ := m.Version()
	if sqliteSQLDB != nil {
		_, _ = sqliteSQLDB.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	}
	logger.Infof(ctx, "Custom database migrations completed successfully (version: %d -> %d)", oldVersion, newVersion)
	return nil
}
