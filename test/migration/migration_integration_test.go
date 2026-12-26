package migration_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/crypto"
	"github.com/go-hobby/jm/internal/migration"

	_ "github.com/go-sql-driver/mysql"
)

func TestMigrateVerifyRestore(t *testing.T) {
	backend := os.Getenv("JM_TEST_BACKEND")
	if backend == "" {
		t.Skip("requires disposable MariaDB/MySQL")
	}
	db, err := sql.Open("mysql", "jm:jm_demo@tcp("+backend+")/physical")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		"DROP TABLE IF EXISTS jm_migration_people",
		"DROP TABLE IF EXISTS jm_empty_table",
		"CREATE TABLE jm_empty_table(id BIGINT PRIMARY KEY, secret VARCHAR(16))",
		"CREATE TABLE jm_migration_people(id BIGINT PRIMARY KEY, phone VARCHAR(12), note VARCHAR(8))",
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO jm_migration_people VALUES(1,'13800138000','张三'),(2,'13800138000','李四')"); err != nil {
		t.Fatal(err)
	}
	phone, err := crypto.New("AES_LIKE", map[string]string{"aes-key-value": "0123456789abcdef", "digest-algorithm-name": "SHA-1", "key-id": "1"})
	if err != nil {
		t.Fatal(err)
	}
	note, err := crypto.New("SM4", map[string]string{"sm4-key": "0123456789abcdef", "sm4-iv": "0123456789abcdef", "sm4-mode": "CBC", "sm4-padding": "PKCS5Padding", "key-id": "2"})
	if err != nil {
		t.Fatal(err)
	}
	emptyNote := &config.Table{
		Columns:  map[string]*config.Column{"note": {Name: "note", Physical: "secret", Codec: note}},
		Physical: map[string]*config.Column{},
		Primary:  []string{"id"},
	}
	emptyNote.Physical["note"] = emptyNote.Columns["note"]
	table := &config.Table{
		Columns: map[string]*config.Column{
			"phone": {Name: "phone", Physical: "phone", Codec: phone, Like: true},
			"note":  {Name: "note", Physical: "note", Codec: note},
		},
		Physical: map[string]*config.Column{},
		Primary:  []string{"id"},
	}
	table.Physical["phone"] = table.Columns["phone"]
	table.Physical["note"] = table.Columns["note"]
	snapshot := &config.Snapshot{
		DB: map[string]*config.Database{
			"test": {
				Name: "test",
				Source: config.Source{
					Username: "jm", Password: "jm_demo", Type: "mysql",
					Address: backend, Schema: "physical",
				},
				Tables: map[string]*config.Table{
					"jm_empty_table":      emptyNote,
					"jm_migration_people": table,
				},
			},
		},
	}
	backup := filepath.Join(t.TempDir(), "backup.jsonl")
	runner := &migration.Migrator{Snapshot: snapshot}
	options := migration.Options{BackupPath: backup, BatchSize: 1}
	migrated, err := runner.Migrate(context.Background(), options)
	if err != nil || migrated != 2 {
		t.Fatalf("migrate=%d err=%v", migrated, err)
	}
	for _, column := range []string{"phone", "note"} {
		var columnType string
		if err := db.QueryRow("SELECT COLUMN_TYPE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA='physical' AND TABLE_NAME='jm_migration_people' AND COLUMN_NAME=?", column).Scan(&columnType); err != nil {
			t.Fatal(err)
		}
		if strings.ToLower(columnType) != "varchar(4000)" {
			t.Fatalf("%s column type = %s, want varchar(4000)", column, columnType)
		}
	}
	info, err := os.Stat(backup)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup permissions: %v %v", info, err)
	}
	var phoneRaw, noteRaw string
	if err := db.QueryRow("SELECT phone,note FROM jm_migration_people WHERE id=1").Scan(&phoneRaw, &noteRaw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(phoneRaw, "13800138000") || !strings.HasSuffix(phoneRaw, "|^|") || !strings.HasSuffix(noteRaw, "|^|") {
		t.Fatal("column was not encrypted")
	}
	if verified, err := runner.Verify(context.Background(), options); err != nil || verified != 2 {
		t.Fatalf("verify=%d err=%v", verified, err)
	}
	if restored, err := runner.Restore(context.Background(), options); err != nil || restored != 2 {
		t.Fatalf("restore=%d err=%v", restored, err)
	}
	if err := db.QueryRow("SELECT phone,note FROM jm_migration_people WHERE id=1").Scan(&phoneRaw, &noteRaw); err != nil {
		t.Fatal(err)
	}
	if phoneRaw != "13800138000" || noteRaw != "张三" {
		t.Fatalf("restore mismatch: %q %q", phoneRaw, noteRaw)
	}

	// Encrypt only the selected strategy column.
	selected := migration.Options{
		BackupPath: filepath.Join(t.TempDir(), "phone-only.jsonl"), BatchSize: 1,
		Selection: map[string]map[string]bool{"jm_migration_people": {"phone": true}},
	}
	if migrated, err := runner.Migrate(context.Background(), selected); err != nil || migrated != 2 {
		t.Fatalf("selected migrate=%d err=%v", migrated, err)
	}
	if err := db.QueryRow("SELECT phone,note FROM jm_migration_people WHERE id=1").Scan(&phoneRaw, &noteRaw); err != nil {
		t.Fatal(err)
	}
	if phoneRaw == "13800138000" || noteRaw != "张三" {
		t.Fatalf("selected migrate touched wrong columns: %q %q", phoneRaw, noteRaw)
	}
	if restored, err := runner.Restore(context.Background(), selected); err != nil || restored != 2 {
		t.Fatalf("selected restore=%d err=%v", restored, err)
	}

	// Encrypt both columns, then decrypt only phone. Verify and restore must
	// understand the backup direction and keep the unselected note encrypted.
	full := migration.Options{BackupPath: filepath.Join(t.TempDir(), "full-again.jsonl"), BatchSize: 1}
	if migrated, err := runner.Migrate(context.Background(), full); err != nil || migrated != 2 {
		t.Fatalf("second full migrate=%d err=%v", migrated, err)
	}
	phoneDecrypt := migration.Options{
		BackupPath: filepath.Join(t.TempDir(), "phone-decrypt.jsonl"), BatchSize: 1,
		Selection: map[string]map[string]bool{"jm_migration_people": {"phone": true}},
	}
	if decrypted, err := runner.Decrypt(context.Background(), phoneDecrypt); err != nil || decrypted != 2 {
		t.Fatalf("selected decrypt=%d err=%v", decrypted, err)
	}
	if err := db.QueryRow("SELECT phone,note FROM jm_migration_people WHERE id=1").Scan(&phoneRaw, &noteRaw); err != nil {
		t.Fatal(err)
	}
	if phoneRaw != "13800138000" || !strings.HasSuffix(noteRaw, "|^|") {
		t.Fatalf("selected decrypt mismatch: %q %q", phoneRaw, noteRaw)
	}
	if verified, err := runner.Verify(context.Background(), phoneDecrypt); err != nil || verified != 2 {
		t.Fatalf("decrypt verify=%d err=%v", verified, err)
	}
	if restored, err := runner.Restore(context.Background(), phoneDecrypt); err != nil || restored != 2 {
		t.Fatalf("decrypt rollback=%d err=%v", restored, err)
	}
	if err := db.QueryRow("SELECT phone,note FROM jm_migration_people WHERE id=1").Scan(&phoneRaw, &noteRaw); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(phoneRaw, "|^|") || !strings.HasSuffix(noteRaw, "|^|") {
		t.Fatalf("decrypt rollback did not restore ciphertext: %q %q", phoneRaw, noteRaw)
	}
}
