package clickhouse

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientQueryAndInsert(t *testing.T) {
	var requests []string
	var bodies []string
	var asyncSettings []map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		requests = append(requests, request.URL.Query().Get("query")+"|user="+request.Header.Get("X-ClickHouse-User")+"|key="+request.Header.Get("X-ClickHouse-Key"))
		bodies = append(bodies, string(body))
		if strings.HasPrefix(request.URL.Query().Get("query"), "INSERT") {
			values := request.URL.Query()
			asyncSettings = append(asyncSettings, map[string]string{
				"async_insert":                           values.Get("async_insert"),
				"wait_for_async_insert":                  values.Get("wait_for_async_insert"),
				"async_insert_busy_timeout_ms":           values.Get("async_insert_busy_timeout_ms"),
				"async_insert_use_adaptive_busy_timeout": values.Get("async_insert_use_adaptive_busy_timeout"),
				"async_insert_max_data_size":             values.Get("async_insert_max_data_size"),
			})
		}
		if strings.HasPrefix(request.URL.Query().Get("query"), "SELECT 1") {
			_, _ = writer.Write([]byte("1\n"))
			return
		}
		_, _ = writer.Write([]byte("ok\n"))
	}))
	defer server.Close()

	client, err := New(Config{
		URL: server.URL, Database: "jm_audit", Username: "writer", Password: "secret", Timeout: 2_000_000_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := client.InsertJSONEachRow(context.Background(), "jm_sql_audit", nil, []byte("{\"id\":1}\n")); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 2 {
		t.Fatalf("requests = %#v", requests)
	}
	if requests[0] != "SELECT 1 FORMAT TabSeparated|user=writer|key=secret" {
		t.Fatalf("unexpected ping request %q", requests[0])
	}
	if !strings.Contains(requests[1], "INSERT INTO `jm_audit`.`jm_sql_audit` FORMAT JSONEachRow") {
		t.Fatalf("unexpected insert request %q", requests[1])
	}
	if bodies[1] != "{\"id\":1}\n" {
		t.Fatalf("insert body = %q", bodies[1])
	}
	if len(asyncSettings) != 1 || asyncSettings[0]["async_insert"] != "1" ||
		asyncSettings[0]["wait_for_async_insert"] != "1" ||
		asyncSettings[0]["async_insert_busy_timeout_ms"] != "20" ||
		asyncSettings[0]["async_insert_use_adaptive_busy_timeout"] != "0" ||
		asyncSettings[0]["async_insert_max_data_size"] != "10485760" {
		t.Fatalf("async insert settings = %#v", asyncSettings)
	}
}

func TestClientReportsHTTPFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "Code: 999. authentication failed", http.StatusForbidden)
	}))
	defer server.Close()
	client, err := New(Config{URL: server.URL, Database: "jm_audit"})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Ping(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestEnsureDatabaseSkipsExistingDatabase(t *testing.T) {
	var queries []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		queries = append(queries, request.URL.Query().Get("query"))
		if request.URL.Query().Get("param_database") != "jm_audit" {
			t.Fatalf("param_database = %q", request.URL.Query().Get("param_database"))
		}
		_, _ = writer.Write([]byte("1\n"))
	}))
	defer server.Close()
	client, err := New(Config{URL: server.URL, Database: "jm_audit"})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.EnsureDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(queries) != 1 || !strings.Contains(queries[0], "system.databases") {
		t.Fatalf("queries = %#v", queries)
	}
}

func TestEnsureDatabaseCreatesMissingDatabase(t *testing.T) {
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
	client, err := New(Config{URL: server.URL, Database: "jm_audit"})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.EnsureDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(queries) != 2 || queries[1] != "CREATE DATABASE IF NOT EXISTS `jm_audit`" {
		t.Fatalf("queries = %#v", queries)
	}
}

func TestEnsureDatabaseReportsCreateFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if strings.Contains(request.URL.Query().Get("query"), "system.databases") {
			_, _ = writer.Write([]byte("0\n"))
			return
		}
		http.Error(writer, "Code: 497. Not enough privileges", http.StatusForbidden)
	}))
	defer server.Close()
	client, err := New(Config{URL: server.URL, Database: "jm_audit"})
	if err != nil {
		t.Fatal(err)
	}
	err = client.EnsureDatabase(context.Background())
	if err == nil || !strings.Contains(err.Error(), `create ClickHouse audit database "jm_audit"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestActiveConfigUsesRuntimeSetting(t *testing.T) {
	t.Cleanup(ResetRuntimeConfigForTest)
	t.Setenv(EnvURL, "http://env:8123")
	SetRuntimeConfig(Config{Database: "jm_audit"})
	if ActiveConfig().Enabled() {
		t.Fatal("runtime MySQL setting must override ClickHouse environment")
	}
	SetRuntimeConfig(Config{URL: "http://runtime:8123", Database: "audit"})
	if ActiveConfig().URL != "http://runtime:8123" {
		t.Fatalf("active config = %+v", ActiveConfig())
	}
}

func TestConfigRejectsInvalidURLAndDatabase(t *testing.T) {
	for _, config := range []Config{
		{URL: "clickhouse:9000", Database: "jm_audit"},
		{URL: "http://127.0.0.1:8123", Database: "bad-name"},
	} {
		if err := config.Validate(); err == nil {
			t.Fatalf("config %+v should fail", config)
		}
	}
}
