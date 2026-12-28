package audit

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"
)

var auditSchemaStatements = []string{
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
		KEY idx_jm_sql_audit_transaction (transaction_id, transaction_seq),
		KEY idx_jm_sql_audit_technical_operation_status (technical, operation, success),
		KEY idx_jm_sql_audit_search (technical, success, username, client_ip, process_name, transaction_id, database_name, operation)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	`CREATE TABLE IF NOT EXISTS jm_sql_audit_content (
		audit_id BIGINT NOT NULL PRIMARY KEY,
		original_sql MEDIUMTEXT NOT NULL,
		executed_sql MEDIUMTEXT NOT NULL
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
		KEY idx_jm_encrypt_audit_time (created_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
}

var postgresAuditSchemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS jm_sql_audit (
		id BIGSERIAL PRIMARY KEY,
		created_at TIMESTAMPTZ NOT NULL,
		username VARCHAR(128) NOT NULL,
		client_ip VARCHAR(64) NOT NULL,
		transaction_id VARCHAR(64) NOT NULL DEFAULT '',
		transaction_seq INTEGER NOT NULL DEFAULT 0,
		database_name VARCHAR(128) NOT NULL,
		command VARCHAR(32) NOT NULL,
		operation VARCHAR(16) NOT NULL DEFAULT '',
		technical BOOLEAN NOT NULL DEFAULT FALSE,
		success BOOLEAN NOT NULL,
		error_message VARCHAR(512) NOT NULL DEFAULT '',
		duration_us BIGINT NOT NULL,
		affected_rows BIGINT NOT NULL DEFAULT 0,
		result_rows BIGINT NOT NULL DEFAULT 0,
		process_pid BIGINT NOT NULL DEFAULT 0,
		process_name VARCHAR(128) NOT NULL DEFAULT '',
		process_exe VARCHAR(512) NOT NULL DEFAULT '',
		process_command VARCHAR(1024) NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX IF NOT EXISTS idx_jm_sql_audit_time ON jm_sql_audit(created_at)`,
	`CREATE INDEX IF NOT EXISTS idx_jm_sql_audit_transaction ON jm_sql_audit(transaction_id, transaction_seq)`,
	`CREATE INDEX IF NOT EXISTS idx_jm_sql_audit_technical_operation_status ON jm_sql_audit(technical, operation, success)`,
	`CREATE INDEX IF NOT EXISTS idx_jm_sql_audit_search ON jm_sql_audit(technical, success, username, client_ip, process_name, transaction_id, database_name, operation)`,
	`CREATE TABLE IF NOT EXISTS jm_sql_audit_content (
		audit_id BIGINT NOT NULL PRIMARY KEY,
		original_sql TEXT NOT NULL,
		executed_sql TEXT NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS jm_encrypt_audit (
		id BIGSERIAL PRIMARY KEY,
		created_at TIMESTAMPTZ NOT NULL,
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
		plain_value TEXT NOT NULL,
		cipher_value TEXT NOT NULL,
		value_hash CHAR(64) NOT NULL
	)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uniq_jm_encrypt_audit_value ON jm_encrypt_audit(database_name, table_name, primary_key, logical_column, algorithm_id, value_hash)`,
	`CREATE INDEX IF NOT EXISTS idx_jm_encrypt_audit_time ON jm_encrypt_audit(created_at)`,
}

func ensureAuditTables(ctx context.Context, db *sql.DB, postgres bool) error {
	statements := auditSchemaStatements
	if postgres {
		statements = postgresAuditSchemaStatements
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("create audit table: %w", err)
		}
	}
	return nil
}

// MigrateAuditSchema runs the idempotent audit table migration without
// starting the writer or cleanup goroutines. It is used by the maintenance CLI
// and as the first phase of NewDatabaseWriter.
func MigrateAuditSchema(ctx context.Context, dsn string) error {
	if strings.TrimSpace(dsn) == "" {
		return fmt.Errorf("empty audit database DSN")
	}
	db, postgres, err := openAuditDB(dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		return err
	}
	if err := ensureAuditTables(ctx, db, postgres); err != nil {
		return err
	}
	return ensureAuditColumns(ctx, db, postgres)
}

func isPostgresAuditDSN(dsn string) bool {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	return strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://")
}

func openAuditDB(dsn string) (*sql.DB, bool, error) {
	if isPostgresAuditDSN(dsn) {
		db, err := sql.Open("pgx", dsn)
		return db, true, err
	}
	db, err := sql.Open("mysql", normalizeAuditDSN(dsn, defaultAuditWriteTimeout))
	return db, false, err
}
