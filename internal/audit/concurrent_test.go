package audit

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"sync/atomic"
	"testing"
	"time"
)

var (
	concurrentAuditDriver = &auditConcurrencyDriver{}
	concurrentAuditState  = &auditConcurrencyState{}
)

func init() {
	sql.Register("jm-audit-concurrent-test", concurrentAuditDriver)
}

type auditConcurrencyState struct {
	active  atomic.Int64
	maxSeen atomic.Int64
}

type auditConcurrencyDriver struct{}

func (*auditConcurrencyDriver) Open(string) (driver.Conn, error) {
	return &auditConcurrencyConn{}, nil
}

type auditConcurrencyConn struct{}

func (*auditConcurrencyConn) Prepare(string) (driver.Stmt, error) {
	return nil, driver.ErrSkip
}
func (*auditConcurrencyConn) Close() error              { return nil }
func (*auditConcurrencyConn) Begin() (driver.Tx, error) { return auditNoopTx{}, nil }
func (*auditConcurrencyConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return auditNoopTx{}, nil
}

type auditNoopTx struct{}

func (auditNoopTx) Commit() error   { return nil }
func (auditNoopTx) Rollback() error { return nil }

func (*auditConcurrencyConn) ExecContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Result, error) {
	active := concurrentAuditState.active.Add(1)
	for {
		seen := concurrentAuditState.maxSeen.Load()
		if active <= seen || concurrentAuditState.maxSeen.CompareAndSwap(seen, active) {
			break
		}
	}
	time.Sleep(80 * time.Millisecond)
	concurrentAuditState.active.Add(-1)
	return driver.RowsAffected(1), nil
}

func TestDatabaseWriterCommitsBatchesConcurrently(t *testing.T) {
	t.Setenv("JM_AUDIT_BATCH_SIZE", "1")
	concurrentAuditState.active.Store(0)
	concurrentAuditState.maxSeen.Store(0)
	db, err := sql.Open("jm-audit-concurrent-test", "")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(5)
	writer := &DatabaseWriter{
		db: db, queue: make(chan databaseEnvelope, 16), spoolQueue: make(chan databaseEnvelope, 16),
		done: make(chan struct{}), spoolDone: make(chan struct{}),
		backpressure: true, spoolDir: t.TempDir(), writers: 4,
	}
	go writer.run()
	go writer.runSpool()
	for index := 0; index < 4; index++ {
		writer.RecordSQL(SQLRecord{OriginalSQL: "SELECT 1", ExecutedSQL: "SELECT 1"})
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && concurrentAuditState.maxSeen.Load() < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	if peak := concurrentAuditState.maxSeen.Load(); peak < 2 {
		t.Fatalf("max concurrent audit inserts = %d, want at least 2", peak)
	}
	close(writer.queue)
	close(writer.spoolQueue)
	<-writer.spoolDone
	<-writer.done
	_ = db.Close()
	if writer.Dropped.Load() != 0 {
		t.Fatalf("audit records dropped = %d", writer.Dropped.Load())
	}
}
