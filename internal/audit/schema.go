package audit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	mysqlDriver "github.com/go-sql-driver/mysql"
)

func ensureAuditColumns(ctx context.Context, db *sql.DB) error {
	var operationColumns int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_sql_audit' AND COLUMN_NAME='operation'").Scan(&operationColumns); err != nil {
		return err
	}
	if operationColumns == 0 {
		if _, err := db.ExecContext(ctx, "ALTER TABLE jm_sql_audit ADD COLUMN operation VARCHAR(16) NOT NULL DEFAULT '' AFTER command"); err != nil {
			return fmt.Errorf("migrate SQL audit operation column: %w", err)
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
	for indexName, columns := range map[string]string{
		"idx_jm_sql_audit_technical_operation_status": "technical, operation, success",
		"idx_jm_sql_audit_technical_status_operation": "technical, success, operation",
	} {
		var count int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_sql_audit' AND INDEX_NAME=?", indexName).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			if _, err := db.ExecContext(ctx, "ALTER TABLE jm_sql_audit ADD KEY "+indexName+" ("+columns+")"); err != nil {
				return fmt.Errorf("migrate SQL audit index %s: %w", indexName, err)
			}
		}
	}
	for _, indexName := range []string{
		"idx_jm_sql_audit_user",
		"idx_jm_sql_audit_database",
		"idx_jm_sql_audit_operation_time",
		"idx_jm_sql_audit_technical_time",
	} {
		if err := dropAuditIndex(ctx, db, "jm_sql_audit", indexName); err != nil {
			return err
		}
	}
	if err := dropAuditIndex(ctx, db, "jm_encrypt_audit", "idx_jm_encrypt_audit_column"); err != nil {
		return err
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
	return applyAuditColumnComments(ctx, db)
}

func dropAuditIndex(ctx context.Context, db *sql.DB, table, indexName string) error {
	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME=? AND INDEX_NAME=?", table, indexName).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		return nil
	}
	statement := "ALTER TABLE " + table + " DROP INDEX " + indexName + ", ALGORITHM=INPLACE, LOCK=NONE"
	if _, err := db.ExecContext(ctx, statement); err != nil {
		var mysqlErr *mysqlDriver.MySQLError
		if errors.As(err, &mysqlErr) && (mysqlErr.Number == 1845 || mysqlErr.Number == 1846) {
			if _, fallbackErr := db.ExecContext(ctx, "ALTER TABLE "+table+" DROP INDEX "+indexName); fallbackErr != nil {
				return fmt.Errorf("drop obsolete audit index %s.%s: %w", table, indexName, fallbackErr)
			}
			return nil
		}
		return fmt.Errorf("drop obsolete audit index %s.%s: %w", table, indexName, err)
	}
	return nil
}
