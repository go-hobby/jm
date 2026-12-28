package model

import (
	"net/url"
	"testing"
)

func TestNormalizePostgreSQLAuditStorage(t *testing.T) {
	for input, want := range map[string]string{
		"postgres": "postgresql", "postgresql": "postgresql", "pgsql": "postgresql",
		"pg": "postgresql", "clickhouse": "clickhouse", "mysql": "mysql", "": "mysql",
	} {
		if got := NormalizeSQLAuditStorage(input); got != want {
			t.Errorf("NormalizeSQLAuditStorage(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestPostgreSQLAuditDSN(t *testing.T) {
	setting := CnfProxySettingModel{
		PostgreSQLAuditHost:     "pg-audit.internal",
		PostgreSQLAuditPort:     5433,
		PostgreSQLAuditDatabase: "jm_audit",
		PostgreSQLAuditSchema:   "audit",
		PostgreSQLAuditUsername: "audit_writer",
		PostgreSQLAuditPassword: "p@ss/word",
		PostgreSQLAuditSSLMode:  "verify-full",
		PostgreSQLAuditCAPath:   "/etc/jm/tls/pg-ca.crt",
	}
	dsn, err := setting.PostgresAuditDSN()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "postgres" || parsed.Host != "pg-audit.internal:5433" || parsed.Path != "/jm_audit" {
		t.Fatalf("PostgreSQL audit DSN = %q", dsn)
	}
	for key, want := range map[string]string{
		"search_path": "audit", "sslmode": "verify-full", "sslrootcert": "/etc/jm/tls/pg-ca.crt",
	} {
		if got := parsed.Query().Get(key); got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}
}
