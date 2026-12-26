package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"data-safe/pkg/clickhouse"
)

type clickHouseAuditRow struct {
	ID             uint64 `json:"id"`
	CreatedAt      string `json:"created_at"`
	Username       string `json:"username"`
	ClientIP       string `json:"client_ip"`
	TransactionID  string `json:"transaction_id"`
	TransactionSeq int    `json:"transaction_seq"`
	DatabaseName   string `json:"database_name"`
	Command        string `json:"command"`
	Operation      string `json:"operation"`
	Technical      uint8  `json:"technical"`
	OriginalSQL    string `json:"original_sql"`
	ExecutedSQL    string `json:"executed_sql"`
	Success        uint8  `json:"success"`
	ErrorMessage   string `json:"error_message"`
	DurationUS     int64  `json:"duration_us"`
	AffectedRows   int64  `json:"affected_rows"`
	ResultRows     int64  `json:"result_rows"`
	CallerPID      int64  `json:"process_pid"`
	ProcessName    string `json:"process_name"`
	ProcessExe     string `json:"process_exe"`
	ProcessCommand string `json:"process_command"`
}

func clickHouseAuditClient() (*clickhouse.Client, bool, error) {
	config := clickhouse.ActiveConfig()
	if !config.Enabled() {
		return nil, false, nil
	}
	client, err := clickhouse.New(config)
	if err != nil {
		return nil, false, err
	}
	return client, true, nil
}

func clickHouseSearchClause(encrypted bool) string {
	columns := []string{
		"username", "client_ip", "process_name", "process_exe",
		"process_command", "transaction_id", "database_name", "operation",
	}
	if !encrypted {
		columns = append(columns, "original_sql", "executed_sql")
	}
	conditions := make([]string, 0, len(columns))
	for _, column := range columns {
		conditions = append(conditions, "positionCaseInsensitive(toString("+column+"), {search:String}) > 0")
	}
	return "(" + strings.Join(conditions, " OR ") + ")"
}

func clickHouseAuditFilters(status, search, operation string, includeTechnical bool) (string, map[string]string) {
	conditions := []string{"1 = 1"}
	params := map[string]string{}
	if !includeTechnical {
		conditions = append(conditions, "technical = 0")
	}
	switch strings.ToUpper(strings.TrimSpace(operation)) {
	case "QUERY", "INSERT", "UPDATE", "DELETE", "DDL", "CONTROL", "OTHER":
		conditions = append(conditions, "operation = {operation:String}")
		params["operation"] = strings.ToUpper(strings.TrimSpace(operation))
	}
	switch status {
	case "success":
		conditions = append(conditions, "success = 1")
	case "failed":
		conditions = append(conditions, "success = 0")
	}
	if search != "" {
		conditions = append(conditions, clickHouseSearchClause(SQLAuditEncryptionEnabled()))
		params["search"] = search
	}
	return strings.Join(conditions, " AND "), params
}

func parseClickHouseUInt(payload []byte) (uint64, error) {
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 {
		return 0, nil
	}
	var row struct {
		Count json.RawMessage `json:"count"`
	}
	if err := json.Unmarshal(payload, &row); err != nil {
		return 0, err
	}
	raw := strings.Trim(strings.TrimSpace(string(row.Count)), `"`)
	return strconv.ParseUint(raw, 10, 64)
}

func decodeClickHouseAuditRows(payload []byte) ([]SQLAuditRecord, error) {
	records := make([]SQLAuditRecord, 0)
	decoder := json.NewDecoder(bytes.NewReader(payload))
	for decoder.More() {
		var row clickHouseAuditRow
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		records = append(records, SQLAuditRecord{
			ID: int64(row.ID), CreatedAt: row.CreatedAt, Username: row.Username,
			ClientIP: row.ClientIP, TransactionID: row.TransactionID,
			TransactionSeq: row.TransactionSeq, DatabaseName: row.DatabaseName,
			Command: row.Command, Operation: row.Operation, Technical: row.Technical != 0,
			OriginalSQL: row.OriginalSQL, ExecutedSQL: row.ExecutedSQL,
			Success: row.Success != 0, ErrorMessage: row.ErrorMessage,
			DurationUS: row.DurationUS, AffectedRows: row.AffectedRows,
			ResultRows: row.ResultRows, CallerPID: row.CallerPID,
			ProcessName: row.ProcessName, ProcessExe: row.ProcessExe,
			ProcessCommand: row.ProcessCommand,
		})
	}
	return records, nil
}

func (SQLAuditRecord) listClickHouse(client *clickhouse.Client, page, size int, status, search, operation string, includeTechnical bool) ([]SQLAuditRecord, int64, error) {
	table, err := client.Table("jm_sql_audit")
	if err != nil {
		return nil, 0, err
	}
	where, params := clickHouseAuditFilters(status, search, operation, includeTechnical)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	countPayload, err := client.Query(ctx,
		"SELECT count() AS count FROM "+table+" WHERE "+where+" FORMAT JSONEachRow", params)
	if err != nil {
		return nil, 0, err
	}
	total, err := parseClickHouseUInt(countPayload)
	if err != nil {
		return nil, 0, fmt.Errorf("parse ClickHouse audit count: %w", err)
	}
	params["limit"] = strconv.Itoa(size)
	params["offset"] = strconv.Itoa((page - 1) * size)
	query := `SELECT id, toString(created_at) AS created_at, username, client_ip,
		transaction_id, transaction_seq, database_name, command, operation, technical,
		original_sql, executed_sql, success, error_message, duration_us,
		affected_rows, result_rows, process_pid, process_name, process_exe, process_command
		FROM ` + table + ` WHERE ` + where + `
		ORDER BY id DESC LIMIT {limit:UInt32} OFFSET {offset:UInt32}
		SETTINGS output_format_json_quote_64bit_integers = 0 FORMAT JSONEachRow`
	payload, err := client.Query(ctx, query, params)
	if err != nil {
		return nil, 0, err
	}
	rows, err := decodeClickHouseAuditRows(payload)
	if err != nil {
		return nil, 0, err
	}
	if err := decryptSQLAuditRows(rows); err != nil {
		return nil, 0, err
	}
	return rows, int64(total), nil
}

func (SQLAuditRecord) listTransactionClickHouse(client *clickhouse.Client, transactionID string, limit int) ([]SQLAuditRecord, error) {
	table, err := client.Table("jm_sql_audit")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	params := map[string]string{
		"transaction_id": transactionID,
		"limit":          strconv.Itoa(limit),
	}
	query := `SELECT id, toString(created_at) AS created_at, username, client_ip,
		transaction_id, transaction_seq, database_name, command, operation, technical,
		original_sql, executed_sql, success, error_message, duration_us,
		affected_rows, result_rows, process_pid, process_name, process_exe, process_command
		FROM ` + table + ` WHERE transaction_id = {transaction_id:String}
		ORDER BY transaction_seq ASC, id ASC LIMIT {limit:UInt32}
		SETTINGS output_format_json_quote_64bit_integers = 0 FORMAT JSONEachRow`
	payload, err := client.Query(ctx, query, params)
	if err != nil {
		return nil, err
	}
	rows, err := decodeClickHouseAuditRows(payload)
	if err != nil {
		return nil, err
	}
	if err := decryptSQLAuditRows(rows); err != nil {
		return nil, err
	}
	return rows, nil
}
