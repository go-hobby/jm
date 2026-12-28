package gorm

import (
	"net/url"
	"strings"
	"testing"
)

func TestBuildDataSafePostgresControlDSN(t *testing.T) {
	dsn, err := BuildDataSafeControlDSN(map[string]string{
		"dbtype":            "postgresql",
		"username":          "jm_control",
		"password":          "p@ss/word",
		"hostname":          "pg.internal",
		"port":              "5432",
		"dbname":            "ss_config",
		"schema":            "control",
		"postgres_ssl_mode": "verify-full",
		"mysql_tls_ca_file": "/etc/jm/tls/pg-ca.crt",
		"postgres_ssl_cert": "/etc/jm/tls/control.crt",
		"postgres_ssl_key":  "/etc/jm/tls/control.key",
	})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "postgres" || parsed.Host != "pg.internal:5432" || parsed.Path != "/ss_config" {
		t.Fatalf("PostgreSQL control DSN = %q", dsn)
	}
	for key, want := range map[string]string{
		"search_path": "control",
		"sslmode":     "verify-full",
		"sslrootcert": "/etc/jm/tls/pg-ca.crt",
		"sslcert":     "/etc/jm/tls/control.crt",
		"sslkey":      "/etc/jm/tls/control.key",
	} {
		if got := parsed.Query().Get(key); got != want {
			t.Fatalf("PostgreSQL control DSN %s = %q, want %q", key, got, want)
		}
	}
}

func TestBuildDataSafeControlDSNKeepsMySQLDefault(t *testing.T) {
	dsn, err := BuildDataSafeControlDSN(map[string]string{
		"username": "icc", "password": "secret", "hostname": "127.0.0.1",
		"port": "3506", "dbname": "ss_config",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dsn, "@tcp(127.0.0.1:3506)/ss_config") ||
		!strings.Contains(dsn, "charset=utf8mb4") {
		t.Fatalf("MySQL control DSN = %q", dsn)
	}
}
