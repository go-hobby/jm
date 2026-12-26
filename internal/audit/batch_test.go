package audit

import (
	"strings"
	"testing"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
)

func TestAuditBatchSizeFromEnv(t *testing.T) {
	t.Setenv("JM_AUDIT_BATCH_SIZE", "")
	if size := auditBatchSizeFromEnv(); size != defaultAuditBatchSize {
		t.Fatalf("default batch size = %d, want %d", size, defaultAuditBatchSize)
	}
	t.Setenv("JM_AUDIT_BATCH_SIZE", "1000")
	if size := auditBatchSizeFromEnv(); size != 1000 {
		t.Fatalf("configured batch size = %d, want 1000", size)
	}
	t.Setenv("JM_AUDIT_BATCH_SIZE", "500")
	if size := auditBatchSizeFromEnv(); size != 500 {
		t.Fatalf("configured batch size = %d, want 500", size)
	}
	t.Setenv("JM_AUDIT_BATCH_SIZE", "0")
	if size := auditBatchSizeFromEnv(); size != defaultAuditBatchSize {
		t.Fatalf("invalid batch size fallback = %d, want %d", size, defaultAuditBatchSize)
	}
}

func TestAuditWriterCountFromEnv(t *testing.T) {
	t.Setenv("JM_AUDIT_WRITERS", "")
	if count := auditWriterCountFromEnv(false); count != 4 {
		t.Fatalf("mysql default writers = %d, want 4", count)
	}
	if count := auditWriterCountFromEnv(true); count != 4 {
		t.Fatalf("clickhouse default writers = %d, want 4", count)
	}
	t.Setenv("JM_AUDIT_WRITERS", "8")
	if count := auditWriterCountFromEnv(false); count != 8 {
		t.Fatalf("configured writers = %d, want 8", count)
	}
	t.Setenv("JM_AUDIT_WRITERS", "99")
	if count := auditWriterCountFromEnv(true); count != 4 {
		t.Fatalf("invalid writers fallback = %d, want 4", count)
	}
}

func TestAuditWriteTimeoutFromEnv(t *testing.T) {
	t.Setenv("JM_AUDIT_WRITE_TIMEOUT_SECONDS", "")
	if got := auditWriteTimeoutFromEnv(); got != 30*time.Second {
		t.Fatalf("default write timeout = %s, want 30s", got)
	}
	t.Setenv("JM_AUDIT_WRITE_TIMEOUT_SECONDS", "45")
	if got := auditWriteTimeoutFromEnv(); got != 45*time.Second {
		t.Fatalf("configured write timeout = %s, want 45s", got)
	}
	t.Setenv("JM_AUDIT_WRITE_TIMEOUT_SECONDS", "0")
	if got := auditWriteTimeoutFromEnv(); got != 30*time.Second {
		t.Fatalf("invalid write timeout fallback = %s, want 30s", got)
	}
}

func TestNormalizeAuditDSNRaisesShortReadWriteTimeouts(t *testing.T) {
	dsn := "jm_audit:secret@tcp(127.0.0.1:3506)/ss_config?charset=utf8mb4&parseTime=true&loc=Local&timeout=5s&readTimeout=5s&writeTimeout=5s&tls=true"
	normalized := normalizeAuditDSN(dsn, 30*time.Second)
	cfg, err := mysqlDriver.ParseDSN(normalized)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ReadTimeout != 30*time.Second || cfg.WriteTimeout != 30*time.Second ||
		cfg.Timeout != 5*time.Second || cfg.TLSConfig != "true" || !strings.Contains(normalized, "charset=utf8mb4") {
		t.Fatalf("normalized DSN = %q, parsed config read=%s write=%s dial=%s tls=%q charset=%q",
			normalized, cfg.ReadTimeout, cfg.WriteTimeout, cfg.Timeout, cfg.TLSConfig, cfg.Params["charset"])
	}
	longer := "jm_audit:secret@tcp(127.0.0.1:3506)/ss_config?readTimeout=60s&writeTimeout=45s"
	preserved := normalizeAuditDSN(longer, 30*time.Second)
	cfg, err = mysqlDriver.ParseDSN(preserved)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ReadTimeout != 60*time.Second || cfg.WriteTimeout != 45*time.Second {
		t.Fatalf("longer timeouts were not preserved: %q", preserved)
	}
}
