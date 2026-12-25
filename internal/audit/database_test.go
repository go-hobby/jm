package audit

import (
	"testing"
	"time"
)

func TestAuditRetentionConfiguration(t *testing.T) {
	for _, test := range []struct {
		value string
		want  time.Duration
	}{
		{"", 7 * 24 * time.Hour},
		{"14", 14 * 24 * time.Hour},
		{"0", 0},
		{"invalid", 7 * 24 * time.Hour},
	} {
		t.Run(test.value, func(t *testing.T) {
			t.Setenv("JM_AUDIT_RETENTION_DAYS", test.value)
			if got := auditRetentionFromEnv(); got != test.want {
				t.Fatalf("retention for %q = %s, want %s", test.value, got, test.want)
			}
		})
	}
}
