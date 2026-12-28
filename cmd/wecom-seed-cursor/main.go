package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/datasource/connector/wecomdrive"
	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func main() {
	datasourceID := flag.String("datasource-id", "", "DataSource UUID in data_sources table")
	apply := flag.Bool("apply", false, "Persist the seeded cursor into data_sources.last_sync_cursor")
	allowPartial := flag.Bool("allow-partial", false, "Allow persisting cursor even if some directory listings failed")
	timeout := flag.Duration("timeout", 15*time.Minute, "Overall traversal timeout")
	flag.Parse()

	if strings.TrimSpace(*datasourceID) == "" {
		fmt.Fprintln(os.Stderr, "error: --datasource-id is required")
		os.Exit(2)
	}

	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		host := envOr("DB_HOST", "postgres")
		port := envOr("DB_PORT", "5432")
		user := envOr("DB_USER", "postgres")
		password := os.Getenv("DB_PASSWORD")
		dbname := envOr("DB_NAME", "WeKnora")
		sslmode := envOr("DB_SSLMODE", "disable")
		dsn = fmt.Sprintf(
			"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
			host, port, user, password, dbname, sslmode,
		)
	}

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: connect postgres: %v\n", err)
		os.Exit(1)
	}

	var ds types.DataSource
	if err := db.Where("id = ? AND deleted_at IS NULL", *datasourceID).First(&ds).Error; err != nil {
		fmt.Fprintf(os.Stderr, "error: load datasource %s: %v\n", *datasourceID, err)
		os.Exit(1)
	}
	if ds.Type != types.ConnectorTypeWecomDrive {
		fmt.Fprintf(os.Stderr, "error: datasource %s has type %q, expected %q\n", ds.ID, ds.Type, types.ConnectorTypeWecomDrive)
		os.Exit(1)
	}

	cfg, err := ds.ParseConfig()
	if err != nil || cfg == nil {
		fmt.Fprintf(os.Stderr, "error: parse datasource config: %v\n", err)
		os.Exit(1)
	}
	oldCursor, err := ds.ParseSyncCursor()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: parse existing cursor: %v\n", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	connector := wecomdrive.NewConnector()
	nextCursor, summary, seedErr := connector.SeedBaselineCursor(ctx, cfg, oldCursor)

	output := struct {
		DataSourceID string                          `json:"datasource_id"`
		Name         string                          `json:"name"`
		Status       string                          `json:"status"`
		SyncMode     string                          `json:"sync_mode"`
		Applied      bool                            `json:"applied"`
		Error        string                          `json:"error,omitempty"`
		Summary      *wecomdrive.BaselineSeedSummary `json:"summary"`
	}{
		DataSourceID: ds.ID,
		Name:         ds.Name,
		Status:       ds.Status,
		SyncMode:     ds.SyncMode,
		Applied:      false,
		Summary:      summary,
	}

	if seedErr != nil {
		output.Error = seedErr.Error()
		enc, _ := json.MarshalIndent(output, "", "  ")
		fmt.Println(string(enc))
		os.Exit(1)
	}

	if *apply {
		if len(summary.ListErrors) > 0 && !*allowPartial {
			output.Error = fmt.Sprintf("refusing to apply cursor with %d list_errors (pass --allow-partial to override)", len(summary.ListErrors))
			enc, _ := json.MarshalIndent(output, "", "  ")
			fmt.Println(string(enc))
			os.Exit(1)
		}
		blob, err := nextCursor.ToJSON()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: marshal cursor: %v\n", err)
			os.Exit(1)
		}
		if err := db.Model(&types.DataSource{}).
			Where("id = ? AND deleted_at IS NULL", ds.ID).
			Updates(map[string]any{
				"last_sync_cursor": blob,
				"updated_at":       time.Now().UTC(),
			}).Error; err != nil {
			fmt.Fprintf(os.Stderr, "error: update last_sync_cursor: %v\n", err)
			os.Exit(1)
		}
		output.Applied = true
	}

	enc, _ := json.MarshalIndent(output, "", "  ")
	fmt.Println(string(enc))
}
