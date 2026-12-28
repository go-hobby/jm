package backup

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/migrations"

	_ "github.com/glebarez/go-sqlite"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestNextRunAtUsesShanghaiTime(t *testing.T) {
	t.Setenv("DATASAFE_BACKUP_TIMEZONE", "Asia/Shanghai")
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	after := time.Date(2026, 12, 16, 1, 30, 0, 0, location)
	next, err := nextRunAt("0 2 * * *", after)
	if err != nil {
		t.Fatalf("nextRunAt: %v", err)
	}
	want := time.Date(2026, 12, 16, 2, 0, 0, 0, location)
	if !next.Equal(want) {
		t.Fatalf("next run = %s, want %s", next, want)
	}
}

func TestValidateCronRejectsInvalidExpression(t *testing.T) {
	if err := ValidateCron("0 2 * * *"); err != nil {
		t.Fatalf("valid expression rejected: %v", err)
	}
	if err := ValidateCron("not-a-cron"); err == nil {
		t.Fatal("invalid expression was accepted")
	}
}

func TestPostgresBackupSQLDialect(t *testing.T) {
	plan := backupTablePlan{
		Table: "users", PrimaryKeys: []string{"id"}, Columns: []string{"phone", "email"},
	}
	selectSQL, columns, err := buildSelectSQLDialect(plan, true)
	if err != nil {
		t.Fatal(err)
	}
	if selectSQL != `SELECT "id", "phone", "email" FROM "users" ORDER BY "id"` ||
		strings.Join(columns, ",") != "id,phone,email" {
		t.Fatalf("PostgreSQL backup SELECT = %q columns=%v", selectSQL, columns)
	}
	updateSQL, err := buildUpdateSQLDialect(plan, true)
	if err != nil {
		t.Fatal(err)
	}
	if updateSQL != `UPDATE "users" SET "phone" = $1, "email" = $2 WHERE "id" = $3` {
		t.Fatalf("PostgreSQL backup UPDATE = %q", updateSQL)
	}
	mysqlSQL, err := buildUpdateSQLDialect(plan, false)
	if err != nil || mysqlSQL != "UPDATE `users` SET `phone` = ?, `email` = ? WHERE `id` = ?" {
		t.Fatalf("MySQL backup UPDATE = %q, %v", mysqlSQL, err)
	}
	if !isSupportedSourceType("postgresql") || !isPostgresSource("postgres") ||
		sourceMetadataSchema(model.CnfDataSourceModel{Type: "postgres", Schema: "tenant"}) != "tenant" {
		t.Fatal("PostgreSQL backup source detection failed")
	}
}

func TestBackupPathRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"", "../secret.jsonl", "dir/backup.jsonl", `..\secret.jsonl`} {
		if _, err := backupPath(root, name); err == nil {
			t.Errorf("backupPath(%q) unexpectedly succeeded", name)
		}
	}
	path, err := backupPath(root, "srun4k_20261216.jsonl")
	if err != nil {
		t.Fatalf("valid backup path rejected: %v", err)
	}
	if filepath.Dir(path) != root {
		t.Fatalf("backup path = %q, root = %q", path, root)
	}
}

func TestActiveEncryptionScopeIncludesOnlyEnabledEncryptionFields(t *testing.T) {
	db := openBackupTestDB(t)
	previousDB := variable.GormDb
	variable.GormDb = db
	t.Cleanup(func() { variable.GormDb = previousDB })

	source := model.CnfDataSourceModel{
		Name:     "srun4k",
		Type:     "mysql",
		Ip:       "127.0.0.1",
		Port:     3506,
		Username: "icc",
		Password: "secret",
		Dbname:   "srun4k",
	}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	strategies := []model.CnfStrategyModel{
		{DataSourceId: source.ID, Table: "users", Columns: "phone", AlgoId: 6, Status: 1, AlgoType: 1},
		{DataSourceId: source.ID, Table: "users", Columns: "user_real_name", AlgoId: 6, Status: 1, AlgoType: 1},
		{DataSourceId: source.ID, Table: "manager_copy1", Columns: "username", AlgoId: 2, Status: 1, AlgoType: 1},
		{DataSourceId: source.ID, Table: "disabled_table", Columns: "value", AlgoId: 2, Status: 2, AlgoType: 1},
		{DataSourceId: source.ID, Table: "masked_table", Columns: "value", AlgoId: 9, Status: 1, AlgoType: 2},
	}
	if err := db.Create(&strategies).Error; err != nil {
		t.Fatal(err)
	}

	scopes, err := ActiveEncryptionScope(source.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(scopes) != 2 {
		t.Fatalf("scopes = %#v, want users and manager_copy1", scopes)
	}
	if scopes[0].Table != "manager_copy1" || scopes[0].Columns[0] != "username" {
		t.Fatalf("unexpected scope 0: %#v", scopes[0])
	}
	if scopes[1].Table != "users" ||
		strings.Join(scopes[1].Columns, ",") != "phone,user_real_name" {
		t.Fatalf("unexpected users scope: %#v", scopes[1])
	}
}

func TestEnqueueBackupRequiresActiveEncryptionTable(t *testing.T) {
	db := openBackupTestDB(t)
	previousDB := variable.GormDb
	variable.GormDb = db
	t.Cleanup(func() { variable.GormDb = previousDB })

	source := model.CnfDataSourceModel{
		Name:     "srun4k",
		Type:     "mysql",
		Ip:       "127.0.0.1",
		Port:     3506,
		Username: "icc",
		Password: "secret",
		Dbname:   "srun4k",
	}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := EnqueueBackup(source.ID, model.BackupTriggerManual); err == nil ||
		!strings.Contains(err.Error(), "没有已启用的加密策略") {
		t.Fatalf("EnqueueBackup error = %v, want missing encryption strategy error", err)
	}
}

func TestScopedBackupAndRestoreOnlyTouchesEncryptedColumns(t *testing.T) {
	sourceDBPath := filepath.Join(t.TempDir(), "source.db")
	sourceDB, err := sql.Open("sqlite", sourceDBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer sourceDB.Close()

	_, err = sourceDB.Exec(`
CREATE TABLE users (
  user_id INTEGER PRIMARY KEY,
  user_real_name TEXT,
  phone TEXT,
  bz TEXT
);
INSERT INTO users(user_id, user_real_name, phone, bz) VALUES
  (1, '学生用户00001', '13710000001', '非加密字段A'),
  (2, '学生用户00002', '13710000002', '非加密字段B');
`)
	if err != nil {
		t.Fatalf("seed source table: %v", err)
	}

	plan := backupTablePlan{
		Table:       "users",
		PrimaryKeys: []string{"user_id"},
		Columns:     []string{"phone", "user_real_name"},
	}
	tx, err := sourceDB.BeginTx(context.Background(), &sql.TxOptions{
		ReadOnly:  true,
		Isolation: sql.LevelRepeatableRead,
	})
	if err != nil {
		t.Fatal(err)
	}
	var backupBytes bytes.Buffer
	rowsWritten, err := writeScopedBackup(context.Background(), tx, "srun4k", []backupTablePlan{plan}, &backupBytes)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if rowsWritten != 2 {
		t.Fatalf("rows written = %d, want 2", rowsWritten)
	}
	backupText := backupBytes.String()
	if strings.Contains(backupText, "非加密字段A") || strings.Contains(backupText, "非加密字段B") {
		t.Fatalf("non-encrypted columns leaked into backup: %s", backupText)
	}
	if !strings.Contains(backupText, "user_id") ||
		!strings.Contains(backupText, "user_real_name") ||
		!strings.Contains(backupText, "phone") {
		t.Fatalf("primary key or encrypted columns missing from backup: %s", backupText)
	}

	_, err = sourceDB.Exec(`
UPDATE users
SET user_real_name = '已被修改', phone = '13999999999', bz = '恢复时不应覆盖'
WHERE user_id = 1;
INSERT INTO users(user_id, user_real_name, phone, bz)
VALUES (3, '备份后新增', '13600000000', '新增行保持不变');
`)
	if err != nil {
		t.Fatalf("modify source table: %v", err)
	}

	restored, skipped, err := applyScopedBackup(
		context.Background(),
		sourceDB,
		"srun4k",
		bytes.NewReader(backupBytes.Bytes()),
		nil,
	)
	if err != nil {
		t.Fatalf("applyScopedBackup: %v", err)
	}
	if restored != 2 {
		t.Fatalf("restored rows = %d, want 2", restored)
	}
	if skipped != 0 {
		t.Fatalf("skipped rows = %d, want 0", skipped)
	}

	var userName, phone, nonEncrypted string
	if err := sourceDB.QueryRow(
		"SELECT user_real_name, phone, bz FROM users WHERE user_id = 1",
	).Scan(&userName, &phone, &nonEncrypted); err != nil {
		t.Fatal(err)
	}
	if userName != "学生用户00001" || phone != "13710000001" {
		t.Fatalf("encrypted columns were not restored: %q/%q", userName, phone)
	}
	if nonEncrypted != "恢复时不应覆盖" {
		t.Fatalf("non-encrypted column was overwritten: %q", nonEncrypted)
	}
	var count int
	if err := sourceDB.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("row count = %d, want backup-after-added row to remain", count)
	}
}

func TestScopedRestoreSkipsMissingPrimaryKeyAndContinues(t *testing.T) {
	sourceDB, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sourceDB.Close()
	_, err = sourceDB.Exec(`
CREATE TABLE users (user_id INTEGER PRIMARY KEY, user_real_name TEXT, phone TEXT, bz TEXT);
INSERT INTO users(user_id, user_real_name, phone, bz) VALUES
  (1, '学生甲', '13710000001', 'A'),
  (2, '学生乙', '13710000002', 'B');
`)
	if err != nil {
		t.Fatal(err)
	}
	plan := backupTablePlan{
		Table:       "users",
		PrimaryKeys: []string{"user_id"},
		Columns:     []string{"phone", "user_real_name"},
	}
	tx, err := sourceDB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var backupBytes bytes.Buffer
	if _, err := writeScopedBackup(context.Background(), tx, "srun4k", []backupTablePlan{plan}, &backupBytes); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	_, err = sourceDB.Exec(`
DELETE FROM users WHERE user_id = 1;
UPDATE users SET user_real_name = '已修改', phone = '13999999999' WHERE user_id = 2;
`)
	if err != nil {
		t.Fatal(err)
	}

	failures := 0
	restored, skipped, err := applyScopedBackup(
		context.Background(),
		sourceDB,
		"srun4k",
		bytes.NewReader(backupBytes.Bytes()),
		func(_ string, _ int64, _ map[string]backupCell, _ error) {
			failures++
		},
	)
	if err != nil {
		t.Fatalf("applyScopedBackup returned fatal error: %v", err)
	}
	if restored != 1 || skipped != 1 || failures != 1 {
		t.Fatalf("restored/skipped/failures = %d/%d/%d, want 1/1/1", restored, skipped, failures)
	}
	var userName, phone string
	if err := sourceDB.QueryRow(
		"SELECT user_real_name, phone FROM users WHERE user_id = 2",
	).Scan(&userName, &phone); err != nil {
		t.Fatal(err)
	}
	if userName != "学生乙" || phone != "13710000002" {
		t.Fatalf("remaining row was not restored: %q/%q", userName, phone)
	}
}

func TestBackupCellRoundTrip(t *testing.T) {
	inputs := []any{nil, "text", []byte{0x00, 0x01, 0xff}, int64(42), true, time.Unix(100, 0).UTC()}
	for _, input := range inputs {
		cell, err := encodeBackupCell(input)
		if err != nil {
			t.Fatalf("encode %T: %v", input, err)
		}
		output, err := decodeBackupCell(cell)
		if err != nil {
			t.Fatalf("decode %T: %v", input, err)
		}
		if input == nil {
			if output != nil {
				t.Fatalf("nil round trip = %#v", output)
			}
			continue
		}
		if inputTime, ok := input.(time.Time); ok {
			if !inputTime.Equal(output.(time.Time)) {
				t.Fatalf("time round trip = %s, want %s", output, inputTime)
			}
			continue
		}
		if !reflect.DeepEqual(input, output) {
			t.Fatalf("round trip %T = %#v, want %#v", input, output, input)
		}
	}
}

func openBackupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "backup.db")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := migrations.Run(db); err != nil {
		t.Fatalf("migrations.Run: %v", err)
	}
	return db
}
