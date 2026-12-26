package main

import (
	"context"
	"fmt"
	"os"

	"github.com/go-hobby/jm/internal/migration"
)

func runMigration(opts options) error {
	ctx := context.Background()
	if err := applyDataSafeDSN(); err != nil {
		return err
	}
	snapshot, err := loadConfiguration(opts.conf)
	if err != nil {
		return err
	}
	runner := &migration.Migrator{Snapshot: snapshot}
	settings := migration.Options{
		Database: opts.database, Table: opts.table, BackupPath: opts.backup,
		BatchSize: opts.batch, DryRun: opts.mode == "plan", ForceRestore: opts.force,
	}
	switch opts.mode {
	case "plan", "migrate":
		count, err := runner.Migrate(ctx, settings)
		backup := opts.backup
		if _, statErr := os.Stat(opts.backup); statErr == nil {
			if sealed, sealErr := sealMigrationBackup(opts.backup); sealErr != nil {
				if err == nil {
					err = fmt.Errorf("seal migration backup: %w", sealErr)
				}
			} else {
				backup = sealed
			}
		}
		fmt.Printf("mode=%s rows=%d backup=%s\n", opts.mode, count, backup)
		return err
	case "verify":
		backup, cleanup, err := materializeMigrationBackup(opts.backup)
		if err != nil {
			return err
		}
		defer cleanup()
		settings.BackupPath = backup
		count, err := runner.Verify(ctx, settings)
		fmt.Printf("mode=verify rows=%d backup=%s\n", count, opts.backup)
		return err
	default:
		backup, cleanup, err := materializeMigrationBackup(opts.backup)
		if err != nil {
			return err
		}
		defer cleanup()
		settings.BackupPath = backup
		count, err := runner.Restore(ctx, settings)
		fmt.Printf("mode=restore rows=%d backup=%s\n", count, opts.backup)
		return err
	}
}
