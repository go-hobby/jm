package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"data-safe/pkg/clickhouse"

	mysqlDriver "github.com/go-sql-driver/mysql"
)

const maxAuditedSQLBytes = 1 << 20
const defaultAuditRetentionDays = 7
const defaultAuditBatchSize = 1000
const maxAuditBatchBytes = 4 << 20
const auditCleanupBatchSize = 1000
const auditCleanupMaxBatches = 20
const defaultAuditWriteTimeout = 30 * time.Second
const maxAuditWriteTimeout = 5 * time.Minute
const EnvRecordTechnicalSQL = "JM_AUDIT_RECORD_TECHNICAL_SQL"

var openSpoolFile = os.OpenFile

type SQLRecord struct {
	RecordID       int64 `json:"record_id,omitempty"`
	Timestamp      time.Time
	Username       string
	ClientIP       string
	TransactionID  string
	TransactionSeq int
	DatabaseName   string
	Command        string
	Operation      string
	Technical      bool
	OriginalSQL    string
	ExecutedSQL    string
	Success        bool
	ErrorMessage   string
	DurationMicros int64
	AffectedRows   int64
	ResultRows     int64
	ProcessPID     int
	ProcessName    string
	ProcessExe     string
	ProcessCommand string
	ClickHouseID   uint64
}

type EncryptionRecord struct {
	Timestamp      time.Time
	Username       string
	ClientIP       string
	DatabaseName   string
	SchemaName     string
	TableName      string
	LogicalColumn  string
	PhysicalColumn string
	Algorithm      string
	AlgorithmID    string
	Operation      string
	ValueCount     int64
	PrimaryKey     string
	PlainValue     string
	CipherValue    string
	ValueHash      string
}

type databaseEnvelope struct {
	SQL        *SQLRecord
	Encryption *EncryptionRecord
}

type auditBatch struct {
	sqlRecords        []SQLRecord
	encryptionRecords []EncryptionRecord
}

// DatabaseWriter persists SQL and field operation records without blocking
// the client query path. If the audit database is unavailable, records are
// counted as dropped and the proxy continues serving queries.
type DatabaseWriter struct {
	db                  *sql.DB
	sqlDB               *sql.DB
	sqlDBOwned          bool
	queue               chan databaseEnvelope
	spoolQueue          chan databaseEnvelope
	done                chan struct{}
	spoolDone           chan struct{}
	Dropped             atomic.Uint64
	Spooled             atomic.Uint64
	SuppressedTechnical atomic.Uint64
	cipher              *valueCipher
	decryptCiphers      []*valueCipher
	encryptSQL          bool
	backpressure        bool
	spoolDir            string
	retention           time.Duration
	postgres            bool
	sqlPostgres         bool
	spoolSequence       atomic.Uint64
	spoolMu             sync.Mutex
	clickHouse          *clickhouse.Client
	clickHouseLastID    atomic.Uint64
	sqlAuditLastID      atomic.Int64
	writers             int
	writeTimeout        time.Duration
	recordTechnical     bool
}

func (w *DatabaseWriter) SpoolQueueDepth() int {
	if w == nil {
		return 0
	}
	return len(w.spoolQueue)
}

func (w *DatabaseWriter) QueueDepth() int {
	if w == nil {
		return 0
	}
	return len(w.queue)
}

func NewDatabaseWriter(ctx context.Context, dsn string) (*DatabaseWriter, error) {
	return newDatabaseWriter(ctx, dsn, "")
}

// NewDatabaseWriterWithPostgreSQLAudit stores SQL execution records in a
// separate PostgreSQL audit database while field-encryption audit records
// stay in the control database.
func NewDatabaseWriterWithPostgreSQLAudit(ctx context.Context, dsn, sqlAuditDSN string) (*DatabaseWriter, error) {
	return newDatabaseWriter(ctx, dsn, sqlAuditDSN)
}

func newDatabaseWriter(ctx context.Context, dsn, sqlAuditDSN string) (*DatabaseWriter, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("empty audit database DSN")
	}
	writeTimeout := auditWriteTimeoutFromEnv()
	dsn = normalizeAuditDSN(dsn, writeTimeout)
	db, postgres, err := openAuditDB(dsn)
	if err != nil {
		return nil, err
	}
	sqlDB := db
	sqlPostgres := postgres
	sqlDBOwned := false
	if strings.TrimSpace(sqlAuditDSN) != "" {
		sqlDB, sqlPostgres, err = openAuditDB(sqlAuditDSN)
		if err != nil {
			db.Close()
			return nil, err
		}
		sqlDBOwned = true
	}
	clickHouseConfig := clickhouse.ActiveConfig()
	writers := auditWriterCountFromEnv(clickHouseConfig.Enabled())
	db.SetMaxOpenConns(writers + 1)
	db.SetMaxIdleConns(min(writers+1, 4))
	db.SetConnMaxLifetime(30 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		closeAuditDBs(db, sqlDB, sqlDBOwned)
		return nil, err
	}
	if sqlDBOwned {
		sqlDB.SetMaxOpenConns(writers + 1)
		sqlDB.SetMaxIdleConns(min(writers+1, 4))
		sqlDB.SetConnMaxLifetime(30 * time.Minute)
		if err := sqlDB.PingContext(ctx); err != nil {
			closeAuditDBs(db, sqlDB, sqlDBOwned)
			return nil, err
		}
		if err := ensureAuditTables(ctx, sqlDB, sqlPostgres); err != nil {
			closeAuditDBs(db, sqlDB, sqlDBOwned)
			return nil, err
		}
		if err := ensureAuditColumns(ctx, sqlDB, sqlPostgres); err != nil {
			closeAuditDBs(db, sqlDB, sqlDBOwned)
			return nil, err
		}
	}
	valueCrypts, err := auditValueCiphersFromEnv()
	if err != nil {
		closeAuditDBs(db, sqlDB, sqlDBOwned)
		return nil, err
	}
	var valueCrypt *valueCipher
	if len(valueCrypts) != 0 {
		valueCrypt = valueCrypts[0]
	}
	if valueCrypt == nil && os.Getenv("JM_AUDIT_REQUIRE_ENCRYPTION") == "1" {
		closeAuditDBs(db, sqlDB, sqlDBOwned)
		return nil, fmt.Errorf("JM_AUDIT_ENCRYPTION_KEY is required when JM_AUDIT_REQUIRE_ENCRYPTION=1")
	}
	if err := ensureAuditTables(ctx, db, postgres); err != nil {
		closeAuditDBs(db, sqlDB, sqlDBOwned)
		return nil, err
	}
	if err := ensureAuditColumns(ctx, db, postgres); err != nil {
		closeAuditDBs(db, sqlDB, sqlDBOwned)
		return nil, err
	}
	encryptSQL := sqlAuditEncryptionEnabled()
	if encryptSQL && valueCrypt == nil {
		closeAuditDBs(db, sqlDB, sqlDBOwned)
		return nil, fmt.Errorf("JM_AUDIT_ENCRYPTION_KEY is required when JM_AUDIT_SQL_ENCRYPTION=1")
	}
	spoolDir := strings.TrimSpace(os.Getenv("JM_AUDIT_SPOOL_DIR"))
	if spoolDir == "" {
		spoolDir = "/tmp/jm-audit-spool"
	}
	if err := os.MkdirAll(spoolDir, 0o700); err != nil {
		closeAuditDBs(db, sqlDB, sqlDBOwned)
		return nil, fmt.Errorf("create audit spool: %w", err)
	}
	retention := auditRetentionFromEnv()
	queuePolicy := strings.ToLower(strings.TrimSpace(os.Getenv("JM_AUDIT_QUEUE_POLICY")))
	clickHouseClient, err := clickhouse.New(clickHouseConfig)
	if err != nil {
		closeAuditDBs(db, sqlDB, sqlDBOwned)
		return nil, err
	}
	if clickHouseClient != nil {
		if err := clickHouseClient.Ping(ctx); err != nil {
			closeAuditDBs(db, sqlDB, sqlDBOwned)
			return nil, fmt.Errorf("connect ClickHouse SQL audit database: %w", err)
		}
	}
	writer := &DatabaseWriter{
		db: db, sqlDB: sqlDB, sqlDBOwned: sqlDBOwned, queue: make(chan databaseEnvelope, 8192),
		spoolQueue: make(chan databaseEnvelope, 131072),
		done:       make(chan struct{}), spoolDone: make(chan struct{}),
		cipher: valueCrypt, decryptCiphers: valueCrypts,
		encryptSQL: encryptSQL, backpressure: queuePolicy != "drop",
		spoolDir: spoolDir, retention: retention, writers: writers, writeTimeout: writeTimeout,
		recordTechnical: auditRecordTechnicalSQLFromEnv(), postgres: postgres, sqlPostgres: sqlPostgres,
	}
	if clickHouseClient == nil {
		var maxID int64
		if err := sqlDB.QueryRowContext(ctx, "SELECT COALESCE(MAX(id), 0) FROM jm_sql_audit").Scan(&maxID); err != nil {
			closeAuditDBs(db, sqlDB, sqlDBOwned)
			return nil, fmt.Errorf("read current SQL audit id: %w", err)
		}
		writer.sqlAuditLastID.Store(maxID)
	}
	if clickHouseClient != nil {
		writer.clickHouse = clickHouseClient
		if err := ensureClickHouseSQLAuditTable(ctx, clickHouseClient, auditRetentionDaysFromEnv()); err != nil {
			closeAuditDBs(db, sqlDB, sqlDBOwned)
			return nil, err
		}
	}
	go writer.run()
	go writer.runSpool()
	return writer, nil
}

func closeAuditDBs(base, sqlDB *sql.DB, sqlDBOwned bool) {
	if sqlDBOwned && sqlDB != nil && sqlDB != base {
		_ = sqlDB.Close()
	}
	if base != nil {
		_ = base.Close()
	}
}

func sqlAuditEncryptionEnabled() bool {
	enabled, err := strconv.ParseBool(strings.TrimSpace(os.Getenv("JM_AUDIT_SQL_ENCRYPTION")))
	return err == nil && enabled
}

func (w *DatabaseWriter) encryptSQLText(value string) (string, error) {
	if value == "" || strings.HasPrefix(value, "enc:v1:") || !w.encryptSQL {
		return value, nil
	}
	return w.cipher.encrypt(value)
}

// nextSQLAuditID assigns a time-ordered monotonic id in the MySQL writer so the
// metadata row and SQL content row can be written in one transaction without
// relying on auto-increment values being contiguous across concurrent writers.
func (w *DatabaseWriter) nextSQLAuditID(timestamp time.Time) int64 {
	if timestamp.IsZero() {
		timestamp = time.Now().UTC()
	}
	base := timestamp.UTC().UnixMicro()
	if base <= 0 {
		base = time.Now().UTC().UnixMicro()
	}
	for {
		last := w.sqlAuditLastID.Load()
		candidate := base
		if candidate <= last {
			candidate = last + 1
		}
		if w.sqlAuditLastID.CompareAndSwap(last, candidate) {
			return candidate
		}
	}
}

func auditRetentionFromEnv() time.Duration {
	days := auditRetentionDaysFromEnv()
	if days <= 0 {
		return 0
	}
	return time.Duration(days) * 24 * time.Hour
}

func auditRetentionDaysFromEnv() int {
	value := strings.TrimSpace(os.Getenv("JM_AUDIT_RETENTION_DAYS"))
	if value == "" {
		return defaultAuditRetentionDays
	}
	days, err := strconv.Atoi(value)
	if err != nil {
		return defaultAuditRetentionDays
	}
	if days <= 0 {
		return 0
	}
	return days
}

func (w *DatabaseWriter) RecordSQL(record SQLRecord) {
	if w == nil {
		return
	}
	if record.Technical && !w.recordTechnical {
		w.SuppressedTechnical.Add(1)
		return
	}
	if record.Timestamp.IsZero() {
		record.Timestamp = time.Now().UTC()
	}
	if w.clickHouse != nil && record.ClickHouseID == 0 {
		record.ClickHouseID = w.nextClickHouseID(record.Timestamp)
	} else if w.clickHouse == nil && record.RecordID == 0 {
		record.RecordID = w.nextSQLAuditID(record.Timestamp)
	}
	select {
	case w.queue <- databaseEnvelope{SQL: &record}:
	default:
		w.enqueueSpool(databaseEnvelope{SQL: &record})
	}
}

func auditRecordTechnicalSQLFromEnv() bool {
	value := strings.TrimSpace(os.Getenv(EnvRecordTechnicalSQL))
	if value == "" {
		return false
	}
	enabled, err := strconv.ParseBool(value)
	return err == nil && enabled
}

func (w *DatabaseWriter) RecordEncryption(record EncryptionRecord) {
	if w == nil {
		return
	}
	if record.Timestamp.IsZero() {
		record.Timestamp = time.Now().UTC()
	}
	select {
	case w.queue <- databaseEnvelope{Encryption: &record}:
	default:
		w.enqueueSpool(databaseEnvelope{Encryption: &record})
	}
}

func (w *DatabaseWriter) enqueueSpool(envelope databaseEnvelope) {
	if w.spoolQueue == nil {
		w.Dropped.Add(1)
		return
	}
	if w.backpressure {
		w.spoolQueue <- envelope
		return
	}
	select {
	case w.spoolQueue <- envelope:
	default:
		w.Dropped.Add(1)
	}
}

func (w *DatabaseWriter) Close() {
	if w == nil {
		return
	}
	close(w.queue)
	if w.spoolQueue != nil {
		close(w.spoolQueue)
		<-w.spoolDone
	}
	<-w.done
	if w.sqlDBOwned && w.sqlDB != nil && w.sqlDB != w.db {
		_ = w.sqlDB.Close()
	}
	w.db.Close()
}

// runSpool moves fallback persistence off the client response path. Records
// are grouped into a single encrypted, fsynced spool file instead of doing
// one synchronous fsync per query.
func (w *DatabaseWriter) runSpool() {
	defer close(w.spoolDone)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	pending := make([]databaseEnvelope, 0, 5000)
	flush := func() {
		if len(pending) == 0 {
			return
		}
		if err := w.writeSpool(pending); err != nil {
			w.Dropped.Add(uint64(len(pending)))
		} else {
			w.Spooled.Add(uint64(len(pending)))
		}
		pending = pending[:0]
	}
	for {
		select {
		case envelope, ok := <-w.spoolQueue:
			if !ok {
				flush()
				return
			}
			pending = append(pending, envelope)
			if len(pending) >= cap(pending) {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func (w *DatabaseWriter) run() {
	defer close(w.done)
	replayStop := make(chan struct{})
	replayDone := make(chan struct{})
	go func() {
		defer close(replayDone)
		w.runReplay(replayStop)
	}()
	cleanupStop := make(chan struct{})
	cleanupDone := make(chan struct{})
	go func() {
		defer close(cleanupDone)
		w.runCleanup(cleanupStop)
	}()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	batchSize := auditBatchSizeFromEnv()
	workers := w.writers
	if workers < 1 {
		workers = 1
	}
	batches := make(chan auditBatch, workers*2)
	var workerWG sync.WaitGroup
	for index := 0; index < workers; index++ {
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()
			for batch := range batches {
				w.flushAuditBatch(batch)
			}
		}()
	}
	var sqlRecords []SQLRecord
	var encryptionRecords []EncryptionRecord
	batchBytes := 0
	flush := func() {
		if len(sqlRecords) == 0 && len(encryptionRecords) == 0 {
			return
		}
		batch := auditBatch{
			sqlRecords:        append([]SQLRecord(nil), sqlRecords...),
			encryptionRecords: append([]EncryptionRecord(nil), encryptionRecords...),
		}
		batches <- batch
		sqlRecords = sqlRecords[:0]
		encryptionRecords = encryptionRecords[:0]
		batchBytes = 0
	}
	for {
		select {
		case event, ok := <-w.queue:
			if !ok {
				flush()
				close(batches)
				workerWG.Wait()
				close(replayStop)
				<-replayDone
				close(cleanupStop)
				<-cleanupDone
				return
			}
			if event.SQL != nil {
				sqlRecords = append(sqlRecords, *event.SQL)
				batchBytes += sqlRecordBytes(event.SQL)
			}
			if event.Encryption != nil {
				encryptionRecords = append(encryptionRecords, *event.Encryption)
				batchBytes += encryptionRecordBytes(event.Encryption)
			}
			if len(sqlRecords)+len(encryptionRecords) >= batchSize || batchBytes >= maxAuditBatchBytes {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

// runCleanup deletes expired audit rows independently from batch assembly.
// A slow DELETE must never stall the live audit queue; smaller batches and no
// short context deadline also avoid aborting a large DELETE into a long
// InnoDB rollback on a busy disk.
func (w *DatabaseWriter) runCleanup(stop <-chan struct{}) {
	if w.retention <= 0 || w.db == nil {
		return
	}
	initial := time.NewTimer(time.Second)
	defer initial.Stop()
	select {
	case <-stop:
		return
	case <-initial.C:
		w.cleanupExpired()
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			w.cleanupExpired()
		}
	}
}

func (w *DatabaseWriter) cleanupExpired() {
	cutoff := time.Now().UTC().Add(-w.retention)
	if w.clickHouse == nil {
		w.cleanupExpiredSQLAudit(cutoff)
	}
	statement := "DELETE t FROM jm_encrypt_audit t JOIN (SELECT id FROM jm_encrypt_audit" +
		" FORCE INDEX (idx_jm_encrypt_audit_time) WHERE created_at < ? LIMIT ?) e ON e.id=t.id"
	if w.postgres {
		statement = `DELETE FROM jm_encrypt_audit
			WHERE id IN (SELECT id FROM jm_encrypt_audit WHERE created_at < $1 LIMIT $2)`
	}
	for batch := 0; batch < auditCleanupMaxBatches; batch++ {
		result, err := w.db.ExecContext(context.Background(), w.bindSQL(statement), cutoff, auditCleanupBatchSize)
		if err != nil {
			break
		}
		deleted, _ := result.RowsAffected()
		if deleted < auditCleanupBatchSize {
			break
		}
	}
}

func (w *DatabaseWriter) cleanupExpiredSQLAudit(cutoff time.Time) {
	for batch := 0; batch < auditCleanupMaxBatches; batch++ {
		query := "SELECT id FROM jm_sql_audit FORCE INDEX (idx_jm_sql_audit_time) WHERE created_at < ? LIMIT ?"
		if w.sqlAuditPostgres() {
			query = "SELECT id FROM jm_sql_audit WHERE created_at < $1 ORDER BY id LIMIT $2"
		}
		sqlDB := w.sqlAuditDatabase()
		rows, err := sqlDB.QueryContext(context.Background(), w.bindSQLAudit(query), cutoff, auditCleanupBatchSize)
		if err != nil {
			return
		}
		ids := make([]int64, 0, auditCleanupBatchSize)
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return
			}
			ids = append(ids, id)
		}
		rows.Close()
		if len(ids) == 0 {
			return
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		args := make([]any, len(ids))
		for index, id := range ids {
			args[index] = id
		}
		tx, err := sqlDB.BeginTx(context.Background(), nil)
		if err != nil {
			return
		}
		if _, err := tx.ExecContext(context.Background(),
			w.bindSQLAudit("DELETE FROM jm_sql_audit_content WHERE audit_id IN ("+placeholders+")"), args...); err != nil {
			_ = tx.Rollback()
			return
		}
		if _, err := tx.ExecContext(context.Background(),
			w.bindSQLAudit("DELETE FROM jm_sql_audit WHERE id IN ("+placeholders+")"), args...); err != nil {
			_ = tx.Rollback()
			return
		}
		if err := tx.Commit(); err != nil {
			return
		}
		if len(ids) < auditCleanupBatchSize {
			return
		}
	}
}

// runReplay drains encrypted compensation files independently from the live
// batch dispatcher. Replay stays out of the way while the in-memory queue is
// congested so live traffic keeps priority, then catches up once load recedes.
func (w *DatabaseWriter) runReplay(stop <-chan struct{}) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	w.replaySpool(stop, 16)
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			w.replaySpool(stop, 16)
		}
	}
}

func (w *DatabaseWriter) replaySpool(stop <-chan struct{}, maxFiles int) {
	if w.spoolDir == "" || cap(w.queue) == 0 {
		return
	}
	if len(w.queue) > cap(w.queue)/4 || len(w.spoolQueue) > 0 {
		return
	}
	paths, _ := filepath.Glob(filepath.Join(w.spoolDir, "*.spool"))
	if len(paths) == 0 {
		return
	}
	sort.Strings(paths)
	batchSize := auditBatchSizeFromEnv()
	if batchSize > 1000 {
		batchSize = 1000
	}
	for index, path := range paths {
		if index >= maxFiles {
			return
		}
		select {
		case <-stop:
			return
		default:
		}
		if len(w.queue) > cap(w.queue)/4 || len(w.spoolQueue) > 0 {
			return
		}
		envelopes, err := w.readSpool(path)
		if err != nil {
			continue
		}
		var sqlRecords []SQLRecord
		var encryptionRecords []EncryptionRecord
		for _, envelope := range envelopes {
			if envelope.SQL != nil {
				sqlRecords = append(sqlRecords, *envelope.SQL)
			}
			if envelope.Encryption != nil {
				encryptionRecords = append(encryptionRecords, *envelope.Encryption)
			}
		}
		replayed := w.replaySQLRecords(sqlRecords, batchSize) && w.replayEncryptionRecords(encryptionRecords, batchSize)
		if !replayed {
			return
		}
		donePath := path + ".done"
		if err := os.Rename(path, donePath); err == nil {
			_ = os.Remove(donePath)
		} else {
			_ = os.Remove(path)
		}
	}
}

func (w *DatabaseWriter) replaySQLRecords(records []SQLRecord, batchSize int) bool {
	var batch []SQLRecord
	bytes := 0
	flush := func() bool {
		if len(batch) == 0 {
			return true
		}
		err := w.insertSQL(batch)
		batch = batch[:0]
		bytes = 0
		return err == nil
	}
	for index := range records {
		batch = append(batch, records[index])
		bytes += sqlRecordBytes(&records[index])
		if len(batch) >= batchSize || bytes >= maxAuditBatchBytes {
			if !flush() {
				return false
			}
		}
	}
	return flush()
}

func (w *DatabaseWriter) replayEncryptionRecords(records []EncryptionRecord, batchSize int) bool {
	var batch []EncryptionRecord
	bytes := 0
	flush := func() bool {
		if len(batch) == 0 {
			return true
		}
		err := w.insertEncryption(batch)
		batch = batch[:0]
		bytes = 0
		return err == nil
	}
	for index := range records {
		batch = append(batch, records[index])
		bytes += encryptionRecordBytes(&records[index])
		if len(batch) >= batchSize || bytes >= maxAuditBatchBytes {
			if !flush() {
				return false
			}
		}
	}
	return flush()
}

func sqlRecordBytes(record *SQLRecord) int {
	return len(record.Username) + len(record.ClientIP) + len(record.TransactionID) +
		len(record.DatabaseName) + len(record.Command) + len(record.Operation) +
		len(record.OriginalSQL) + len(record.ExecutedSQL) + len(record.ErrorMessage) +
		len(record.ProcessName) + len(record.ProcessExe) + len(record.ProcessCommand) + 256
}

func encryptionRecordBytes(record *EncryptionRecord) int {
	return len(record.Username) + len(record.ClientIP) + len(record.DatabaseName) +
		len(record.SchemaName) + len(record.TableName) + len(record.LogicalColumn) +
		len(record.PhysicalColumn) + len(record.Algorithm) + len(record.AlgorithmID) +
		len(record.PrimaryKey) + len(record.PlainValue) + len(record.CipherValue) +
		len(record.ValueHash) + 256
}

func (w *DatabaseWriter) flushAuditBatch(batch auditBatch) {
	if len(batch.sqlRecords) != 0 {
		if err := w.insertSQL(batch.sqlRecords); err != nil {
			if spoolErr := w.spoolRecords(batch.sqlRecords, nil); spoolErr != nil {
				w.Dropped.Add(uint64(len(batch.sqlRecords)))
			} else {
				w.Spooled.Add(uint64(len(batch.sqlRecords)))
			}
		}
	}
	if len(batch.encryptionRecords) != 0 {
		if err := w.insertEncryption(batch.encryptionRecords); err != nil {
			if spoolErr := w.spoolRecords(nil, batch.encryptionRecords); spoolErr != nil {
				w.Dropped.Add(uint64(len(batch.encryptionRecords)))
			} else {
				w.Spooled.Add(uint64(len(batch.encryptionRecords)))
			}
		}
	}
}

func auditBatchSizeFromEnv() int {
	value := strings.TrimSpace(os.Getenv("JM_AUDIT_BATCH_SIZE"))
	if value == "" {
		return defaultAuditBatchSize
	}
	size, err := strconv.Atoi(value)
	if err != nil || size < 1 || size > 5000 {
		return defaultAuditBatchSize
	}
	return size
}

func auditWriterCountFromEnv(clickHouse bool) int {
	fallback := 4
	value := strings.TrimSpace(os.Getenv("JM_AUDIT_WRITERS"))
	if value == "" {
		return fallback
	}
	count, err := strconv.Atoi(value)
	if err != nil || count < 1 || count > 16 {
		return fallback
	}
	return count
}

func auditWriteTimeoutFromEnv() time.Duration {
	value := strings.TrimSpace(os.Getenv("JM_AUDIT_WRITE_TIMEOUT_SECONDS"))
	if value == "" {
		return defaultAuditWriteTimeout
	}
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds < 1 || seconds > int(maxAuditWriteTimeout/time.Second) {
		return defaultAuditWriteTimeout
	}
	return time.Duration(seconds) * time.Second
}

func normalizeAuditDSN(dsn string, minimum time.Duration) string {
	if isPostgresAuditDSN(dsn) {
		return dsn
	}
	cfg, err := mysqlDriver.ParseDSN(dsn)
	if err != nil {
		return dsn
	}
	if cfg.ReadTimeout > 0 && cfg.ReadTimeout < minimum {
		cfg.ReadTimeout = minimum
	}
	if cfg.WriteTimeout > 0 && cfg.WriteTimeout < minimum {
		cfg.WriteTimeout = minimum
	}
	return cfg.FormatDSN()
}

func (w *DatabaseWriter) bindSQL(query string) string {
	if w == nil {
		return query
	}
	return bindAuditSQL(query, w.postgres)
}

func (w *DatabaseWriter) bindSQLAudit(query string) string {
	if w == nil {
		return query
	}
	return bindAuditSQL(query, w.sqlAuditPostgres())
}

func (w *DatabaseWriter) sqlAuditDatabase() *sql.DB {
	if w != nil && w.sqlDB != nil {
		return w.sqlDB
	}
	if w != nil {
		return w.db
	}
	return nil
}

func (w *DatabaseWriter) sqlAuditPostgres() bool {
	if w != nil && w.sqlDB != nil {
		return w.sqlPostgres
	}
	return w != nil && w.postgres
}

func bindAuditSQL(query string, postgres bool) string {
	if !postgres || !strings.Contains(query, "?") {
		return query
	}
	var out strings.Builder
	out.Grow(len(query) + 16)
	parameter := 1
	for _, char := range query {
		if char == '?' {
			out.WriteByte('$')
			out.WriteString(strconv.Itoa(parameter))
			parameter++
			continue
		}
		out.WriteRune(char)
	}
	return out.String()
}

func (w *DatabaseWriter) auditInsertTimeout() time.Duration {
	if w != nil && w.writeTimeout > 0 {
		return w.writeTimeout
	}
	return defaultAuditWriteTimeout
}

func (w *DatabaseWriter) spoolRecords(sqlRecords []SQLRecord, encryptionRecords []EncryptionRecord) error {
	envelopes := make([]databaseEnvelope, 0, len(sqlRecords)+len(encryptionRecords))
	for index := range sqlRecords {
		record := sqlRecords[index]
		envelopes = append(envelopes, databaseEnvelope{SQL: &record})
	}
	for index := range encryptionRecords {
		record := encryptionRecords[index]
		envelopes = append(envelopes, databaseEnvelope{Encryption: &record})
	}
	return w.writeSpool(envelopes)
}

func (w *DatabaseWriter) writeSpool(envelopes []databaseEnvelope) error {
	w.spoolMu.Lock()
	defer w.spoolMu.Unlock()
	data, err := json.Marshal(envelopes)
	if err != nil {
		return err
	}
	payload := string(data)
	if w.cipher != nil {
		payload, err = w.cipher.encrypt(payload)
		if err != nil {
			return err
		}
	}
	sequence := w.spoolSequence.Add(1)
	base := filepath.Join(w.spoolDir, fmt.Sprintf("%020d-%020d", time.Now().UnixNano(), sequence))
	tempPath := base + ".tmp"
	path := base + ".spool"
	file, err := openSpoolFile(tempPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = file.WriteString(payload); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	if err = os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
	}
	return err
}

func (w *DatabaseWriter) readSpool(path string) ([]databaseEnvelope, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	payload := string(data)
	if strings.HasPrefix(payload, "enc:v1:") {
		decryptCiphers := w.decryptCiphers
		if len(decryptCiphers) == 0 && w.cipher != nil {
			decryptCiphers = []*valueCipher{w.cipher}
		}
		var lastErr error
		decrypted := false
		for _, cipher := range decryptCiphers {
			payload, lastErr = cipher.decrypt(payload)
			if lastErr == nil {
				decrypted = true
				break
			}
		}
		if !decrypted {
			if lastErr == nil {
				return nil, fmt.Errorf("audit spool is encrypted but no audit key is configured")
			}
			return nil, fmt.Errorf("decrypt audit spool: %w", lastErr)
		}
	}
	var envelopes []databaseEnvelope
	if err := json.Unmarshal([]byte(payload), &envelopes); err != nil {
		return nil, err
	}
	return envelopes, nil
}

func (w *DatabaseWriter) insertSQL(records []SQLRecord) error {
	if w.clickHouse != nil {
		return w.insertSQLClickHouse(records)
	}
	var metadataQuery, contentQuery strings.Builder
	metadataQuery.WriteString("INSERT INTO jm_sql_audit(id,created_at,username,client_ip,transaction_id,transaction_seq,database_name,command,operation,technical,success,error_message,duration_us,affected_rows,result_rows,process_pid,process_name,process_exe,process_command) VALUES ")
	contentQuery.WriteString("INSERT INTO jm_sql_audit_content(audit_id,original_sql,executed_sql) VALUES ")
	metadataArgs := make([]any, 0, len(records)*19)
	contentArgs := make([]any, 0, len(records)*3)
	for i, record := range records {
		if record.RecordID == 0 {
			record.RecordID = w.nextSQLAuditID(record.Timestamp)
		}
		if i != 0 {
			metadataQuery.WriteByte(',')
			contentQuery.WriteByte(',')
		}
		metadataQuery.WriteString("(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)")
		contentQuery.WriteString("(?,?,?)")
		originalSQL, err := w.encryptSQLText(truncateSQL(record.OriginalSQL))
		if err != nil {
			return err
		}
		executedSQL, err := w.encryptSQLText(truncateSQL(record.ExecutedSQL))
		if err != nil {
			return err
		}
		metadataArgs = append(metadataArgs, record.RecordID, record.Timestamp, record.Username, record.ClientIP,
			truncateText(record.TransactionID, 64), record.TransactionSeq, record.DatabaseName,
			record.Command, truncateText(record.Operation, 16), record.Technical,
			record.Success, truncateText(record.ErrorMessage, 512), record.DurationMicros,
			record.AffectedRows, record.ResultRows, record.ProcessPID,
			truncateText(record.ProcessName, 128), truncateText(record.ProcessExe, 512),
			truncateText(record.ProcessCommand, 1024))
		contentArgs = append(contentArgs, record.RecordID, originalSQL, executedSQL)
	}
	ctx, cancel := context.WithTimeout(context.Background(), w.auditInsertTimeout())
	defer cancel()
	tx, err := w.sqlAuditDatabase().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, w.bindSQLAudit(metadataQuery.String()), metadataArgs...); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, w.bindSQLAudit(contentQuery.String()), contentArgs...); err != nil {
		return err
	}
	return tx.Commit()
}

func (w *DatabaseWriter) insertEncryption(records []EncryptionRecord) error {
	var query strings.Builder
	if w.postgres {
		query.WriteString("INSERT INTO jm_encrypt_audit(created_at,username,client_ip,database_name,schema_name,table_name,logical_column,physical_column,algorithm,algorithm_id,operation,value_count,primary_key,plain_value,cipher_value,value_hash) VALUES ")
	} else {
		query.WriteString("INSERT IGNORE INTO jm_encrypt_audit(created_at,username,client_ip,database_name,schema_name,table_name,logical_column,physical_column,algorithm,algorithm_id,operation,value_count,primary_key,plain_value,cipher_value,value_hash) VALUES ")
	}
	args := make([]any, 0, len(records)*16)
	for i, record := range records {
		if i != 0 {
			query.WriteByte(',')
		}
		query.WriteString("(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)")
		plainValue, cipherValue := record.PlainValue, record.CipherValue
		if w.cipher != nil {
			var err error
			plainValue, err = w.cipher.encrypt(plainValue)
			if err != nil {
				return err
			}
			cipherValue, err = w.cipher.encrypt(cipherValue)
			if err != nil {
				return err
			}
		}
		args = append(args, record.Timestamp, record.Username, record.ClientIP, record.DatabaseName,
			record.SchemaName, record.TableName, record.LogicalColumn, record.PhysicalColumn,
			record.Algorithm, record.AlgorithmID, record.Operation, record.ValueCount,
			record.PrimaryKey, plainValue, cipherValue, record.ValueHash)
	}
	if w.postgres {
		query.WriteString(" ON CONFLICT DO NOTHING")
	}
	ctx, cancel := context.WithTimeout(context.Background(), w.auditInsertTimeout())
	defer cancel()
	_, err := w.db.ExecContext(ctx, w.bindSQL(query.String()), args...)
	return err
}

func truncateSQL(value string) string {
	if len(value) <= maxAuditedSQLBytes {
		return value
	}
	return value[:maxAuditedSQLBytes] + "/* truncated */"
}

func truncateText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}
