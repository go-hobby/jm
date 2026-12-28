package audit

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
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

func TestTechnicalSQLRecordingDefaultsOff(t *testing.T) {
	t.Setenv(EnvRecordTechnicalSQL, "")
	writer := &DatabaseWriter{queue: make(chan databaseEnvelope, 2)}
	writer.RecordSQL(SQLRecord{OriginalSQL: "START TRANSACTION", Technical: true})
	if writer.SuppressedTechnical.Load() != 1 {
		t.Fatalf("suppressed technical = %d, want 1", writer.SuppressedTechnical.Load())
	}
	if len(writer.queue) != 0 {
		t.Fatalf("technical record entered queue: depth=%d", len(writer.queue))
	}
	writer.RecordSQL(SQLRecord{OriginalSQL: "SELECT 1", ExecutedSQL: "SELECT 1"})
	if len(writer.queue) != 1 || writer.SuppressedTechnical.Load() != 1 {
		t.Fatalf("business record queue=%d suppressed=%d", len(writer.queue), writer.SuppressedTechnical.Load())
	}
}

func TestTechnicalSQLRecordingCanBeEnabled(t *testing.T) {
	t.Setenv(EnvRecordTechnicalSQL, "true")
	writer := &DatabaseWriter{queue: make(chan databaseEnvelope, 1), recordTechnical: true}
	writer.RecordSQL(SQLRecord{OriginalSQL: "COM_STMT_CLOSE", Technical: true})
	if len(writer.queue) != 1 || writer.SuppressedTechnical.Load() != 0 {
		t.Fatalf("technical record queue=%d suppressed=%d", len(writer.queue), writer.SuppressedTechnical.Load())
	}
}

func TestTechnicalSQLRecordingConfiguration(t *testing.T) {
	for value, want := range map[string]bool{
		"": false, "false": false, "0": false, "true": true, "1": true, "invalid": false,
	} {
		t.Run(value, func(t *testing.T) {
			t.Setenv(EnvRecordTechnicalSQL, value)
			if got := auditRecordTechnicalSQLFromEnv(); got != want {
				t.Fatalf("technical recording for %q = %v, want %v", value, got, want)
			}
		})
	}
}

func TestAuditFallbackSpoolingDoesNotBlockRecordCallers(t *testing.T) {
	directory := t.TempDir()
	writer := &DatabaseWriter{
		queue:      make(chan databaseEnvelope, 1),
		spoolQueue: make(chan databaseEnvelope, 256),
		spoolDir:   directory,
		spoolDone:  make(chan struct{}),
	}
	writer.queue <- databaseEnvelope{} // force the database queue full
	go writer.runSpool()
	started := time.Now()
	for index := 0; index < 20; index++ {
		writer.RecordSQL(SQLRecord{OriginalSQL: "SELECT 1", ExecutedSQL: "SELECT 1"})
		writer.RecordEncryption(EncryptionRecord{TableName: "users", PrimaryKey: `["1"]`})
	}
	if elapsed := time.Since(started); elapsed > 100*time.Millisecond {
		t.Fatalf("fallback queue blocked callers for %s", elapsed)
	}
	close(writer.spoolQueue)
	select {
	case <-writer.spoolDone:
	case <-time.After(2 * time.Second):
		t.Fatal("spool worker did not flush")
	}
	paths, err := filepath.Glob(filepath.Join(directory, "*.spool"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("spool files = %v, err=%v", paths, err)
	}
	envelopes, err := writer.readSpool(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(envelopes) != 40 || writer.Spooled.Load() != 40 || writer.Dropped.Load() != 0 {
		t.Fatalf("spooled=%d dropped=%d envelopes=%d", writer.Spooled.Load(), writer.Dropped.Load(), len(envelopes))
	}
	_ = os.Remove(paths[0])
}

func TestAuditBackpressureBlocksBeforeDropping(t *testing.T) {
	writer := &DatabaseWriter{
		queue:        make(chan databaseEnvelope, 1),
		spoolQueue:   make(chan databaseEnvelope, 1),
		backpressure: true,
	}
	writer.queue <- databaseEnvelope{}
	writer.RecordSQL(SQLRecord{OriginalSQL: "SELECT 1"}) // fills the spool queue
	returned := make(chan struct{})
	go func() {
		writer.RecordSQL(SQLRecord{OriginalSQL: "SELECT 2"})
		close(returned)
	}()
	select {
	case <-returned:
		t.Fatal("record call returned while both bounded queues were full")
	case <-time.After(30 * time.Millisecond):
	}
	<-writer.spoolQueue
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("backpressured caller did not resume after queue space became available")
	}
	if writer.Dropped.Load() != 0 {
		t.Fatalf("backpressure dropped %d records", writer.Dropped.Load())
	}
}

func TestEncryptSQLAuditText(t *testing.T) {
	key := "0123456789abcdef0123456789abcdef"
	cipher, err := newValueCipher(hex.EncodeToString([]byte(key)))
	if err != nil {
		t.Fatal(err)
	}
	writer := DatabaseWriter{cipher: cipher, encryptSQL: true}
	plain := "UPDATE users SET email='private@example.com' WHERE id=7"
	encrypted, err := writer.encryptSQLText(plain)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(encrypted, "enc:v1:") || strings.Contains(encrypted, "private@example.com") {
		t.Fatalf("SQL text was not encrypted: %q", encrypted)
	}
	decrypted, err := DecryptAuditValue(hex.EncodeToString([]byte(key)), encrypted)
	if err != nil || decrypted != plain {
		t.Fatalf("round trip = %q, %v", decrypted, err)
	}
	again, err := writer.encryptSQLText(encrypted)
	if err != nil || again != encrypted {
		t.Fatalf("already encrypted value was changed: %q, %v", again, err)
	}
}

func TestAuditKeyRingDecryptsHistoricalValue(t *testing.T) {
	oldKey := "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	newKey := "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100"
	oldCipher, err := newValueCipher(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := oldCipher.encrypt("13800138000")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := DecryptAuditValueWithKeyRing([]string{newKey, oldKey}, encrypted)
	if err != nil || plain != "13800138000" {
		t.Fatalf("key-ring decrypt = %q, %v", plain, err)
	}
}

func TestSQLAuditEncryptionConfiguration(t *testing.T) {
	for value, want := range map[string]bool{"": false, "0": false, "true": true, "1": true, "invalid": false} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("JM_AUDIT_SQL_ENCRYPTION", value)
			if got := sqlAuditEncryptionEnabled(); got != want {
				t.Fatalf("enabled for %q = %v, want %v", value, got, want)
			}
		})
	}
}

func TestNextSQLAuditIDIsMonotonic(t *testing.T) {
	writer := &DatabaseWriter{}
	writer.sqlAuditLastID.Store(100)
	first := writer.nextSQLAuditID(time.Unix(1000, 0))
	second := writer.nextSQLAuditID(time.Unix(1000, 0))
	if first <= 100 || second <= first {
		t.Fatalf("SQL audit ids are not monotonic: first=%d second=%d", first, second)
	}
}
