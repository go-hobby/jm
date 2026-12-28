package audit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"data-safe/pkg/clickhouse"
)

func TestEnsureClickHouseSQLAuditCreatesDatabaseBeforeTable(t *testing.T) {
	var queries []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		query := request.URL.Query().Get("query")
		queries = append(queries, query)
		if strings.Contains(query, "system.databases") {
			_, _ = writer.Write([]byte("0\n"))
			return
		}
		_, _ = writer.Write([]byte("OK\n"))
	}))
	defer server.Close()
	client, err := clickhouse.New(clickhouse.Config{
		URL: server.URL, Database: "jm_audit",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureClickHouseSQLAuditTable(context.Background(), client, 7); err != nil {
		t.Fatal(err)
	}
	if len(queries) != 4 {
		t.Fatalf("queries = %#v", queries)
	}
	if queries[0] != "SELECT count() FROM system.databases WHERE name = {database:String} FORMAT TabSeparated" {
		t.Fatalf("database check = %q", queries[0])
	}
	if queries[1] != "CREATE DATABASE IF NOT EXISTS `jm_audit`" {
		t.Fatalf("database create = %q", queries[1])
	}
	if !strings.HasPrefix(queries[2], "CREATE TABLE IF NOT EXISTS `jm_audit`.`jm_sql_audit`") {
		t.Fatalf("table create = %q", queries[2])
	}
	if queries[3] != "ALTER TABLE `jm_audit`.`jm_sql_audit` MODIFY TTL created_at + INTERVAL 7 DAY DELETE" {
		t.Fatalf("ttl update = %q", queries[3])
	}
}
