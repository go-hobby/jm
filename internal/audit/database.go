package audit

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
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

	_ "github.com/go-sql-driver/mysql"
)

const maxAuditedSQLBytes = 1 << 20
const defaultAuditRetentionDays = 7
const auditCleanupBatchSize = 5000
const auditCleanupMaxBatches = 10

type SQLRecord struct {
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

// DatabaseWriter persists SQL and field operation records without blocking
// the client query path. If the audit database is unavailable, records are
// counted as dropped and the proxy continues serving queries.
type DatabaseWriter struct {
	db             *sql.DB
	queue          chan databaseEnvelope
	spoolQueue     chan databaseEnvelope
	done           chan struct{}
	spoolDone      chan struct{}
	Dropped        atomic.Uint64
	Spooled        atomic.Uint64
	cipher         *valueCipher
	decryptCiphers []*valueCipher
	encryptSQL     bool
	backpressure   bool
	spoolDir       string
	retention      time.Duration
	lastCleanup    time.Time
	spoolSequence  atomic.Uint64
	spoolMu        sync.Mutex
}

type valueCipher struct{ aead cipher.AEAD }

func (w *DatabaseWriter) SpoolQueueDepth() int {
	if w == nil {
		return 0
	}
	return len(w.spoolQueue)
}

func newValueCipher(keyText string) (*valueCipher, error) {
	keyText = strings.TrimSpace(keyText)
	if keyText == "" {
		return nil, nil
	}
	var key []byte
	var err error
	if decoded, decodeErr := hex.DecodeString(keyText); decodeErr == nil && len(decoded) == 32 {
		key = decoded
	} else if decoded, decodeErr := base64.StdEncoding.DecodeString(keyText); decodeErr == nil && len(decoded) == 32 {
		key = decoded
	} else {
		err = fmt.Errorf("JM_AUDIT_ENCRYPTION_KEY must be 32-byte hex or base64")
	}
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &valueCipher{aead: aead}, nil
}

func auditValueCiphersFromEnv() ([]*valueCipher, error) {
	keyTexts := make([]string, 0, 4)
	keyTexts = append(keyTexts, strings.TrimSpace(os.Getenv("JM_AUDIT_ENCRYPTION_KEY")))
	for _, keyText := range strings.Split(os.Getenv("JM_AUDIT_ENCRYPTION_OLD_KEYS"), ",") {
		keyTexts = append(keyTexts, strings.TrimSpace(keyText))
	}
	ciphers := make([]*valueCipher, 0, len(keyTexts))
	for _, keyText := range keyTexts {
		if keyText == "" {
			continue
		}
		cipher, err := newValueCipher(keyText)
		if err != nil {
			return nil, err
		}
		ciphers = append(ciphers, cipher)
	}
	return ciphers, nil
}

func (c *valueCipher) encrypt(value string) (string, error) {
	if c == nil || value == "" {
		return value, nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(value), []byte("jm-audit-v1"))
	return "enc:v1:" + base64.StdEncoding.EncodeToString(sealed), nil
}

func (c *valueCipher) decrypt(value string) (string, error) {
	if c == nil || !strings.HasPrefix(value, "enc:v1:") {
		return value, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, "enc:v1:"))
	if err != nil || len(raw) < c.aead.NonceSize() {
		return "", fmt.Errorf("invalid encrypted audit value")
	}
	nonce := raw[:c.aead.NonceSize()]
	plain, err := c.aead.Open(nil, nonce, raw[c.aead.NonceSize():], []byte("jm-audit-v1"))
	return string(plain), err
}

// DecryptAuditValue decrypts a database value produced with JM_AUDIT_ENCRYPTION_KEY.
func DecryptAuditValue(keyText, value string) (string, error) {
	c, err := newValueCipher(keyText)
	if err != nil {
		return "", err
	}
	if c == nil {
		return "", fmt.Errorf("audit encryption key is required")
	}
	return c.decrypt(value)
}

// DecryptAuditValueWithKeyRing tries the current key followed by configured
// historical keys. This keeps field recovery records readable during rotation.
func DecryptAuditValueWithKeyRing(keyTexts []string, value string) (string, error) {
	var lastErr error
	for _, keyText := range keyTexts {
		c, err := newValueCipher(keyText)
		if err != nil {
			return "", err
		}
		if c == nil {
			continue
		}
		plain, err := c.decrypt(value)
		if err == nil {
			return plain, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		return "", fmt.Errorf("audit encryption key is required")
	}
	return "", fmt.Errorf("no configured audit key could decrypt the value: %w", lastErr)
}

func NewDatabaseWriter(ctx context.Context, dsn string) (*DatabaseWriter, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("empty audit database DSN")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(30 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	valueCrypts, err := auditValueCiphersFromEnv()
	if err != nil {
		db.Close()
		return nil, err
	}
	var valueCrypt *valueCipher
	if len(valueCrypts) != 0 {
		valueCrypt = valueCrypts[0]
	}
	if valueCrypt == nil && os.Getenv("JM_AUDIT_REQUIRE_ENCRYPTION") == "1" {
		db.Close()
		return nil, fmt.Errorf("JM_AUDIT_ENCRYPTION_KEY is required when JM_AUDIT_REQUIRE_ENCRYPTION=1")
	}
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS jm_sql_audit (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			created_at DATETIME(6) NOT NULL,
			username VARCHAR(128) NOT NULL,
			client_ip VARCHAR(64) NOT NULL,
			transaction_id VARCHAR(64) NOT NULL DEFAULT '',
			transaction_seq INT NOT NULL DEFAULT 0,
			database_name VARCHAR(128) NOT NULL,
			command VARCHAR(32) NOT NULL,
			operation VARCHAR(16) NOT NULL DEFAULT '',
			technical TINYINT(1) NOT NULL DEFAULT 0,
			original_sql MEDIUMTEXT NOT NULL,
			executed_sql MEDIUMTEXT NOT NULL,
			success TINYINT(1) NOT NULL,
			error_message VARCHAR(512) NOT NULL DEFAULT '',
			duration_us BIGINT NOT NULL,
			affected_rows BIGINT NOT NULL DEFAULT 0,
			result_rows BIGINT NOT NULL DEFAULT 0,
			process_pid BIGINT NOT NULL DEFAULT 0,
			process_name VARCHAR(128) NOT NULL DEFAULT '',
			process_exe VARCHAR(512) NOT NULL DEFAULT '',
			process_command VARCHAR(1024) NOT NULL DEFAULT '',
			KEY idx_jm_sql_audit_time (created_at),
			KEY idx_jm_sql_audit_user (username, created_at),
			KEY idx_jm_sql_audit_database (database_name, created_at),
			KEY idx_jm_sql_audit_operation_time (operation, created_at),
			KEY idx_jm_sql_audit_transaction (transaction_id, transaction_seq),
			KEY idx_jm_sql_audit_technical_time (technical, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE IF NOT EXISTS jm_encrypt_audit (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			created_at DATETIME(6) NOT NULL,
			username VARCHAR(128) NOT NULL,
			client_ip VARCHAR(64) NOT NULL,
			database_name VARCHAR(128) NOT NULL,
			schema_name VARCHAR(128) NOT NULL,
			table_name VARCHAR(128) NOT NULL,
			logical_column VARCHAR(128) NOT NULL,
			physical_column VARCHAR(128) NOT NULL,
			algorithm VARCHAR(64) NOT NULL,
			algorithm_id VARCHAR(64) NOT NULL,
			operation VARCHAR(16) NOT NULL,
			value_count BIGINT NOT NULL,
			primary_key TEXT NOT NULL,
			plain_value LONGTEXT NOT NULL,
			cipher_value LONGTEXT NOT NULL,
			value_hash CHAR(64) NOT NULL,
			UNIQUE KEY uniq_jm_encrypt_audit_value (database_name(64), table_name(64), primary_key(128), logical_column(64), algorithm_id(32), value_hash),
			KEY idx_jm_encrypt_audit_time (created_at),
			KEY idx_jm_encrypt_audit_column (database_name, table_name, logical_column, created_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			db.Close()
			return nil, fmt.Errorf("create audit table: %w", err)
		}
	}
	if err := ensureAuditColumns(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	encryptSQL := sqlAuditEncryptionEnabled()
	if encryptSQL && valueCrypt == nil {
		db.Close()
		return nil, fmt.Errorf("JM_AUDIT_ENCRYPTION_KEY is required when JM_AUDIT_SQL_ENCRYPTION=1")
	}
	spoolDir := strings.TrimSpace(os.Getenv("JM_AUDIT_SPOOL_DIR"))
	if spoolDir == "" {
		spoolDir = "/tmp/jm-audit-spool"
	}
	if err := os.MkdirAll(spoolDir, 0o700); err != nil {
		db.Close()
		return nil, fmt.Errorf("create audit spool: %w", err)
	}
	retention := auditRetentionFromEnv()
	queuePolicy := strings.ToLower(strings.TrimSpace(os.Getenv("JM_AUDIT_QUEUE_POLICY")))
	writer := &DatabaseWriter{
		db: db, queue: make(chan databaseEnvelope, 4096),
		spoolQueue: make(chan databaseEnvelope, 131072),
		done:       make(chan struct{}), spoolDone: make(chan struct{}),
		cipher: valueCrypt, decryptCiphers: valueCrypts,
		encryptSQL: encryptSQL, backpressure: queuePolicy != "drop",
		spoolDir: spoolDir, retention: retention,
	}
	if encryptSQL {
		if err := writer.encryptExistingSQL(ctx); err != nil {
			db.Close()
			return nil, fmt.Errorf("encrypt existing SQL audit records: %w", err)
		}
	}
	go writer.run()
	go writer.runSpool()
	return writer, nil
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

func (w *DatabaseWriter) encryptExistingSQL(ctx context.Context) error {
	for {
		rows, err := w.db.QueryContext(ctx, `SELECT id,original_sql,executed_sql
			FROM jm_sql_audit
			WHERE (original_sql <> '' AND original_sql NOT LIKE 'enc:v1:%')
			   OR (executed_sql <> '' AND executed_sql NOT LIKE 'enc:v1:%')
			ORDER BY id LIMIT 500`)
		if err != nil {
			return err
		}
		type pendingSQL struct {
			id                 int64
			original, executed string
		}
		pending := make([]pendingSQL, 0, 500)
		for rows.Next() {
			var item pendingSQL
			if err := rows.Scan(&item.id, &item.original, &item.executed); err != nil {
				rows.Close()
				return err
			}
			pending = append(pending, item)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(pending) == 0 {
			return nil
		}
		tx, err := w.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		for _, item := range pending {
			original, err := w.encryptSQLText(item.original)
			if err != nil {
				_ = tx.Rollback()
				return err
			}
			executed, err := w.encryptSQLText(item.executed)
			if err != nil {
				_ = tx.Rollback()
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE jm_sql_audit SET original_sql=?, executed_sql=? WHERE id=?", original, executed, item.id); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
}

func auditRetentionFromEnv() time.Duration {
	value := strings.TrimSpace(os.Getenv("JM_AUDIT_RETENTION_DAYS"))
	if value == "" {
		return defaultAuditRetentionDays * 24 * time.Hour
	}
	days, err := strconv.Atoi(value)
	if err != nil {
		return defaultAuditRetentionDays * 24 * time.Hour
	}
	if days <= 0 {
		return 0
	}
	return time.Duration(days) * 24 * time.Hour
}

func ensureAuditColumns(ctx context.Context, db *sql.DB) error {
	var operationColumns int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_sql_audit' AND COLUMN_NAME='operation'").Scan(&operationColumns); err != nil {
		return err
	}
	if operationColumns == 0 {
		if _, err := db.ExecContext(ctx, "ALTER TABLE jm_sql_audit ADD COLUMN operation VARCHAR(16) NOT NULL DEFAULT '' AFTER command"); err != nil {
			return fmt.Errorf("migrate SQL audit operation column: %w", err)
		}
	}
	for {
		result, err := db.ExecContext(ctx, `UPDATE jm_sql_audit SET operation=CASE
			WHEN UPPER(TRIM(original_sql)) LIKE 'INSERT %' OR UPPER(TRIM(original_sql)) LIKE 'REPLACE %' THEN 'INSERT'
			WHEN UPPER(TRIM(original_sql)) LIKE 'UPDATE %' THEN 'UPDATE'
			WHEN UPPER(TRIM(original_sql)) LIKE 'DELETE %' THEN 'DELETE'
			WHEN UPPER(TRIM(original_sql)) LIKE 'SELECT %' OR UPPER(TRIM(original_sql)) LIKE 'SHOW %'
				OR UPPER(TRIM(original_sql)) LIKE 'DESCRIBE %' OR UPPER(TRIM(original_sql)) LIKE 'DESC %'
				OR UPPER(TRIM(original_sql)) LIKE 'EXPLAIN %' THEN 'QUERY'
			WHEN UPPER(TRIM(original_sql)) LIKE 'CREATE %' OR UPPER(TRIM(original_sql)) LIKE 'ALTER %'
				OR UPPER(TRIM(original_sql)) LIKE 'DROP %' OR UPPER(TRIM(original_sql)) LIKE 'TRUNCATE %'
				OR UPPER(TRIM(original_sql)) LIKE 'RENAME %' THEN 'DDL'
			WHEN UPPER(TRIM(original_sql)) LIKE 'START %' OR UPPER(TRIM(original_sql)) LIKE 'BEGIN%'
				OR UPPER(TRIM(original_sql)) LIKE 'COMMIT%' OR UPPER(TRIM(original_sql)) LIKE 'ROLLBACK%'
				OR UPPER(TRIM(original_sql)) LIKE 'SAVEPOINT %' OR UPPER(TRIM(original_sql)) LIKE 'RELEASE %'
				OR UPPER(TRIM(original_sql)) LIKE 'SET %' OR UPPER(TRIM(original_sql)) LIKE 'USE %' THEN 'CONTROL'
			ELSE 'OTHER' END WHERE operation='' LIMIT 5000`)
		if err != nil {
			return fmt.Errorf("backfill SQL audit operation: %w", err)
		}
		updated, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if updated == 0 {
			break
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE jm_sql_audit SET operation=CASE
		WHEN UPPER(original_sql) REGEXP '^[[:space:]]*INSERT([[:space:](]|$)' OR UPPER(original_sql) REGEXP '^[[:space:]]*REPLACE([[:space:](]|$)' THEN 'INSERT'
		WHEN UPPER(original_sql) REGEXP '^[[:space:]]*UPDATE[[:space:]]' THEN 'UPDATE'
		WHEN UPPER(original_sql) REGEXP '^[[:space:]]*DELETE[[:space:]]' THEN 'DELETE'
		WHEN UPPER(original_sql) REGEXP '^[[:space:]]*SELECT([[:space:](]|$)' OR UPPER(original_sql) REGEXP '^[[:space:]]*(SHOW|DESCRIBE|DESC|EXPLAIN)[[:space:]]' THEN 'QUERY'
		ELSE operation END
		WHERE operation='OTHER' AND (
			UPPER(original_sql) REGEXP '^[[:space:]]*INSERT([[:space:](]|$)'
			OR UPPER(original_sql) REGEXP '^[[:space:]]*REPLACE([[:space:](]|$)'
			OR UPPER(original_sql) REGEXP '^[[:space:]]*UPDATE[[:space:]]'
			OR UPPER(original_sql) REGEXP '^[[:space:]]*DELETE[[:space:]]'
			OR UPPER(original_sql) REGEXP '^[[:space:]]*SELECT([[:space:](]|$)'
			OR UPPER(original_sql) REGEXP '^[[:space:]]*(SHOW|DESCRIBE|DESC|EXPLAIN)[[:space:]]'
		)`); err != nil {
		return fmt.Errorf("correct multiline SQL audit operations: %w", err)
	}
	var operationIndexes int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_sql_audit' AND INDEX_NAME='idx_jm_sql_audit_operation_time'").Scan(&operationIndexes); err != nil {
		return err
	}
	if operationIndexes == 0 {
		if _, err := db.ExecContext(ctx, "ALTER TABLE jm_sql_audit ADD KEY idx_jm_sql_audit_operation_time (operation, created_at)"); err != nil {
			return fmt.Errorf("migrate SQL audit operation index: %w", err)
		}
	}
	var technicalColumns int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_sql_audit' AND COLUMN_NAME='technical'").Scan(&technicalColumns); err != nil {
		return err
	}
	if technicalColumns == 0 {
		if _, err := db.ExecContext(ctx, "ALTER TABLE jm_sql_audit ADD COLUMN technical TINYINT(1) NOT NULL DEFAULT 0"); err != nil {
			return fmt.Errorf("migrate SQL audit technical column: %w", err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE jm_sql_audit SET technical=1
			WHERE command='COM_STMT_PREPARE' OR (
				command='COM_QUERY' AND (
					UPPER(TRIM(original_sql)) IN (
						'START TRANSACTION','START TRANSACTION;','BEGIN','BEGIN;','BEGIN WORK','BEGIN WORK;',
						'COMMIT','COMMIT;','COMMIT WORK','COMMIT WORK;',
						'ROLLBACK','ROLLBACK;','ROLLBACK WORK','ROLLBACK WORK;'
					) OR UPPER(TRIM(original_sql)) LIKE 'SAVEPOINT %'
					  OR UPPER(TRIM(original_sql)) LIKE 'RELEASE SAVEPOINT %'
					  OR UPPER(TRIM(original_sql)) LIKE 'ROLLBACK TO %'
					  OR UPPER(TRIM(original_sql)) LIKE 'ROLLBACK WORK TO %'
				)
			)`); err != nil {
			return fmt.Errorf("backfill SQL audit technical records: %w", err)
		}
	}
	var technicalIndexes int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_sql_audit' AND INDEX_NAME='idx_jm_sql_audit_technical_time'").Scan(&technicalIndexes); err != nil {
		return err
	}
	if technicalIndexes == 0 {
		if _, err := db.ExecContext(ctx, "ALTER TABLE jm_sql_audit ADD KEY idx_jm_sql_audit_technical_time (technical, created_at)"); err != nil {
			return fmt.Errorf("migrate SQL audit technical index: %w", err)
		}
	}
	var transactionIndexes int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_sql_audit' AND INDEX_NAME='idx_jm_sql_audit_transaction'").Scan(&transactionIndexes); err != nil {
		return err
	}
	if transactionIndexes == 0 {
		if _, err := db.ExecContext(ctx, "ALTER TABLE jm_sql_audit ADD KEY idx_jm_sql_audit_transaction (transaction_id, transaction_seq)"); err != nil {
			return fmt.Errorf("migrate SQL audit transaction index: %w", err)
		}
	}
	for column, definition := range map[string]string{
		"transaction_id":  "VARCHAR(64) NOT NULL DEFAULT ''",
		"transaction_seq": "INT NOT NULL DEFAULT 0",
		"process_pid":     "BIGINT NOT NULL DEFAULT 0",
		"process_name":    "VARCHAR(128) NOT NULL DEFAULT ''",
		"process_exe":     "VARCHAR(512) NOT NULL DEFAULT ''",
		"process_command": "VARCHAR(1024) NOT NULL DEFAULT ''",
	} {
		var count int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_sql_audit' AND COLUMN_NAME=?", column).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			if _, err := db.ExecContext(ctx, "ALTER TABLE jm_sql_audit ADD COLUMN "+column+" "+definition); err != nil {
				return fmt.Errorf("migrate SQL audit column %s: %w", column, err)
			}
		}
	}
	for column, definition := range map[string]string{
		"primary_key":  "TEXT NOT NULL",
		"plain_value":  "LONGTEXT NOT NULL",
		"cipher_value": "LONGTEXT NOT NULL",
		"value_hash":   "CHAR(64) NOT NULL DEFAULT ''",
	} {
		var count int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_encrypt_audit' AND COLUMN_NAME=?", column).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			if _, err := db.ExecContext(ctx, "ALTER TABLE jm_encrypt_audit ADD COLUMN "+column+" "+definition); err != nil {
				return fmt.Errorf("migrate audit column %s: %w", column, err)
			}
		}
	}
	var indexes int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_encrypt_audit' AND INDEX_NAME='uniq_jm_encrypt_audit_value'").Scan(&indexes); err != nil {
		return err
	}
	if indexes == 0 {
		_, err := db.ExecContext(ctx, "ALTER TABLE jm_encrypt_audit ADD UNIQUE KEY uniq_jm_encrypt_audit_value (database_name(64),table_name(64),primary_key(128),logical_column(64),algorithm_id(32),value_hash)")
		if err != nil {
			return fmt.Errorf("migrate audit deduplication index: %w", err)
		}
	}
	return nil
}

func (w *DatabaseWriter) RecordSQL(record SQLRecord) {
	if w == nil {
		return
	}
	if record.Timestamp.IsZero() {
		record.Timestamp = time.Now().UTC()
	}
	select {
	case w.queue <- databaseEnvelope{SQL: &record}:
	default:
		w.enqueueSpool(databaseEnvelope{SQL: &record})
	}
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
	w.db.Close()
}

// runSpool moves fallback persistence off the client response path. Records
// are grouped into a single encrypted, fsynced spool file instead of doing
// one synchronous fsync per query.
func (w *DatabaseWriter) runSpool() {
	defer close(w.spoolDone)
	ticker := time.NewTicker(500 * time.Millisecond)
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
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	var sqlRecords []SQLRecord
	var encryptionRecords []EncryptionRecord
	flush := func() {
		if len(sqlRecords) != 0 {
			if err := w.insertSQL(sqlRecords); err != nil {
				if spoolErr := w.spoolRecords(sqlRecords, nil); spoolErr != nil {
					w.Dropped.Add(uint64(len(sqlRecords)))
				} else {
					w.Spooled.Add(uint64(len(sqlRecords)))
				}
			}
			sqlRecords = sqlRecords[:0]
		}
		if len(encryptionRecords) != 0 {
			if err := w.insertEncryption(encryptionRecords); err != nil {
				if spoolErr := w.spoolRecords(nil, encryptionRecords); spoolErr != nil {
					w.Dropped.Add(uint64(len(encryptionRecords)))
				} else {
					w.Spooled.Add(uint64(len(encryptionRecords)))
				}
			}
			encryptionRecords = encryptionRecords[:0]
		}
	}
	replay := func() {
		w.spoolMu.Lock()
		defer w.spoolMu.Unlock()
		paths, _ := filepath.Glob(filepath.Join(w.spoolDir, "*.spool"))
		sort.Strings(paths)
		for _, path := range paths {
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
			replayed := true
			for start := 0; start < len(sqlRecords); start += 100 {
				end := start + 100
				if end > len(sqlRecords) {
					end = len(sqlRecords)
				}
				if w.insertSQL(sqlRecords[start:end]) != nil {
					replayed = false
					break
				}
			}
			if !replayed {
				continue
			}
			for start := 0; start < len(encryptionRecords); start += 100 {
				end := start + 100
				if end > len(encryptionRecords) {
					end = len(encryptionRecords)
				}
				if w.insertEncryption(encryptionRecords[start:end]) != nil {
					replayed = false
					break
				}
			}
			if !replayed {
				continue
			}
			_ = os.Remove(path)
		}
	}
	cleanup := func() {
		if w.retention <= 0 || time.Since(w.lastCleanup) < time.Minute {
			return
		}
		w.lastCleanup = time.Now()
		cutoff := time.Now().UTC().Add(-w.retention)
		for _, table := range []string{"jm_sql_audit", "jm_encrypt_audit"} {
			for batch := 0; batch < auditCleanupMaxBatches; batch++ {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				result, err := w.db.ExecContext(ctx, "DELETE FROM "+table+" WHERE created_at < ? ORDER BY id LIMIT ?", cutoff, auditCleanupBatchSize)
				cancel()
				if err != nil {
					break
				}
				deleted, _ := result.RowsAffected()
				if deleted < auditCleanupBatchSize {
					break
				}
			}
		}
	}
	for {
		select {
		case event, ok := <-w.queue:
			if !ok {
				flush()
				return
			}
			if event.SQL != nil {
				sqlRecords = append(sqlRecords, *event.SQL)
			}
			if event.Encryption != nil {
				encryptionRecords = append(encryptionRecords, *event.Encryption)
			}
			if len(sqlRecords)+len(encryptionRecords) >= 100 {
				flush()
			}
		case <-ticker.C:
			replay()
			flush()
			cleanup()
		}
	}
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
	path := filepath.Join(w.spoolDir, fmt.Sprintf("%020d-%020d.spool", time.Now().UnixNano(), sequence))
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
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
		_ = os.Remove(path)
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
	var query strings.Builder
	query.WriteString("INSERT INTO jm_sql_audit(created_at,username,client_ip,transaction_id,transaction_seq,database_name,command,operation,technical,original_sql,executed_sql,success,error_message,duration_us,affected_rows,result_rows,process_pid,process_name,process_exe,process_command) VALUES ")
	args := make([]any, 0, len(records)*20)
	for i, record := range records {
		if i != 0 {
			query.WriteByte(',')
		}
		query.WriteString("(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)")
		originalSQL, err := w.encryptSQLText(truncateSQL(record.OriginalSQL))
		if err != nil {
			return err
		}
		executedSQL, err := w.encryptSQLText(truncateSQL(record.ExecutedSQL))
		if err != nil {
			return err
		}
		args = append(args, record.Timestamp, record.Username, record.ClientIP,
			truncateText(record.TransactionID, 64), record.TransactionSeq, record.DatabaseName,
			record.Command, truncateText(record.Operation, 16), record.Technical,
			originalSQL, executedSQL,
			record.Success, truncateText(record.ErrorMessage, 512), record.DurationMicros,
			record.AffectedRows, record.ResultRows, record.ProcessPID,
			truncateText(record.ProcessName, 128), truncateText(record.ProcessExe, 512),
			truncateText(record.ProcessCommand, 1024))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := w.db.ExecContext(ctx, query.String(), args...)
	return err
}

func (w *DatabaseWriter) insertEncryption(records []EncryptionRecord) error {
	var query strings.Builder
	query.WriteString("INSERT IGNORE INTO jm_encrypt_audit(created_at,username,client_ip,database_name,schema_name,table_name,logical_column,physical_column,algorithm,algorithm_id,operation,value_count,primary_key,plain_value,cipher_value,value_hash) VALUES ")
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := w.db.ExecContext(ctx, query.String(), args...)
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
