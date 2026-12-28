package model

import (
	"strings"
	"testing"

	"data-safe/app/global/variable"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestSQLAuditIndexHintSelection(t *testing.T) {
	db, err := gorm.Open(mysql.New(mysql.Config{
		DSN:                       "user:pass@tcp(127.0.0.1:1)/audit?timeout=1s",
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		DisableAutomaticPing: true,
		DryRun:               true,
	})
	if err != nil {
		t.Fatal(err)
	}
	previous := variable.GormDb
	variable.GormDb = db
	t.Cleanup(func() { variable.GormDb = previous })

	tests := []struct {
		name        string
		encrypted   bool
		status      string
		search      string
		operation   string
		count       bool
		wantContain string
	}{
		{
			name:        "default count uses narrow covering index",
			encrypted:   true,
			count:       true,
			wantContain: "FORCE INDEX (idx_jm_sql_audit_technical_operation_status)",
		},
		{
			name:        "operation count uses technical operation index",
			encrypted:   true,
			operation:   "QUERY",
			count:       true,
			wantContain: "FORCE INDEX (idx_jm_sql_audit_technical_operation_status)",
		},
		{
			name:        "status count uses success prefix of search index",
			encrypted:   true,
			status:      "success",
			count:       true,
			wantContain: "FORCE INDEX (idx_jm_sql_audit_search)",
		},
		{
			name:        "encrypted search uses search index",
			encrypted:   true,
			search:      "billing",
			count:       true,
			wantContain: "FORCE INDEX (idx_jm_sql_audit_search)",
		},
		{
			name:        "plaintext content search keeps optimizer choice",
			encrypted:   false,
			search:      "SELECT",
			count:       true,
			wantContain: "",
		},
		{
			name:        "list query keeps optimizer choice",
			encrypted:   true,
			count:       false,
			wantContain: "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := sqlAuditIndexHint(variable.GormDb, test.encrypted, test.status, test.search, test.operation, test.count)
			if strings.TrimSpace(got) != test.wantContain {
				t.Fatalf("sqlAuditIndexHint() = %q, want %q", got, test.wantContain)
			}
		})
	}
}
