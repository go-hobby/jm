package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/go-hobby/jm/internal/controlmigrate"
)

const (
	controlMigrateSourceEnv = "JM_CONTROL_MIGRATE_SOURCE_DSN"
	controlMigrateTargetEnv = "JM_CONTROL_MIGRATE_TARGET_DSN"
)

func runControlDBMigration(batchSize int) error {
	sourceDSN := strings.TrimSpace(os.Getenv(controlMigrateSourceEnv))
	targetDSN := strings.TrimSpace(os.Getenv(controlMigrateTargetEnv))
	if sourceDSN == "" {
		return errors.New(controlMigrateSourceEnv + " is required")
	}
	if targetDSN == "" {
		return errors.New(controlMigrateTargetEnv + " is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	result, err := controlmigrate.Run(ctx, controlmigrate.Options{
		SourceDSN: sourceDSN,
		TargetDSN: targetDSN,
		BatchSize: batchSize,
		Logf:      log.Printf,
	})
	if err != nil {
		return err
	}
	var rows int64
	for _, item := range result.Tables {
		rows += item.Rows
	}
	fmt.Printf("mode=migrate-control-db tables=%d rows=%d verified=true\n", len(result.Tables), rows)
	return nil
}
