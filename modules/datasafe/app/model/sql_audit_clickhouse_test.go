package model

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"data-safe/pkg/clickhouse"
)

func TestClickHouseAuditFilterBuilder(t *testing.T) {
	t.Setenv("JM_AUDIT_SQL_ENCRYPTION", "true")
	where, params := clickHouseAuditFilters("failed", "billing", "update", false)
	for _, fragment := range []string{"technical = 0", "operation = {operation:String}", "success = 0", "positionCaseInsensitive"} {
		if !strings.Contains(where, fragment) {
			t.Fatalf("where %q missing %q", where, fragment)
		}
	}
	if params["operation"] != "UPDATE" || params["search"] != "billing" {
		t.Fatalf("params = %#v", params)
	}
	if strings.Contains(where, "original_sql") || strings.Contains(where, "executed_sql") {
		t.Fatalf("encrypted SQL content must not be searched: %s", where)
	}
}

func TestClickHouseAuditReaderListAndTransaction(t *testing.T) {
	t.Cleanup(clickhouse.ResetRuntimeConfigForTest)
	var queries []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		query := request.URL.Query().Get("query")
		queries = append(queries, query)
		switch {
		case strings.Contains(query, "SELECT count()"):
			_, _ = writer.Write([]byte("{\"count\":1}\n"))
		default:
			row := clickHouseAuditRow{
				ID: 42, CreatedAt: "2026-12-27 03:00:00.123456", Username: "app",
				ClientIP: "127.0.0.1", DatabaseName: "srun4k", Command: "COM_QUERY",
				Operation: "QUERY", OriginalSQL: "SELECT 1", ExecutedSQL: "SELECT 1",
				Success: 1, DurationUS: 123, ProcessName: "billing", CallerPID: 4321,
			}
			_ = json.NewEncoder(writer).Encode(row)
		}
	}))
	defer server.Close()
	clickhouse.SetRuntimeConfig(clickhouse.Config{URL: server.URL, Database: "jm_audit", Username: "jm_audit"})
	t.Setenv("JM_AUDIT_SQL_ENCRYPTION", "false")

	rows, total, err := SQLAuditRecord{}.List(1, 10, "", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(rows) != 1 || rows[0].ID != 42 || !rows[0].Success || rows[0].CallerPID != 4321 {
		t.Fatalf("rows=%+v total=%d", rows, total)
	}
	if len(queries) != 2 || !strings.Contains(queries[1], "ORDER BY id DESC") {
		t.Fatalf("queries = %#v", queries)
	}
	transaction, err := SQLAuditRecord{}.ListTransaction("tx-demo", 100)
	if err != nil || len(transaction) != 1 || transaction[0].TransactionID != "" {
		t.Fatalf("transaction=%+v err=%v", transaction, err)
	}
}
