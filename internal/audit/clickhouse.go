package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"data-safe/pkg/clickhouse"
)

type clickHouseSQLRecord struct {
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
	ProcessPID     int64  `json:"process_pid"`
	ProcessName    string `json:"process_name"`
	ProcessExe     string `json:"process_exe"`
	ProcessCmd     string `json:"process_command"`
}

func ensureClickHouseSQLAuditTable(ctx context.Context, client *clickhouse.Client, retentionDays int) error {
	if err := client.EnsureDatabase(ctx); err != nil {
		return err
	}
	table, err := client.Table("jm_sql_audit")
	if err != nil {
		return err
	}
	ttl := ""
	if retentionDays > 0 {
		ttl = fmt.Sprintf(" TTL created_at + INTERVAL %d DAY DELETE", retentionDays)
	}
	statement := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		id UInt64,
		created_at DateTime64(6),
		username LowCardinality(String),
		client_ip String,
		transaction_id String,
		transaction_seq Int32,
		database_name LowCardinality(String),
		command LowCardinality(String),
		operation LowCardinality(String),
		technical UInt8,
		original_sql String,
		executed_sql String,
		success UInt8,
		error_message String,
		duration_us Int64,
		affected_rows Int64,
		result_rows Int64,
		process_pid Int64,
		process_name String,
		process_exe String,
		process_command String
	) ENGINE = MergeTree
	PARTITION BY toYYYYMMDD(created_at)
	ORDER BY id%s
	SETTINGS index_granularity = 8192`, table, ttl)
	if err := client.Exec(ctx, statement, nil, nil); err != nil {
		return fmt.Errorf("create ClickHouse SQL audit table: %w", err)
	}
	if retentionDays > 0 {
		statement = fmt.Sprintf("ALTER TABLE %s MODIFY TTL created_at + INTERVAL %d DAY DELETE", table, retentionDays)
	} else {
		statement = "ALTER TABLE " + table + " REMOVE TTL"
	}
	if err := client.Exec(ctx, statement, nil, nil); err != nil {
		return fmt.Errorf("update ClickHouse SQL audit retention: %w", err)
	}
	return nil
}

func (w *DatabaseWriter) nextClickHouseID(timestamp time.Time) uint64 {
	if timestamp.IsZero() {
		timestamp = time.Now().UTC()
	}
	minimum := uint64(timestamp.UTC().UnixMicro()) << 12
	for {
		last := w.clickHouseLastID.Load()
		candidate := minimum
		if candidate <= last {
			candidate = last + 1
		}
		if w.clickHouseLastID.CompareAndSwap(last, candidate) {
			return candidate
		}
	}
}

func (w *DatabaseWriter) insertSQLClickHouse(records []SQLRecord) error {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	for _, record := range records {
		originalSQL, err := w.encryptSQLText(truncateSQL(record.OriginalSQL))
		if err != nil {
			return err
		}
		executedSQL, err := w.encryptSQLText(truncateSQL(record.ExecutedSQL))
		if err != nil {
			return err
		}
		id := record.ClickHouseID
		if id == 0 {
			id = w.nextClickHouseID(record.Timestamp)
		}
		row := clickHouseSQLRecord{
			ID:             id,
			CreatedAt:      record.Timestamp.In(time.Local).Format("2006-01-02 15:04:05.000000"),
			Username:       truncateText(record.Username, 128),
			ClientIP:       truncateText(record.ClientIP, 64),
			TransactionID:  truncateText(record.TransactionID, 64),
			TransactionSeq: record.TransactionSeq,
			DatabaseName:   truncateText(record.DatabaseName, 128),
			Command:        truncateText(record.Command, 32),
			Operation:      truncateText(record.Operation, 16),
			Technical:      boolToUint8(record.Technical),
			OriginalSQL:    originalSQL,
			ExecutedSQL:    executedSQL,
			Success:        boolToUint8(record.Success),
			ErrorMessage:   truncateText(record.ErrorMessage, 512),
			DurationUS:     record.DurationMicros,
			AffectedRows:   record.AffectedRows,
			ResultRows:     record.ResultRows,
			ProcessPID:     int64(record.ProcessPID),
			ProcessName:    truncateText(record.ProcessName, 128),
			ProcessExe:     truncateText(record.ProcessExe, 512),
			ProcessCmd:     truncateText(record.ProcessCommand, 1024),
		}
		if err := encoder.Encode(row); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), w.auditInsertTimeout())
	defer cancel()
	return w.clickHouse.InsertJSONEachRow(ctx, "jm_sql_audit", nil, body.Bytes())
}

func boolToUint8(value bool) uint8 {
	if value {
		return 1
	}
	return 0
}
