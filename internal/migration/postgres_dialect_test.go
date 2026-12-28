package migration

import (
	"database/sql"
	"net/url"
	"strings"
	"testing"

	"github.com/go-hobby/jm/internal/config"
)

func TestPostgresMigrationDialect(t *testing.T) {
	dialect := dialectFor(config.Source{Type: "postgres"})
	if got := dialect.quoteIdentifier("pg_demo_users"); got != `"pg_demo_users"` {
		t.Fatalf("PostgreSQL identifier = %q", got)
	}
	if got := dialect.qualified("public", "pg_demo_users"); got != `"public"."pg_demo_users"` {
		t.Fatalf("PostgreSQL qualified table = %q", got)
	}
	if got := dialect.quotedList([]string{"id", "phone"}); got != `"id","phone"` {
		t.Fatalf("PostgreSQL column list = %q", got)
	}
	if got := dialect.placeholder(2); got != "$2" {
		t.Fatalf("PostgreSQL placeholder = %q", got)
	}

	mysql := dialectFor(config.Source{Type: "mysql"})
	if got := mysql.qualified("physical", "users"); got != "`physical`.`users`" {
		t.Fatalf("MySQL qualified table = %q", got)
	}
	if got := mysql.placeholder(2); got != "?" {
		t.Fatalf("MySQL placeholder = %q", got)
	}
}

func TestPostgresMigrationDataSourceUsesNativeDSN(t *testing.T) {
	dsn, err := dataSource(config.Source{
		Type: "postgres", Address: "pg.internal:5432", Database: "jm_test",
		Schema: "public", Username: "jm_test", Password: "p@ss/word",
		SSLMode: "disable",
	})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "postgres" || parsed.Path != "/jm_test" ||
		parsed.Query().Get("search_path") != "public" ||
		parsed.Query().Get("sslmode") != "disable" {
		t.Fatalf("PostgreSQL migration DSN = %q", dsn)
	}
}

func TestPostgresCiphertextCapacity(t *testing.T) {
	if err := validateCiphertextColumnCapacity(
		"character varying", "character varying(320)",
		sql.NullInt64{Int64: 320, Valid: true}, 100,
	); err != nil {
		t.Fatalf("PostgreSQL character varying capacity: %v", err)
	}
	if err := validateCiphertextColumnCapacity(
		"character varying", "character varying(16)",
		sql.NullInt64{Int64: 16, Valid: true}, 100,
	); err == nil || !strings.Contains(err.Error(), "requires 100 characters") {
		t.Fatalf("short PostgreSQL character varying error = %v", err)
	}
}
