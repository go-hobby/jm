package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"data-safe/pkg/clickhouse"

	_ "github.com/go-sql-driver/mysql"
)

type ClickHouseMigrationResult struct {
	Rows  uint64
	MaxID uint64
}

func MigrateSQLAuditToClickHouse(ctx context.Context, mysqlDSN string, client *clickhouse.Client, batchSize int) (ClickHouseMigrationResult, error) {
	var result ClickHouseMigrationResult
	if client == nil {
		return result, fmt.Errorf("ClickHouse audit backend is not configured")
	}
	if strings.TrimSpace(mysqlDSN) == "" {
		return result, fmt.Errorf("SQL audit DSN is required")
	}
	if batchSize <= 0 || batchSize > 20000 {
		batchSize = 5000
	}
	if err := ensureClickHouseSQLAuditTable(ctx, client, auditRetentionDaysFromEnv()); err != nil {
		return result, err
	}
	table, err := client.Table("jm_sql_audit")
	if err != nil {
		return result, err
	}
	// MariaDB auto-increment IDs stay below 2^60. Runtime ClickHouse IDs use
	// microsecond timestamps in higher bits, so only legacy IDs participate in
	// backfill watermarks. This keeps a later MySQL-to-ClickHouse cutover
	// resumable after a rollback period.
	maxPayload, err := client.Query(ctx, "SELECT ifNull(max(id), 0) FROM "+table+" WHERE id < 1152921504606846976 FORMAT TabSeparated", nil)
	if err != nil {
		return result, err
	}
	result.MaxID, err = strconv.ParseUint(strings.TrimSpace(string(maxPayload)), 10, 64)
	if err != nil {
		return result, fmt.Errorf("parse ClickHouse max audit id: %w", err)
	}
	auditDB, postgres, err := openAuditDB(mysqlDSN)
	if err != nil {
		return result, err
	}
	defer auditDB.Close()
	if err := auditDB.PingContext(ctx); err != nil {
		return result, err
	}
	var legacySQLColumns int
	legacyQuery := `SELECT COUNT(*) FROM information_schema.COLUMNS
		WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_sql_audit'
		  AND COLUMN_NAME IN ('original_sql','executed_sql')`
	if postgres {
		legacyQuery = `SELECT COUNT(*) FROM information_schema.columns
			WHERE table_schema=CURRENT_SCHEMA() AND table_name='jm_sql_audit'
			  AND column_name IN ('original_sql','executed_sql')`
	}
	if err := auditDB.QueryRowContext(ctx, legacyQuery).Scan(&legacySQLColumns); err != nil {
		return result, err
	}
	selectSQL := `SELECT id,
			DATE_FORMAT(created_at, '%Y-%m-%d %H:%i:%s.%f'),
			username, client_ip, transaction_id, transaction_seq, database_name,
			command, operation, technical, original_sql, executed_sql, success,
			error_message, duration_us, affected_rows, result_rows, process_pid,
			process_name, process_exe, process_command
			FROM jm_sql_audit WHERE id > ? ORDER BY id LIMIT ?`
	if legacySQLColumns == 0 {
		selectSQL = `SELECT a.id,
			DATE_FORMAT(a.created_at, '%Y-%m-%d %H:%i:%s.%f'),
			a.username, a.client_ip, a.transaction_id, a.transaction_seq, a.database_name,
			a.command, a.operation, a.technical, c.original_sql, c.executed_sql, a.success,
			a.error_message, a.duration_us, a.affected_rows, a.result_rows, a.process_pid,
			a.process_name, a.process_exe, a.process_command
			FROM jm_sql_audit a
			LEFT JOIN jm_sql_audit_content c ON c.audit_id = a.id
			WHERE a.id > ? ORDER BY a.id LIMIT ?`
	}
	if postgres {
		createdAtExpr := "to_char(a.created_at, 'YYYY-MM-DD HH24:MI:SS.US')"
		selectSQL = `SELECT a.id, ` + createdAtExpr + `,
			a.username, a.client_ip, a.transaction_id, a.transaction_seq, a.database_name,
			a.command, a.operation, a.technical, c.original_sql, c.executed_sql, a.success,
			a.error_message, a.duration_us, a.affected_rows, a.result_rows, a.process_pid,
			a.process_name, a.process_exe, a.process_command
			FROM jm_sql_audit a
			LEFT JOIN jm_sql_audit_content c ON c.audit_id = a.id
			WHERE a.id > ? ORDER BY a.id LIMIT ?`
	}
	for {
		rows, err := auditDB.QueryContext(ctx, bindAuditSQL(selectSQL, postgres), result.MaxID, batchSize)
		if err != nil {
			return result, err
		}
		var body bytes.Buffer
		encoder := json.NewEncoder(&body)
		batchCount := 0
		for rows.Next() {
			var id uint64
			var createdAt, username, clientIP, transactionID, databaseName, command, operation string
			var originalSQL, executedSQL, errorMessage, processName, processExe, processCommand string
			var transactionSeq int
			var technical, success bool
			var durationUS, affectedRows, resultRows, processPID int64
			if err := rows.Scan(&id, &createdAt, &username, &clientIP, &transactionID, &transactionSeq,
				&databaseName, &command, &operation, &technical, &originalSQL, &executedSQL,
				&success, &errorMessage, &durationUS, &affectedRows, &resultRows, &processPID,
				&processName, &processExe, &processCommand); err != nil {
				rows.Close()
				return result, err
			}
			if err := encoder.Encode(clickHouseSQLRecord{
				ID: id, CreatedAt: createdAt, Username: username, ClientIP: clientIP,
				TransactionID: transactionID, TransactionSeq: transactionSeq,
				DatabaseName: databaseName, Command: command, Operation: operation,
				Technical: boolToUint8(technical), OriginalSQL: originalSQL, ExecutedSQL: executedSQL,
				Success: boolToUint8(success), ErrorMessage: errorMessage, DurationUS: durationUS,
				AffectedRows: affectedRows, ResultRows: resultRows, ProcessPID: processPID,
				ProcessName: processName, ProcessExe: processExe, ProcessCmd: processCommand,
			}); err != nil {
				rows.Close()
				return result, err
			}
			result.MaxID = id
			batchCount++
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return result, err
		}
		rows.Close()
		if batchCount == 0 {
			break
		}
		if err := client.InsertJSONEachRow(ctx, "jm_sql_audit", nil, body.Bytes()); err != nil {
			return result, err
		}
		result.Rows += uint64(batchCount)
	}
	return result, nil
}
