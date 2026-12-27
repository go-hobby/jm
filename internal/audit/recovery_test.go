package audit

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

var (
	recoveryDriver = &auditRecoveryDriver{}
	recoveryState  = &auditRecoveryState{}
)

func init() {
	sql.Register("jm-audit-recovery", recoveryDriver)
}

type auditRecoveryState struct {
	available atomic.Bool
	execs     atomic.Int64
}

type auditRecoveryDriver struct{}

func (*auditRecoveryDriver) Open(string) (driver.Conn, error) {
	return &auditRecoveryConn{}, nil
}

type auditRecoveryConn struct{}

func (*auditRecoveryConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare is not implemented")
}
func (*auditRecoveryConn) Close() error              { return nil }
func (*auditRecoveryConn) Begin() (driver.Tx, error) { return auditNoopTx{}, nil }
func (*auditRecoveryConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return auditNoopTx{}, nil
}

func (*auditRecoveryConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	if !recoveryState.available.Load() {
		return nil, errors.New("audit database unavailable")
	}
	recoveryState.execs.Add(1)
	return driver.RowsAffected(1), nil
}

func TestAuditDatabaseOutageSpoolsAndReplays(t *testing.T) {
	recoveryState.available.Store(false)
	recoveryState.execs.Store(0)
	cipher, err := newValueCipher("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("jm-audit-recovery", "")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	writer := newRecoveryWriter(db, cipher, directory)
	go writer.run()
	go writer.runSpool()

	writer.RecordSQL(SQLRecord{OriginalSQL: "SELECT 1", ExecutedSQL: "SELECT 1"})
	waitFor(t, "record to reach encrypted spool", func() bool {
		paths, _ := filepath.Glob(filepath.Join(directory, "*.spool"))
		return writer.Spooled.Load() == 1 && len(paths) == 1
	})
	paths, _ := filepath.Glob(filepath.Join(directory, "*.spool"))
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "enc:v1:") {
		t.Fatal("compensation file is not encrypted")
	}

	recoveryState.available.Store(true)
	waitFor(t, "spool replay after database recovery", func() bool {
		paths, _ := filepath.Glob(filepath.Join(directory, "*.spool"))
		return recoveryState.execs.Load() > 0 && len(paths) == 0
	})
	writer.Close()
	if writer.Dropped.Load() != 0 {
		t.Fatalf("audit records dropped during outage/recovery: %d", writer.Dropped.Load())
	}
}

func TestEncryptedSpoolSurvivesWriterRestart(t *testing.T) {
	recoveryState.available.Store(true)
	recoveryState.execs.Store(0)
	cipher, err := newValueCipher("ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	first := &DatabaseWriter{cipher: cipher, spoolDir: directory}
	sqlRecord := SQLRecord{OriginalSQL: "UPDATE users SET note='x' WHERE id=1"}
	encryptionRecord := EncryptionRecord{TableName: "users", PrimaryKey: `["1"]`, PlainValue: "13800138000", CipherValue: "cipher"}
	if err := first.writeSpool([]databaseEnvelope{{SQL: &sqlRecord}, {Encryption: &encryptionRecord}}); err != nil {
		t.Fatal(err)
	}
	paths, _ := filepath.Glob(filepath.Join(directory, "*.spool"))
	if len(paths) != 1 {
		t.Fatalf("spool files after simulated crash: %v", paths)
	}

	db, err := sql.Open("jm-audit-recovery", "")
	if err != nil {
		t.Fatal(err)
	}
	restarted := newRecoveryWriter(db, cipher, directory)
	go restarted.run()
	go restarted.runSpool()
	waitFor(t, "restarted writer to replay both record types", func() bool {
		remaining, _ := filepath.Glob(filepath.Join(directory, "*.spool"))
		return recoveryState.execs.Load() >= 2 && len(remaining) == 0
	})
	restarted.Close()
}

func TestSpoolDiskFullCountsDroppedWithoutPartialFile(t *testing.T) {
	originalOpen := openSpoolFile
	openSpoolFile = func(string, int, os.FileMode) (*os.File, error) {
		return nil, syscall.ENOSPC
	}
	defer func() { openSpoolFile = originalOpen }()

	directory := t.TempDir()
	writer := &DatabaseWriter{
		spoolQueue: make(chan databaseEnvelope, 1),
		spoolDir:   directory,
		spoolDone:  make(chan struct{}),
	}
	go writer.runSpool()
	writer.RecordSQL(SQLRecord{OriginalSQL: "SELECT 1", ExecutedSQL: "SELECT 1"})
	close(writer.spoolQueue)
	select {
	case <-writer.spoolDone:
	case <-time.After(2 * time.Second):
		t.Fatal("spool worker did not stop after disk-full injection")
	}
	paths, _ := filepath.Glob(filepath.Join(directory, "*.spool"))
	if writer.Dropped.Load() != 1 || writer.Spooled.Load() != 0 || len(paths) != 0 {
		t.Fatalf("disk-full result dropped=%d spooled=%d files=%v", writer.Dropped.Load(), writer.Spooled.Load(), paths)
	}
}

func newRecoveryWriter(db *sql.DB, cipher *valueCipher, directory string) *DatabaseWriter {
	return &DatabaseWriter{
		db: db, queue: make(chan databaseEnvelope, 16), spoolQueue: make(chan databaseEnvelope, 16),
		done: make(chan struct{}), spoolDone: make(chan struct{}),
		cipher: cipher, decryptCiphers: []*valueCipher{cipher},
		backpressure: true, spoolDir: directory,
	}
}

func waitFor(t *testing.T, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}
