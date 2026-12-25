package migrations

import (
	"os"
	"testing"

	safegorm "data-safe/utils/gorm"
	mysqlDriver "github.com/go-sql-driver/mysql"
	gormMysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// TestRunAgainstDisposableDatabase is opt-in because it creates the database
// and DataSafe tables named by DATASAFE_MIGRATION_TEST_DSN.
// Always point it at a disposable database, never at an application database.
func TestRunAgainstDisposableDatabase(t *testing.T) {
	dsn := os.Getenv("DATASAFE_MIGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("DATASAFE_MIGRATION_TEST_DSN is not set")
	}

	cfg, err := mysqlDriver.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse migration test DSN: %v", err)
	}
	databaseName := cfg.DBName
	cfg.DBName = ""
	if err := safegorm.EnsureMysqlDatabase(cfg.FormatDSN(), databaseName); err != nil {
		t.Fatalf("create migration test database: %v", err)
	}

	db, err := gorm.Open(gormMysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open migration test database: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get migration test connection: %v", err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})

	if err := Run(db); err != nil {
		t.Fatalf("first migrations.Run: %v", err)
	}
	if err := Run(db); err != nil {
		t.Fatalf("second migrations.Run: %v", err)
	}

	for _, table := range []string{
		"cnf_algo",
		"cnf_data_source",
		"cnf_sharding_sphere",
		"cnf_strategy",
		"cnf_strategy_audit_log",
		"cnf_task",
		"cnf_task_error_log",
		"cnf_backup_schedule",
		"cnf_backup_record",
		"rabc_menu",
		"rabc_permission",
		"rabc_role",
		"ss_count",
		"ss_count_time",
		"ss_user",
		"ss_license",
		"schema_migrations",
	} {
		var count int
		err := sqlDB.QueryRow(
			"SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?",
			table,
		).Scan(&count)
		if err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if count != 1 {
			t.Errorf("table %s count = %d, want 1", table, count)
		}
	}

	for table, want := range map[string]int{
		"cnf_algo":          14,
		"rabc_menu":         45,
		"rabc_role":         2,
		"rabc_permission":   2,
		"ss_user":           1,
		"schema_migrations": len(registeredMigrations),
	} {
		var count int
		if err := sqlDB.QueryRow("SELECT COUNT(*) FROM `" + table + "`").Scan(&count); err != nil {
			t.Fatalf("count rows in %s: %v", table, err)
		}
		if count != want {
			t.Errorf("%s row count = %d, want %d", table, count, want)
		}
	}

	requiredColumns := map[string][]string{
		"cnf_data_source":     {"ca_path", "truststore_path", "mysql_tls_version"},
		"cnf_sharding_sphere": {"white_list", "data_source_ids"},
		"cnf_strategy":        {"number", "algo_type"},
		"cnf_task":            {"duration"},
		"cnf_backup_record":   {"tables_json"},
	}
	for table, columns := range requiredColumns {
		for _, column := range columns {
			var count int
			err := sqlDB.QueryRow(
				"SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ?",
				table,
				column,
			).Scan(&count)
			if err != nil {
				t.Fatalf("check column %s.%s: %v", table, column, err)
			}
			if count != 1 {
				t.Errorf("column %s.%s count = %d, want 1", table, column, count)
			}
		}
	}

	var adminCount int
	err = sqlDB.QueryRow(
		"SELECT COUNT(*) FROM `ss_user` WHERE `username` = ? AND `password` = ? AND `user_role` = 1",
		"admin",
		"e10adc3949ba59abbe56e057f20f883e",
	).Scan(&adminCount)
	if err != nil {
		t.Fatalf("check default admin: %v", err)
	}
	if adminCount != 1 {
		t.Fatalf("default admin count = %d, want 1", adminCount)
	}
}
