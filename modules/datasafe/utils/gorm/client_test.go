package gorm

import (
	goMysql "github.com/go-sql-driver/mysql"
	gormLog "gorm.io/gorm/logger"
	"net/url"
	"strings"
	"testing"
)

func TestDataSafeGormLogLevel(t *testing.T) {
	t.Setenv("JM_DATASAFE_GORM_LOG_LEVEL", "")
	if level := dataSafeGormLogLevel(); level != gormLog.Warn {
		t.Fatalf("default log level = %v, want Warn", level)
	}
	t.Setenv("JM_DATASAFE_GORM_LOG_LEVEL", "debug")
	if level := dataSafeGormLogLevel(); level != gormLog.Info {
		t.Fatalf("debug log level = %v, want Info", level)
	}
	t.Setenv("JM_DATASAFE_GORM_LOG_LEVEL", "silent")
	if level := dataSafeGormLogLevel(); level != gormLog.Silent {
		t.Fatalf("silent log level = %v, want Silent", level)
	}
}

func TestBuildPostgresDSN(t *testing.T) {
	dsn := BuildPostgresDSN("jm_backend", "p@ss/word", "pg.internal", 5432, "orders", "tenant_a", "10s", "/etc/ssl/pg-ca.pem")
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "postgres" || parsed.Host != "pg.internal:5432" || parsed.Path != "/orders" {
		t.Fatalf("PostgreSQL DSN = %q", dsn)
	}
	if password, _ := parsed.User.Password(); parsed.User.Username() != "jm_backend" || password != "p@ss/word" {
		t.Fatalf("PostgreSQL credentials were not escaped: %q", dsn)
	}
	query := parsed.Query()
	if query.Get("search_path") != "tenant_a" || query.Get("sslmode") != "verify-full" ||
		query.Get("sslrootcert") != "/etc/ssl/pg-ca.pem" || query.Get("connect_timeout") != "10" {
		t.Fatalf("PostgreSQL DSN parameters = %v", query)
	}
	plain := BuildPostgresDSN("user", "password", "127.0.0.1", 5432, "orders", "", "10s", "")
	plainURL, err := url.Parse(plain)
	if err != nil || plainURL.Query().Get("sslmode") != "disable" || plainURL.Query().Get("search_path") != "public" {
		t.Fatalf("PostgreSQL default DSN = %q, %v", plain, err)
	}
	mtls := BuildPostgresDSNWithOptions(
		"user", "password", "127.0.0.1", 5432, "orders", "public", "10s",
		"verify-ca", "/ca.crt", "/client.crt", "/client.key",
	)
	mtlsURL, err := url.Parse(mtls)
	if err != nil {
		t.Fatal(err)
	}
	query = mtlsURL.Query()
	if query.Get("sslmode") != "verify-ca" || query.Get("sslrootcert") != "/ca.crt" ||
		query.Get("sslcert") != "/client.crt" || query.Get("sslkey") != "/client.key" {
		t.Fatalf("PostgreSQL mTLS DSN = %v", query)
	}
}

func TestDriverName(t *testing.T) {
	tests := map[string]string{
		"mysql":      "mysql",
		"mariadb":    "mysql",
		"postgresql": "pgx",
		"postgres":   "pgx",
		"sqlserver":  "sqlserver",
		"mssql":      "sqlserver",
		"oracle":     "oracle",
		"sqlite":     "sqlite",
		"sqlite3":    "sqlite",
	}
	for databaseType, expected := range tests {
		t.Run(databaseType, func(t *testing.T) {
			actual, err := testDriverName(databaseType)
			if err != nil {
				t.Fatalf("testDriverName returned an error: %v", err)
			}
			if actual != expected {
				t.Fatalf("unexpected driver name: got %q, want %q", actual, expected)
			}
		})
	}
}

func TestSqlDriverWithSQLite(t *testing.T) {
	if err := TestSqlDriver("sqlite", ":memory:"); err != nil {
		t.Fatalf("SQLite connection test failed: %v", err)
	}
}

func TestSqlDriverRejectsUnsupportedDatabase(t *testing.T) {
	if err := TestSqlDriver("unknown", ""); err == nil {
		t.Fatal("expected unsupported database type to return an error")
	}
}

func TestEnsureMysqlDatabaseRejectsInvalidArgumentsBeforeConnecting(t *testing.T) {
	if err := EnsureMysqlDatabase("invalid dsn", "ss_config"); err == nil {
		t.Fatal("expected an invalid server DSN to be rejected")
	}

	serverDSN := BuildMysqlDSN("user", "password", "127.0.0.1", 3306, "", "1s", "")
	if err := EnsureMysqlDatabase(serverDSN, ""); err == nil {
		t.Fatal("expected an empty database name to be rejected")
	}
	if err := EnsureMysqlDatabase(serverDSN, strings.Repeat("a", 65)); err == nil {
		t.Fatal("expected an oversized database name to be rejected")
	}
	selectedDSN := BuildMysqlDSN("user", "password", "127.0.0.1", 3306, "ss_config", "1s", "")
	if err := EnsureMysqlDatabase(selectedDSN, "ss_config"); err == nil {
		t.Fatal("expected a server DSN that already selects a database to be rejected")
	}
}

func TestMysqlDDLTimeouts(t *testing.T) {
	dsn := BuildMysqlDSN("user", "password", "127.0.0.1", 3306, "srun4k", "10s", "")
	cfg, err := goMysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse DSN: %v", err)
	}
	cfg.ReadTimeout = ddlOperationTimeout
	cfg.WriteTimeout = ddlOperationTimeout
	actual, err := goMysql.ParseDSN(cfg.FormatDSN())
	if err != nil {
		t.Fatalf("parse DDL DSN: %v", err)
	}
	if actual.ReadTimeout != ddlOperationTimeout || actual.WriteTimeout != ddlOperationTimeout {
		t.Fatalf("unexpected DDL timeouts: read=%s write=%s", actual.ReadTimeout, actual.WriteTimeout)
	}
}
