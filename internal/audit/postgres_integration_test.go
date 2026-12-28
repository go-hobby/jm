package audit

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresAuditWriter(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_CONTROL_DSN"))
	if dsn == "" {
		t.Skip("requires JM_TEST_POSTGRES_CONTROL_DSN")
	}
	t.Setenv("JM_AUDIT_SQL_ENCRYPTION", "0")
	t.Setenv("JM_AUDIT_ENCRYPTION_KEY", "")
	t.Setenv("JM_AUDIT_REQUIRE_ENCRYPTION", "0")
	t.Setenv("JM_AUDIT_SPOOL_DIR", t.TempDir())
	t.Setenv("JM_AUDIT_RETENTION_DAYS", "0")
	t.Setenv("JM_SQL_AUDIT_DSN", dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := MigrateAuditSchema(ctx, dsn); err != nil {
		t.Fatalf("migrate PostgreSQL audit schema: %v", err)
	}
	writer, err := NewDatabaseWriter(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	record := SQLRecord{
		Timestamp: now, Username: "pg_audit_user", ClientIP: "127.0.0.1",
		DatabaseName: "postgres_demo", Command: "COM_QUERY", Operation: "QUERY",
		OriginalSQL: "SELECT 1", ExecutedSQL: "SELECT 1", Success: true,
		DurationMicros: 12, ResultRows: 1, ProcessPID: 42,
	}
	if err := writer.insertSQL([]SQLRecord{record}); err != nil {
		t.Fatalf("insert PostgreSQL SQL audit: %v", err)
	}
	encryption := EncryptionRecord{
		Timestamp: now, Username: "pg_audit_user", ClientIP: "127.0.0.1",
		DatabaseName: "postgres_demo", SchemaName: "public", TableName: "pg_demo_users",
		LogicalColumn: "phone", PhysicalColumn: "phone", Algorithm: "SM4",
		AlgorithmID: "2", Operation: "ENCRYPT", ValueCount: 1,
		PrimaryKey: `["1"]`, PlainValue: "13800138000", CipherValue: "cipher",
		ValueHash: strings.Repeat("a", 64),
	}
	if err := writer.insertEncryption([]EncryptionRecord{encryption}); err != nil {
		t.Fatalf("insert PostgreSQL encryption audit: %v", err)
	}
	if err := writer.insertEncryption([]EncryptionRecord{encryption}); err != nil {
		t.Fatalf("deduplicate PostgreSQL encryption audit: %v", err)
	}
	writer.Close()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	var sqlCount, encryptionCount int
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM jm_sql_audit WHERE username = $1", "pg_audit_user").Scan(&sqlCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM jm_encrypt_audit WHERE username = $1", "pg_audit_user").Scan(&encryptionCount); err != nil {
		t.Fatal(err)
	}
	if sqlCount != 1 || encryptionCount != 1 {
		t.Fatalf("PostgreSQL audit counts sql=%d encryption=%d", sqlCount, encryptionCount)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = db.ExecContext(cleanup, "DELETE FROM jm_sql_audit_content WHERE audit_id IN (SELECT id FROM jm_sql_audit WHERE username = $1)", "pg_audit_user")
		_, _ = db.ExecContext(cleanup, "DELETE FROM jm_sql_audit WHERE username = $1", "pg_audit_user")
		_, _ = db.ExecContext(cleanup, "DELETE FROM jm_encrypt_audit WHERE username = $1", "pg_audit_user")
		_ = db.Close()
	})
}

func TestPostgresSeparateSQLAuditStorage(t *testing.T) {
	baseDSN := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_CONTROL_DSN"))
	auditDSN := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_AUDIT_DSN"))
	if baseDSN == "" || auditDSN == "" {
		t.Skip("requires JM_TEST_POSTGRES_CONTROL_DSN and JM_TEST_POSTGRES_AUDIT_DSN")
	}
	t.Setenv("JM_AUDIT_SQL_ENCRYPTION", "0")
	t.Setenv("JM_AUDIT_ENCRYPTION_KEY", "")
	t.Setenv("JM_AUDIT_REQUIRE_ENCRYPTION", "0")
	t.Setenv("JM_AUDIT_SPOOL_DIR", t.TempDir())
	t.Setenv("JM_AUDIT_RETENTION_DAYS", "0")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	writer, err := NewDatabaseWriterWithPostgreSQLAudit(ctx, baseDSN, auditDSN)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := writer.insertSQL([]SQLRecord{{
		Timestamp: now, Username: "pg_split_sql", ClientIP: "127.0.0.1",
		DatabaseName: "postgres_demo", Command: "COM_QUERY", Operation: "QUERY",
		OriginalSQL: "SELECT 1", ExecutedSQL: "SELECT 1", Success: true,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := writer.insertEncryption([]EncryptionRecord{{
		Timestamp: now, Username: "pg_split_field", ClientIP: "127.0.0.1",
		DatabaseName: "postgres_demo", SchemaName: "public", TableName: "pg_demo_users",
		LogicalColumn: "phone", PhysicalColumn: "phone", Algorithm: "SM4",
		AlgorithmID: "2", Operation: "ENCRYPT", ValueCount: 1,
		PrimaryKey: `["1"]`, PlainValue: "13800138000", CipherValue: "cipher",
		ValueHash: strings.Repeat("b", 64),
	}}); err != nil {
		t.Fatal(err)
	}
	writer.Close()

	baseDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatal(err)
	}
	auditDB, err := sql.Open("pgx", auditDSN)
	if err != nil {
		t.Fatal(err)
	}
	var auditSQL, auditField, baseField int
	if err := auditDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM jm_sql_audit WHERE username = $1", "pg_split_sql").Scan(&auditSQL); err != nil {
		t.Fatal(err)
	}
	if err := auditDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM jm_encrypt_audit WHERE username = $1", "pg_split_field").Scan(&auditField); err != nil {
		t.Fatal(err)
	}
	if err := baseDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM jm_encrypt_audit WHERE username = $1", "pg_split_field").Scan(&baseField); err != nil {
		t.Fatal(err)
	}
	if auditSQL != 1 || auditField != 0 || baseField != 1 {
		t.Fatalf("split audit counts SQL=%d auditField=%d baseField=%d", auditSQL, auditField, baseField)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = auditDB.ExecContext(cleanup, "DELETE FROM jm_sql_audit_content WHERE audit_id IN (SELECT id FROM jm_sql_audit WHERE username = $1)", "pg_split_sql")
		_, _ = auditDB.ExecContext(cleanup, "DELETE FROM jm_sql_audit WHERE username = $1", "pg_split_sql")
		_, _ = baseDB.ExecContext(cleanup, "DELETE FROM jm_encrypt_audit WHERE username = $1", "pg_split_field")
		_ = auditDB.Close()
		_ = baseDB.Close()
	})
}
