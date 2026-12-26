package audit

import "testing"

func TestAuditBatchSizeFromEnv(t *testing.T) {
	t.Setenv("JM_AUDIT_BATCH_SIZE", "")
	if size := auditBatchSizeFromEnv(); size != defaultAuditBatchSize {
		t.Fatalf("default batch size = %d, want %d", size, defaultAuditBatchSize)
	}
	t.Setenv("JM_AUDIT_BATCH_SIZE", "1000")
	if size := auditBatchSizeFromEnv(); size != 1000 {
		t.Fatalf("configured batch size = %d, want 1000", size)
	}
	t.Setenv("JM_AUDIT_BATCH_SIZE", "0")
	if size := auditBatchSizeFromEnv(); size != defaultAuditBatchSize {
		t.Fatalf("invalid batch size fallback = %d, want %d", size, defaultAuditBatchSize)
	}
}
