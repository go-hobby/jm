package audit_test

import (
	"context"
	"database/sql"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/crypto"
	"github.com/go-hobby/jm/internal/frontend/mysql"

	_ "github.com/go-sql-driver/mysql"
)

func TestSQLAndEncryptionAudit(t *testing.T) {
	backend, dsn := os.Getenv("JM_TEST_BACKEND"), os.Getenv("JM_TEST_AUDIT_DSN")
	if backend == "" || dsn == "" {
		t.Skip("requires disposable backend and audit DSN")
	}
	ctx := context.Background()
	directory := t.TempDir()
	for _, name := range []string{"global.yaml", "database-encrypt-demo.yaml"} {
		data, err := os.ReadFile("../../example/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "database-encrypt-demo.yaml" {
			data = []byte(strings.ReplaceAll(string(data), "127.0.0.1:3306", backend))
		}
		if err := os.WriteFile(directory+"/"+name, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runner := cluster.New(directory)
	if err := runner.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	codec, err := crypto.New("AES_LIKE", map[string]string{"aes-key-value": "0123456789abcdef", "digest-algorithm-name": "SHA-1", "key-id": "1"})
	if err != nil {
		t.Fatal(err)
	}
	state := runner.Current.Load()
	state.DB["demo"].Tables["jm_audit_people"] = &config.Table{
		Columns:  map[string]*config.Column{"phone": {Name: "phone", Physical: "phone", Codec: codec, Like: true}},
		Physical: map[string]*config.Column{"phone": {Name: "phone", Physical: "phone", Codec: codec, Like: true}},
		Primary:  []string{"id"},
	}
	state.DB["demo"].Tables["jm_audit_auto"] = &config.Table{
		Columns:  map[string]*config.Column{"phone": {Name: "phone", Physical: "phone", Codec: codec, Like: true}},
		Physical: map[string]*config.Column{"phone": {Name: "phone", Physical: "phone", Codec: codec, Like: true}},
		Primary:  []string{"id"},
	}
	writer, err := audit.NewDatabaseWriter(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	runner.DBAudit = writer
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- (mysql.Frontend{
			Runtime: runner, Drain: 100 * time.Millisecond,
			LicenseCheck: func() error { return nil },
		}).Serve(serveCtx, listener)
	}()
	defer func() {
		cancel()
		<-done
	}()
	direct, err := sql.Open("mysql", "jm:jm_demo@tcp("+backend+")/physical")
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Close()
	if _, err := direct.Exec("DROP TABLE IF EXISTS jm_audit_people"); err != nil {
		t.Fatal(err)
	}
	if _, err := direct.Exec("CREATE TABLE jm_audit_people(id BIGINT PRIMARY KEY, phone VARCHAR(4000), note VARCHAR(4000))"); err != nil {
		t.Fatal(err)
	}
	if _, err := direct.Exec("DROP TABLE IF EXISTS jm_audit_auto"); err != nil {
		t.Fatal(err)
	}
	if _, err := direct.Exec("CREATE TABLE jm_audit_auto(id BIGINT AUTO_INCREMENT PRIMARY KEY, phone VARCHAR(4000))"); err != nil {
		t.Fatal(err)
	}
	proxy, err := sql.Open("mysql", "demo:demo_local_only@tcp("+listener.Addr().String()+")/demo")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	statement, err := proxy.Prepare("INSERT INTO jm_audit_people(id,phone,note) VALUES(?,?,?)")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{42042, 42043} {
		if _, err := statement.Exec(id, "19900001111", "审计记录"); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := proxy.Exec("UPDATE jm_audit_people SET phone='19900001111' WHERE id=42042"); err != nil {
			t.Fatal(err)
		}
	}
	for _, phone := range []string{"19900001111", "19900002222"} {
		if _, err := proxy.Exec("INSERT INTO jm_audit_auto(phone) VALUES(?)", phone); err != nil {
			t.Fatal(err)
		}
	}
	var firstAutoID int64
	if err := proxy.QueryRow("SELECT id FROM jm_audit_auto ORDER BY id LIMIT 1").Scan(&firstAutoID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := proxy.Exec("UPDATE jm_audit_auto SET phone='19900001111' WHERE id=?", firstAutoID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := proxy.Exec("UPDATE jm_audit_auto SET phone='19900003333' WHERE id=?", firstAutoID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := proxy.Exec("UPDATE jm_audit_auto SET phone='19900004444' WHERE id>0"); err != nil {
			t.Fatal(err)
		}
	}
	var phone string
	if err := proxy.QueryRow("SELECT phone FROM jm_audit_people WHERE id=42042").Scan(&phone); err != nil || phone != "19900001111" {
		t.Fatalf("decrypt: %q %v", phone, err)
	}
	statement.Close()
	proxy.Close()
	writer.Close()
	runner.DBAudit = nil

	auditDB, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer auditDB.Close()
	var sqlCount int
	if err := auditDB.QueryRow("SELECT COUNT(*) FROM jm_sql_audit a JOIN jm_sql_audit_content c ON c.audit_id=a.id WHERE c.original_sql LIKE '%jm_audit_people%' AND c.executed_sql LIKE '%jm_audit_people%'").Scan(&sqlCount); err != nil {
		t.Fatal(err)
	}
	if sqlCount < 5 {
		t.Fatalf("sql audit records: %d", sqlCount)
	}
	var executed string
	if err := auditDB.QueryRow("SELECT c.executed_sql FROM jm_sql_audit a JOIN jm_sql_audit_content c ON c.audit_id=a.id WHERE a.command='COM_STMT_EXECUTE' AND c.original_sql LIKE 'INSERT INTO jm_audit_people%' ORDER BY a.id LIMIT 1").Scan(&executed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(executed, "?") || !strings.Contains(executed, "42042") || !strings.Contains(executed, "|^|") {
		t.Fatalf("prepared SQL was not rendered with executed values: %s", executed)
	}
	var primary42, primary43, plain, cipher string
	if err := auditDB.QueryRow("SELECT primary_key,plain_value,cipher_value FROM jm_encrypt_audit WHERE database_name='demo' AND table_name='jm_audit_people' AND primary_key LIKE '%42042%' LIMIT 1").Scan(&primary42, &plain, &cipher); err != nil {
		t.Fatal(err)
	}
	key := os.Getenv("JM_AUDIT_ENCRYPTION_KEY")
	decryptedPlain, plainErr := audit.DecryptAuditValue(key, plain)
	decryptedCipher, cipherErr := audit.DecryptAuditValue(key, cipher)
	if plainErr != nil || cipherErr != nil || !strings.HasPrefix(plain, "enc:v1:") || decryptedPlain != "19900001111" || !strings.Contains(decryptedCipher, "|^|") || !strings.Contains(primary42, "42042") {
		t.Fatalf("encryption audit row: %q %q %q", primary42, plain, cipher)
	}
	if err := auditDB.QueryRow("SELECT primary_key FROM jm_encrypt_audit WHERE database_name='demo' AND table_name='jm_audit_people' AND primary_key LIKE '%42043%' LIMIT 1").Scan(&primary43); err != nil {
		t.Fatal(err)
	}
	var pairs int
	if err := auditDB.QueryRow("SELECT COUNT(*) FROM jm_encrypt_audit WHERE database_name='demo' AND table_name='jm_audit_people'").Scan(&pairs); err != nil {
		t.Fatal(err)
	}
	if pairs != 2 {
		rows, _ := auditDB.Query("SELECT primary_key,operation,value_hash FROM jm_encrypt_audit WHERE database_name='demo' AND table_name='jm_audit_people' ORDER BY id")
		defer rows.Close()
		var details []string
		for rows.Next() {
			var primary, operation, hash string
			_ = rows.Scan(&primary, &operation, &hash)
			details = append(details, primary+":"+operation+":"+hash)
		}
		t.Fatalf("expected one deduplicated record per primary key, got %d: %v", pairs, details)
	}
	var autoRecords, emptyAutoKeys int
	if err := auditDB.QueryRow("SELECT COUNT(*),COALESCE(SUM(primary_key=''),0) FROM jm_encrypt_audit WHERE database_name='demo' AND table_name='jm_audit_auto'").Scan(&autoRecords, &emptyAutoKeys); err != nil {
		t.Fatal(err)
	}
	if autoRecords != 5 || emptyAutoKeys != 0 {
		rows, _ := auditDB.Query("SELECT primary_key,operation,value_hash FROM jm_encrypt_audit WHERE database_name='demo' AND table_name='jm_audit_auto' ORDER BY id")
		defer rows.Close()
		var details []string
		for rows.Next() {
			var primary, operation, hash string
			_ = rows.Scan(&primary, &operation, &hash)
			details = append(details, primary+":"+operation+":"+hash)
		}
		rows.Close()
		sqlRows, _ := auditDB.Query("SELECT c.original_sql,c.executed_sql,a.success,a.error_message FROM jm_sql_audit a JOIN jm_sql_audit_content c ON c.audit_id=a.id WHERE c.original_sql LIKE '%jm_audit_auto%' ORDER BY a.id")
		defer sqlRows.Close()
		var statements []string
		for sqlRows.Next() {
			var original, executed, errorMessage string
			var success bool
			_ = sqlRows.Scan(&original, &executed, &success, &errorMessage)
			statements = append(statements, original+" => "+executed+" success="+strconv.FormatBool(success)+" error="+errorMessage)
		}
		t.Fatalf("auto-increment audit records=%d empty primary keys=%d: %v SQL=%v", autoRecords, emptyAutoKeys, details, statements)
	}
}
