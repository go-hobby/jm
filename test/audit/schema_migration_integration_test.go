package audit_test

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/go-hobby/jm/internal/audit"

	_ "github.com/go-sql-driver/mysql"
)

func TestAuditSchemaMigrationSplitsContent(t *testing.T) {
	dsn := os.Getenv("JM_TEST_AUDIT_DSN")
	if dsn == "" {
		t.Skip("requires disposable audit database")
	}
	t.Setenv("JM_AUDIT_RETENTION_DAYS", "0")
	t.Setenv("JM_AUDIT_SQL_ENCRYPTION", "0")
	t.Setenv("JM_AUDIT_WRITERS", "2")

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		"DROP TABLE IF EXISTS jm_sql_audit_content",
		"DROP TABLE IF EXISTS jm_sql_audit",
		`CREATE TABLE jm_sql_audit (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			created_at DATETIME(6) NOT NULL,
			username VARCHAR(128) NOT NULL,
			client_ip VARCHAR(64) NOT NULL,
			transaction_id VARCHAR(64) NOT NULL DEFAULT '',
			transaction_seq INT NOT NULL DEFAULT 0,
			database_name VARCHAR(128) NOT NULL,
			command VARCHAR(32) NOT NULL,
			operation VARCHAR(16) NOT NULL DEFAULT '',
			technical TINYINT(1) NOT NULL DEFAULT 0,
			original_sql MEDIUMTEXT NOT NULL,
			executed_sql MEDIUMTEXT NOT NULL,
			success TINYINT(1) NOT NULL,
			error_message VARCHAR(512) NOT NULL DEFAULT '',
			duration_us BIGINT NOT NULL,
			affected_rows BIGINT NOT NULL DEFAULT 0,
			result_rows BIGINT NOT NULL DEFAULT 0,
			process_pid BIGINT NOT NULL DEFAULT 0,
			process_name VARCHAR(128) NOT NULL DEFAULT '',
			process_exe VARCHAR(512) NOT NULL DEFAULT '',
			process_command VARCHAR(1024) NOT NULL DEFAULT '',
			KEY idx_jm_sql_audit_time (created_at),
			KEY idx_jm_sql_audit_transaction (transaction_id, transaction_seq)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("prepare legacy audit table: %v", err)
		}
	}
	legacySQL := "SELECT * FROM legacy_users WHERE id = 7"
	legacyExecuted := "SELECT * FROM legacy_users WHERE id = 7 LIMIT 1"
	for index := 0; index < 3; index++ {
		if _, err := db.Exec(`INSERT INTO jm_sql_audit
			(created_at,username,client_ip,database_name,command,operation,original_sql,executed_sql,success,duration_us)
			VALUES(?,?,?,?,?,?,?,?,?,?)`,
			time.Now().UTC(), "migration-test", "127.0.0.1", "test", "COM_QUERY", "QUERY",
			legacySQL, legacyExecuted, true, int64(10+index)); err != nil {
			t.Fatal(err)
		}
	}

	writer, err := audit.NewDatabaseWriter(context.Background(), dsn)
	if err != nil {
		t.Fatalf("migrate writer: %v", err)
	}
	defer func() {
		writer.Close()
		_, _ = db.Exec("DROP TABLE IF EXISTS jm_sql_audit_content")
		_, _ = db.Exec("DROP TABLE IF EXISTS jm_sql_audit")
	}()

	var legacyColumns int
	if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.COLUMNS
		WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_sql_audit'
		  AND COLUMN_NAME IN ('original_sql','executed_sql')`).Scan(&legacyColumns); err != nil {
		t.Fatal(err)
	}
	if legacyColumns != 0 {
		t.Fatalf("legacy SQL columns were not removed: %d", legacyColumns)
	}
	var contentRows int
	if err := db.QueryRow("SELECT COUNT(*) FROM jm_sql_audit_content WHERE original_sql = ?", legacySQL).Scan(&contentRows); err != nil {
		t.Fatal(err)
	}
	if contentRows != 3 {
		t.Fatalf("migrated content rows = %d, want 3", contentRows)
	}

	writer.RecordSQL(audit.SQLRecord{
		Timestamp: time.Now().UTC(), Username: "migration-test", ClientIP: "127.0.0.1",
		DatabaseName: "test", Command: "COM_QUERY", Operation: "QUERY",
		OriginalSQL: "SELECT 42", ExecutedSQL: "SELECT 42", Success: true, DurationMicros: 7,
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		var newRows int
		if err := db.QueryRow(`SELECT COUNT(*) FROM jm_sql_audit a
			JOIN jm_sql_audit_content c ON c.audit_id=a.id
			WHERE c.original_sql='SELECT 42' AND c.executed_sql='SELECT 42'`).Scan(&newRows); err != nil {
			t.Fatal(err)
		}
		if newRows == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("new audit record was not written to both tables: count=%d", newRows)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
