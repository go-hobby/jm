package api

import (
	"bytes"
	"context"
	"data-safe/app/global/consts"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestClassifySQL(t *testing.T) {
	acceptable := []struct {
		sql     string
		action  sqlAction
		command string
	}{
		{"SELECT 1", sqlActionQuery, "SELECT"},
		{"/* not allowed */", "", ""},
		{"SELECT 'drop table; -- still text' AS note", sqlActionQuery, "SELECT"},
		{"SELECT `update`, `delete` FROM users", sqlActionQuery, "SELECT"},
		{"SHOW TABLES", sqlActionQuery, "SHOW"},
		{"SHOW CREATE TABLE users", sqlActionQuery, "SHOW"},
		{"DESCRIBE users", sqlActionQuery, "DESCRIBE"},
		{"EXPLAIN SELECT * FROM users", sqlActionQuery, "EXPLAIN"},
		{"UPDATE users SET email = 'a@example.com' WHERE id = 1", sqlActionWrite, "UPDATE"},
		{"DELETE FROM users WHERE id = 1;", sqlActionWrite, "DELETE"},
		{"INSERT INTO users(name) VALUES ('a')", sqlActionWrite, "INSERT"},
	}
	for _, test := range acceptable[:1] {
		action, command, err := classifySQL(test.sql)
		if err != nil || action != test.action || command != test.command {
			t.Errorf("classifySQL(%q) = %q/%q/%v", test.sql, action, command, err)
		}
	}
	for _, test := range acceptable[1:] {
		if strings.HasPrefix(test.sql, "/* not allowed") {
			if _, _, err := classifySQL(test.sql); err == nil {
				t.Errorf("accepted comment-only SQL %q", test.sql)
			}
			continue
		}
		action, command, err := classifySQL(test.sql)
		if err != nil || action != test.action || command != test.command {
			t.Errorf("classifySQL(%q) = %q/%q/%v", test.sql, action, command, err)
		}
	}

	rejected := []string{
		"",
		"SELECT 1; DROP TABLE users",
		"SELECT 1;;",
		"SELECT 1 -- trailing comment",
		"SELECT /* inline comment */ 1",
		"SELECT 'unterminated",
		"DROP TABLE users",
		"ALTER TABLE users ADD COLUMN x int",
		"TRUNCATE TABLE users",
		"GRANT ALL ON *.* TO someone",
		"CALL dangerous_procedure()",
		"SELECT * INTO OUTFILE '/tmp/leak' FROM users",
		"SELECT LOAD_FILE('/etc/passwd')",
		"SELECT * FROM users FOR UPDATE",
		"WITH chosen AS (SELECT 1) SELECT * FROM chosen",
	}
	for _, sqlText := range rejected {
		if _, _, err := classifySQL(sqlText); err == nil {
			t.Errorf("classifySQL accepted %q", sqlText)
		}
	}
}

func TestSQLExecRequiresWriteConfirmationBeforeOpeningDatabase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/admin/sqlAudit/exec",
		bytes.NewBufferString(`{"data_source_id":1,"sql":"UPDATE users SET name='x'","confirm_write":false}`))
	c.Request.Header.Set("Content-Type", "application/json")
	(&SQLAudit{}).Exec(c)

	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Code != consts.ValidatorParamsCheckFailCode || !strings.Contains(payload.Msg, "二次确认") {
		t.Fatalf("unexpected response: %s", recorder.Body.String())
	}
}

func TestExecuteSQLQueryRowsAndTruncation(t *testing.T) {
	gdb := openReportControllerTestDB(t)
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`CREATE TABLE exec_items (id INTEGER PRIMARY KEY, name TEXT, payload BLOB)`); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`INSERT INTO exec_items(id,name,payload) VALUES(1,'alpha','abc'),(2,'beta',X'00ff')`); err != nil {
		t.Fatal(err)
	}
	result, err := executeSQL(context.Background(), sqlDB, "SELECT id, name, payload FROM exec_items ORDER BY id", sqlActionQuery, "SELECT")
	if err != nil {
		t.Fatal(err)
	}
	if result.Command != "SELECT" || result.Action != sqlActionQuery || result.RowCount != 2 || len(result.Rows) != 2 || len(result.Columns) != 3 {
		t.Fatalf("unexpected query result: %+v", result)
	}
	if result.Rows[0][1] != "alpha" || result.Rows[1][2] != "0x00ff" || result.Truncated {
		t.Fatalf("unexpected normalized values: %#v truncated=%v", result.Rows, result.Truncated)
	}

	if _, err := sqlDB.Exec(`INSERT INTO exec_items(id,name,payload) VALUES(3, ?, NULL)`, strings.Repeat("x", maxSQLExecCellBytes+100)); err != nil {
		t.Fatal(err)
	}
	result, err = executeSQL(context.Background(), sqlDB, "SELECT name FROM exec_items WHERE id=3", sqlActionQuery, "SELECT")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated || len(result.Rows[0][0].(string)) > maxSQLExecCellBytes+len("…") {
		t.Fatalf("large cell was not truncated: truncated=%v length=%d", result.Truncated, len(result.Rows[0][0].(string)))
	}

	result, err = executeSQL(context.Background(), sqlDB, "WITH RECURSIVE seq(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM seq WHERE x<205) SELECT x FROM seq", sqlActionQuery, "SELECT")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated || result.RowCount != maxSQLExecResultRows || len(result.Rows) != maxSQLExecResultRows {
		t.Fatalf("row limit was not enforced: count=%d truncated=%v", result.RowCount, result.Truncated)
	}
}

func TestExecuteSQLWritesReportAffectedRowsAndInsertID(t *testing.T) {
	gdb := openReportControllerTestDB(t)
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(`CREATE TABLE write_items (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT)`); err != nil {
		t.Fatal(err)
	}
	inserted, err := executeSQL(context.Background(), sqlDB, "INSERT INTO write_items(name) VALUES ('first')", sqlActionWrite, "INSERT")
	if err != nil {
		t.Fatal(err)
	}
	if inserted.AffectedRows != 1 || inserted.LastInsertID != 1 {
		t.Fatalf("insert result: %+v", inserted)
	}
	updated, err := executeSQL(context.Background(), sqlDB, "UPDATE write_items SET name='changed' WHERE id=1", sqlActionWrite, "UPDATE")
	if err != nil || updated.AffectedRows != 1 {
		t.Fatalf("update result: %+v err=%v", updated, err)
	}
	deleted, err := executeSQL(context.Background(), sqlDB, "DELETE FROM write_items WHERE id=1", sqlActionWrite, "DELETE")
	if err != nil || deleted.AffectedRows != 1 {
		t.Fatalf("delete result: %+v err=%v", deleted, err)
	}
}
