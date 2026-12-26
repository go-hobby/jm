package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/go-hobby/jm/internal/audit"

	"data-safe/pkg/clickhouse"
)

func runClickHouseAuditBackfill(opts options) error {
	dsn := strings.TrimSpace(os.Getenv("JM_SQL_AUDIT_DSN"))
	if dsn == "" {
		return errors.New("JM_SQL_AUDIT_DSN is required")
	}
	client, err := clickhouse.New(clickhouse.ConfigFromEnv())
	if err != nil {
		return err
	}
	if client == nil {
		return fmt.Errorf("%s is required", clickhouse.EnvURL)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	if err := client.Ping(ctx); err != nil {
		return err
	}
	result, err := audit.MigrateSQLAuditToClickHouse(ctx, dsn, client, opts.batch)
	if err != nil {
		return err
	}
	fmt.Printf("mode=migrate-sql-audit-clickhouse rows=%d max_id=%d\n", result.Rows, result.MaxID)
	return nil
}
