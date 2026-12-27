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

func TestAuditRetentionCleanup(t *testing.T) {
	dsn := os.Getenv("JM_TEST_AUDIT_DSN")
	if dsn == "" {
		t.Skip("requires disposable audit database")
	}
	t.Setenv("JM_AUDIT_RETENTION_DAYS", "7")
	writer, err := audit.NewDatabaseWriter(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	oldTime := time.Now().UTC().Add(-8 * 24 * time.Hour)
	newTime := time.Now().UTC()
	for _, row := range []struct {
		time time.Time
		sql  string
	}{{oldTime, "jm_retention_old"}, {newTime, "jm_retention_new"}} {
		result, err := db.Exec(`INSERT INTO jm_sql_audit
			(created_at,username,client_ip,database_name,command,success,duration_us)
			VALUES(?,?,?,?,?,?,?)`, row.time, "retention-test", "127.0.0.1", "test", "COM_QUERY", true, 1)
		if err != nil {
			t.Fatal(err)
		}
		auditID, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO jm_sql_audit_content
			(audit_id,original_sql,executed_sql) VALUES(?,?,?)`, auditID, row.sql, row.sql); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO jm_encrypt_audit
			(created_at,username,client_ip,database_name,schema_name,table_name,logical_column,physical_column,algorithm,algorithm_id,operation,value_count,primary_key,plain_value,cipher_value,value_hash)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, row.time, "retention-test", "127.0.0.1", "test", "physical", "retention_table", "phone", "phone_cipher", "AES", "1", "ENCRYPT", 1, `["1"]`, row.sql, row.sql, row.sql); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var oldSQL, oldField, newSQL, newField int
		if err := db.QueryRow("SELECT COUNT(*) FROM jm_sql_audit_content WHERE original_sql='jm_retention_old'").Scan(&oldSQL); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM jm_encrypt_audit WHERE plain_value='jm_retention_old'").Scan(&oldField); err != nil {
			t.Fatal(err)
		}
		if oldSQL == 0 && oldField == 0 {
			if err := db.QueryRow("SELECT COUNT(*) FROM jm_sql_audit_content WHERE original_sql='jm_retention_new'").Scan(&newSQL); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow("SELECT COUNT(*) FROM jm_encrypt_audit WHERE plain_value='jm_retention_new'").Scan(&newField); err != nil {
				t.Fatal(err)
			}
			if newSQL == 1 && newField == 1 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("retention cleanup did not finish: oldSQL=%d oldField=%d newSQL=%d newField=%d", oldSQL, oldField, newSQL, newField)
		}
		time.Sleep(150 * time.Millisecond)
	}
	_, _ = db.Exec("DELETE c FROM jm_sql_audit_content c JOIN jm_sql_audit a ON a.id=c.audit_id WHERE a.username='retention-test'")
	_, _ = db.Exec("DELETE FROM jm_sql_audit WHERE username='retention-test'")
	_, _ = db.Exec("DELETE FROM jm_encrypt_audit WHERE username='retention-test'")
}
