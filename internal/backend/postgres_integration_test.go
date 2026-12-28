package backend

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-hobby/jm/internal/config"
)

// TestPostgresPoolReuse is opt-in. Set JM_TEST_POSTGRES_ADDR,
// JM_TEST_POSTGRES_USER, JM_TEST_POSTGRES_PASSWORD and
// JM_TEST_POSTGRES_DATABASE to run it.
func TestPostgresPoolReuse(t *testing.T) {
	address := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_ADDR"))
	if address == "" {
		t.Skip("requires JM_TEST_POSTGRES_ADDR")
	}
	password := os.Getenv("JM_TEST_POSTGRES_PASSWORD")
	if password == "" {
		password = "jm_test"
	}
	database := os.Getenv("JM_TEST_POSTGRES_DATABASE")
	if database == "" {
		database = "jm_test"
	}
	user := os.Getenv("JM_TEST_POSTGRES_USER")
	if user == "" {
		user = "jm"
	}
	pool := New(config.Source{
		Type: "postgres", Address: address, Database: database, Schema: "public",
		Username: user, Password: password, Max: 1, Timeout: 5000, SSLMode: "disable",
	})
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, err := pool.AcquirePostgres(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Exec(ctx, "SET search_path TO pg_catalog"); err != nil {
		t.Fatal(err)
	}
	// Pool reuse must restore schema and string-escaping settings.
	pool.ReleasePostgres(first, true)
	second, err := pool.AcquirePostgres(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Fatal("clean PostgreSQL connection was not reused")
	}
	var searchPath, standardStrings string
	if err := second.QueryRow(ctx, "SHOW search_path").Scan(&searchPath); err != nil {
		t.Fatal(err)
	}
	if err := second.QueryRow(ctx, "SHOW standard_conforming_strings").Scan(&standardStrings); err != nil {
		t.Fatal(err)
	}
	if searchPath != "public" || standardStrings != "off" {
		t.Fatalf("reset PostgreSQL settings: search_path=%q standard_conforming_strings=%q", searchPath, standardStrings)
	}
	pool.ReleasePostgres(second, true)
}

// TestPostgresTLSBackend is opt-in. Set JM_TEST_POSTGRES_TLS_ADDR,
// JM_TEST_POSTGRES_TLS_CA, JM_TEST_POSTGRES_TLS_USER,
// JM_TEST_POSTGRES_TLS_PASSWORD and JM_TEST_POSTGRES_TLS_DATABASE.
func TestPostgresTLSBackend(t *testing.T) {
	address := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_TLS_ADDR"))
	if address == "" {
		t.Skip("requires JM_TEST_POSTGRES_TLS_ADDR")
	}
	caPath := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_TLS_CA"))
	if caPath == "" {
		t.Fatal("JM_TEST_POSTGRES_TLS_CA is required")
	}
	user := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_TLS_USER"))
	if user == "" {
		user = "jm"
	}
	password := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_TLS_PASSWORD"))
	if password == "" {
		password = "jm_tls"
	}
	database := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_TLS_DATABASE"))
	if database == "" {
		database = "jm_tls"
	}
	pool := New(config.Source{
		Type: "postgres", Address: address, Database: database, Schema: "public",
		Username: user, Password: password, Max: 1, Timeout: 5000,
		TLS: true, SSLMode: "verify-full", CAPath: caPath,
	})
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	connection, err := pool.AcquirePostgres(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var encrypted bool
	if err := connection.QueryRow(ctx, "SELECT ssl FROM pg_stat_ssl WHERE pid = pg_backend_pid()").Scan(&encrypted); err != nil {
		t.Fatal(err)
	}
	if !encrypted {
		t.Fatal("PostgreSQL backend connection is not TLS encrypted")
	}
	pool.ReleasePostgres(connection, true)
}
