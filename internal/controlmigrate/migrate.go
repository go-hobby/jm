package controlmigrate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"data-safe/migrations"
	"github.com/go-hobby/jm/internal/audit"
	goMysql "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	gormPostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var defaultCopyTables = []string{
	"cnf_algo",
	"cnf_backup_record",
	"cnf_backup_schedule",
	"cnf_data_source",
	"cnf_proxy_setting",
	"cnf_sharding_sphere",
	"cnf_strategy",
	"cnf_strategy_audit_log",
	"cnf_task",
	"cnf_task_error_log",
	"cnf_tls_certificate",
	"cnf_tls_setting",
	"jm_encrypt_audit",
	"jm_sql_audit",
	"jm_sql_audit_content",
	"rabc_menu",
	"rabc_permission",
	"rabc_role",
	"ss_count",
	"ss_count_time",
	"ss_license",
	"ss_user",
}

type Options struct {
	SourceDSN string
	TargetDSN string
	BatchSize int
	Logf      func(format string, args ...any)
}

type TableResult struct {
	Table         string
	Rows          int64
	SourceHash    string
	TargetHash    string
	SequenceCount int
}

type Result struct {
	Tables []TableResult
}

type targetColumn struct {
	name       string
	dataType   string
	udtName    string
	nullable   bool
	defaultVal string
}

func Run(ctx context.Context, opts Options) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sourceDSN, err := normalizeSourceDSN(strings.TrimSpace(opts.SourceDSN))
	if err != nil {
		return nil, err
	}
	targetDSN := strings.TrimSpace(opts.TargetDSN)
	if targetDSN == "" {
		return nil, errors.New("control database migration target DSN is required")
	}
	if !isPostgresDSN(targetDSN) {
		return nil, errors.New("control database migration target must be PostgreSQL")
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 200
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}

	if err := prepareTarget(ctx, targetDSN); err != nil {
		return nil, err
	}

	sourceDB, err := sql.Open("mysql", sourceDSN)
	if err != nil {
		return nil, fmt.Errorf("open source control database: %w", err)
	}
	defer sourceDB.Close()
	sourceDB.SetMaxOpenConns(1)
	if err := sourceDB.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("ping source control database: %w", err)
	}

	targetDB, err := sql.Open("pgx", targetDSN)
	if err != nil {
		return nil, fmt.Errorf("open target control database: %w", err)
	}
	defer targetDB.Close()
	targetDB.SetMaxOpenConns(1)
	if err := targetDB.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("ping target control database: %w", err)
	}

	var schemaName string
	if err := targetDB.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schemaName); err != nil {
		return nil, fmt.Errorf("resolve target schema: %w", err)
	}
	if strings.TrimSpace(schemaName) == "" {
		schemaName = "public"
	}

	columnsByTable := make(map[string][]targetColumn, len(defaultCopyTables))
	primaryKeys := make(map[string][]string, len(defaultCopyTables))
	for _, table := range defaultCopyTables {
		columns, err := loadTargetColumns(ctx, targetDB, schemaName, table)
		if err != nil {
			return nil, err
		}
		if len(columns) == 0 {
			return nil, fmt.Errorf("target table %q is missing; run migrations first", table)
		}
		if err := verifySourceColumns(ctx, sourceDB, table, columns); err != nil {
			return nil, err
		}
		pk, err := loadPrimaryKey(ctx, targetDB, schemaName, table)
		if err != nil {
			return nil, err
		}
		if len(pk) == 0 {
			return nil, fmt.Errorf("target table %q has no primary key for deterministic verification", table)
		}
		columnsByTable[table] = columns
		primaryKeys[table] = pk
	}

	if _, err := sourceDB.ExecContext(ctx, "SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ"); err != nil {
		return nil, fmt.Errorf("configure source snapshot isolation: %w", err)
	}
	sourceTx, err := sourceDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin source snapshot: %w", err)
	}
	defer sourceTx.Rollback()

	targetTx, err := targetDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin target copy transaction: %w", err)
	}
	defer targetTx.Rollback()

	truncateSQL := buildTruncateSQL(schemaName, defaultCopyTables)
	if _, err := targetTx.ExecContext(ctx, truncateSQL); err != nil {
		return nil, fmt.Errorf("clear target tables: %w", err)
	}

	result := &Result{Tables: make([]TableResult, 0, len(defaultCopyTables))}
	for _, table := range defaultCopyTables {
		columns := columnsByTable[table]
		pk := primaryKeys[table]
		rows, sourceHash, err := copyTable(
			ctx, sourceTx, targetTx, schemaName, table, columns, pk, opts.BatchSize,
		)
		if err != nil {
			return nil, err
		}
		targetRows, targetHash, err := hashTargetTable(
			ctx, targetTx, schemaName, table, columns, pk,
		)
		if err != nil {
			return nil, err
		}
		if rows != targetRows || sourceHash != targetHash {
			return nil, fmt.Errorf(
				"verification failed for %s: source rows=%d hash=%s, target rows=%d hash=%s",
				table, rows, sourceHash, targetRows, targetHash,
			)
		}
		sequences, err := resetTableSequences(ctx, targetTx, schemaName, table, columns)
		if err != nil {
			return nil, err
		}
		item := TableResult{
			Table:         table,
			Rows:          rows,
			SourceHash:    sourceHash,
			TargetHash:    targetHash,
			SequenceCount: sequences,
		}
		result.Tables = append(result.Tables, item)
		opts.Logf(
			"table=%s rows=%d source_hash=%s target_hash=%s sequences=%d",
			table, rows, sourceHash, targetHash, sequences,
		)
	}

	if err := targetTx.Commit(); err != nil {
		return nil, fmt.Errorf("commit target copy: %w", err)
	}
	for _, table := range defaultCopyTables {
		if _, err := targetDB.ExecContext(ctx, "ANALYZE "+quoteQualified(schemaName, table)); err != nil {
			return nil, fmt.Errorf("analyze target table %q: %w", table, err)
		}
	}
	return result, nil
}

func prepareTarget(ctx context.Context, targetDSN string) error {
	if err := audit.MigrateAuditSchema(ctx, targetDSN); err != nil {
		return fmt.Errorf("prepare target audit tables: %w", err)
	}
	gormDB, err := gorm.Open(gormPostgres.Open(targetDSN), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return fmt.Errorf("open target control database for migrations: %w", err)
	}
	defer func() {
		if sqlDB, sqlErr := gormDB.DB(); sqlErr == nil {
			_ = sqlDB.Close()
		}
	}()
	if err := migrations.Run(gormDB); err != nil {
		return fmt.Errorf("run target control database migrations: %w", err)
	}
	return nil
}

func normalizeSourceDSN(dsn string) (string, error) {
	if dsn == "" {
		return "", errors.New("control database migration source DSN is required")
	}
	cfg, err := goMysql.ParseDSN(dsn)
	if err != nil {
		return "", fmt.Errorf("parse source control database DSN: %w", err)
	}
	if strings.TrimSpace(cfg.DBName) == "" {
		return "", errors.New("source control database DSN must select a database")
	}
	cfg.ParseTime = true
	cfg.Loc = time.Local
	if err := cfg.Apply(goMysql.Charset("utf8mb4", "")); err != nil {
		return "", fmt.Errorf("configure source control database charset: %w", err)
	}
	return cfg.FormatDSN(), nil
}

func isPostgresDSN(dsn string) bool {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	return strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://")
}

func loadTargetColumns(ctx context.Context, db *sql.DB, schemaName, table string) ([]targetColumn, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT column_name, data_type, udt_name, is_nullable, COALESCE(column_default, '')
		FROM information_schema.columns
		WHERE table_schema = $1 AND table_name = $2
		ORDER BY ordinal_position`, schemaName, table)
	if err != nil {
		return nil, fmt.Errorf("load target columns for %s: %w", table, err)
	}
	defer rows.Close()
	var columns []targetColumn
	for rows.Next() {
		var column targetColumn
		var nullable string
		if err := rows.Scan(
			&column.name, &column.dataType, &column.udtName, &nullable, &column.defaultVal,
		); err != nil {
			return nil, fmt.Errorf("scan target column for %s: %w", table, err)
		}
		column.nullable = strings.EqualFold(nullable, "YES")
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read target columns for %s: %w", table, err)
	}
	return columns, nil
}

func verifySourceColumns(ctx context.Context, db *sql.DB, table string, targetColumns []targetColumn) error {
	rows, err := db.QueryContext(ctx, `
		SELECT column_name
		FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = ?
		ORDER BY ordinal_position`, table)
	if err != nil {
		return fmt.Errorf("load source columns for %s: %w", table, err)
	}
	defer rows.Close()
	sourceColumns := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return fmt.Errorf("scan source column for %s: %w", table, err)
		}
		sourceColumns[name] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read source columns for %s: %w", table, err)
	}
	if len(sourceColumns) == 0 {
		return fmt.Errorf("source table %q is missing", table)
	}
	for _, column := range targetColumns {
		if !sourceColumns[column.name] {
			return fmt.Errorf("source table %q is missing column %q", table, column.name)
		}
	}
	return nil
}

func loadPrimaryKey(ctx context.Context, db *sql.DB, schemaName, table string) ([]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT a.attname
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord) ON TRUE
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.attnum
		WHERE n.nspname = $1 AND c.relname = $2 AND i.indisprimary
		ORDER BY k.ord`, schemaName, table)
	if err != nil {
		return nil, fmt.Errorf("load target primary key for %s: %w", table, err)
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan target primary key for %s: %w", table, err)
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read target primary key for %s: %w", table, err)
	}
	return columns, nil
}

func buildTruncateSQL(schemaName string, tables []string) string {
	qualified := make([]string, 0, len(tables))
	for _, table := range tables {
		qualified = append(qualified, quoteQualified(schemaName, table))
	}
	return "TRUNCATE TABLE " + strings.Join(qualified, ", ") + " RESTART IDENTITY"
}

func copyTable(
	ctx context.Context,
	sourceTx *sql.Tx,
	targetTx *sql.Tx,
	schemaName, table string,
	columns []targetColumn,
	primaryKey []string,
	batchSize int,
) (int64, string, error) {
	columnNames := make([]string, len(columns))
	sourceColumnNames := make([]string, len(columns))
	targetColumnNames := make([]string, len(columns))
	for i, column := range columns {
		columnNames[i] = column.name
		sourceColumnNames[i] = quoteMySQLIdent(column.name)
		targetColumnNames[i] = quotePGIdent(column.name)
	}
	orderBy := make([]string, len(primaryKey))
	for i, column := range primaryKey {
		orderBy[i] = quoteMySQLIdent(column)
	}
	query := fmt.Sprintf(
		"SELECT %s FROM %s ORDER BY %s",
		strings.Join(sourceColumnNames, ","),
		quoteMySQLIdent(table),
		strings.Join(orderBy, ","),
	)
	rows, err := sourceTx.QueryContext(ctx, query)
	if err != nil {
		return 0, "", fmt.Errorf("read source table %s: %w", table, err)
	}
	defer rows.Close()

	insertPrefix := fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES ",
		quoteQualified(schemaName, table),
		strings.Join(targetColumnNames, ","),
	)
	rowHash := sha256.New()
	var batch [][]any
	var total int64
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		placeholders := make([]string, 0, len(batch))
		args := make([]any, 0, len(batch)*len(columns))
		paramIndex := 1
		for _, row := range batch {
			parts := make([]string, len(columns))
			for i := range columns {
				parts[i] = "$" + strconv.Itoa(paramIndex)
				paramIndex++
				args = append(args, row[i])
			}
			placeholders = append(placeholders, "("+strings.Join(parts, ",")+")")
		}
		if _, err := targetTx.ExecContext(ctx, insertPrefix+strings.Join(placeholders, ","), args...); err != nil {
			return fmt.Errorf("insert target table %s: %w", table, err)
		}
		batch = batch[:0]
		return nil
	}

	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return 0, "", fmt.Errorf("scan source row in %s: %w", table, err)
		}
		converted := make([]any, len(columns))
		for i, value := range values {
			convertedValue, err := convertForTarget(value, columns[i])
			if err != nil {
				return 0, "", fmt.Errorf("convert source %s.%s: %w", table, columns[i].name, err)
			}
			converted[i] = convertedValue
		}
		digest, err := canonicalRow(converted, columns)
		if err != nil {
			return 0, "", fmt.Errorf("hash source row in %s: %w", table, err)
		}
		rowHash.Write(digest)
		batch = append(batch, converted)
		total++
		if len(batch) >= batchSize {
			if err := flush(); err != nil {
				return 0, "", err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return 0, "", fmt.Errorf("iterate source table %s: %w", table, err)
	}
	if err := flush(); err != nil {
		return 0, "", err
	}
	return total, hex.EncodeToString(rowHash.Sum(nil)), nil
}

func hashTargetTable(
	ctx context.Context,
	tx *sql.Tx,
	schemaName, table string,
	columns []targetColumn,
	primaryKey []string,
) (int64, string, error) {
	names := make([]string, len(columns))
	for i, column := range columns {
		names[i] = quotePGIdent(column.name)
	}
	orderBy := make([]string, len(primaryKey))
	for i, column := range primaryKey {
		orderBy[i] = quotePGIdent(column)
	}
	query := fmt.Sprintf(
		"SELECT %s FROM %s ORDER BY %s",
		strings.Join(names, ","),
		quoteQualified(schemaName, table),
		strings.Join(orderBy, ","),
	)
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return 0, "", fmt.Errorf("read target table %s: %w", table, err)
	}
	defer rows.Close()
	rowHash := sha256.New()
	var total int64
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return 0, "", fmt.Errorf("scan target row in %s: %w", table, err)
		}
		digest, err := canonicalRow(values, columns)
		if err != nil {
			return 0, "", fmt.Errorf("hash target row in %s: %w", table, err)
		}
		rowHash.Write(digest)
		total++
	}
	if err := rows.Err(); err != nil {
		return 0, "", fmt.Errorf("iterate target table %s: %w", table, err)
	}
	return total, hex.EncodeToString(rowHash.Sum(nil)), nil
}

func resetTableSequences(
	ctx context.Context,
	tx *sql.Tx,
	schemaName, table string,
	columns []targetColumn,
) (int, error) {
	sequenceColumns := 0
	for _, column := range columns {
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(column.defaultVal)), "nextval(") {
			continue
		}
		qualifiedTable := quoteQualified(schemaName, table)
		var maxValue sql.NullInt64
		query := fmt.Sprintf(
			"SELECT MAX(%s) FROM %s",
			quotePGIdent(column.name),
			qualifiedTable,
		)
		if err := tx.QueryRowContext(ctx, query).Scan(&maxValue); err != nil {
			return 0, fmt.Errorf("read max sequence value for %s.%s: %w", table, column.name, err)
		}
		if maxValue.Valid {
			if _, err := tx.ExecContext(
				ctx,
				"SELECT setval(pg_get_serial_sequence($1, $2), $3, true)",
				qualifiedTable,
				column.name,
				maxValue.Int64,
			); err != nil {
				return 0, fmt.Errorf("set sequence for %s.%s: %w", table, column.name, err)
			}
		} else {
			if _, err := tx.ExecContext(
				ctx,
				"SELECT setval(pg_get_serial_sequence($1, $2), 1, false)",
				qualifiedTable,
				column.name,
			); err != nil {
				return 0, fmt.Errorf("reset empty sequence for %s.%s: %w", table, column.name, err)
			}
		}
		sequenceColumns++
	}
	return sequenceColumns, nil
}

func convertForTarget(value any, column targetColumn) (any, error) {
	if value == nil {
		return nil, nil
	}
	switch strings.ToLower(column.udtName) {
	case "bool":
		return toBool(value)
	case "int2":
		number, err := toInt64(value)
		if err != nil {
			return nil, err
		}
		if number < math.MinInt16 || number > math.MaxInt16 {
			return nil, fmt.Errorf("value %d exceeds smallint range", number)
		}
		return int16(number), nil
	case "int4":
		number, err := toInt64(value)
		if err != nil {
			return nil, err
		}
		if number < math.MinInt32 || number > math.MaxInt32 {
			return nil, fmt.Errorf("value %d exceeds integer range", number)
		}
		return int32(number), nil
	case "int8":
		return toInt64(value)
	case "float4", "float8", "numeric":
		text, err := toString(value)
		if err != nil {
			return nil, err
		}
		number, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil {
			return nil, fmt.Errorf("parse decimal %q: %w", text, err)
		}
		return number, nil
	case "timestamptz", "timestamp":
		return toTime(value)
	case "bytea":
		return toBytes(value)
	default:
		return toString(value)
	}
}

func canonicalRow(values []any, columns []targetColumn) ([]byte, error) {
	hash := sha256.New()
	for i, value := range values {
		encoded, err := canonicalValue(value, columns[i])
		if err != nil {
			return nil, err
		}
		hash.Write([]byte(strconv.Itoa(len(encoded))))
		hash.Write([]byte{':'})
		hash.Write(encoded)
		hash.Write([]byte{'\n'})
	}
	return hash.Sum(nil), nil
}

func canonicalValue(value any, column targetColumn) ([]byte, error) {
	if value == nil {
		return []byte("NULL"), nil
	}
	switch strings.ToLower(column.udtName) {
	case "bool":
		converted, err := toBool(value)
		if err != nil {
			return nil, err
		}
		if converted {
			return []byte("1"), nil
		}
		return []byte("0"), nil
	case "int2", "int4", "int8":
		converted, err := toInt64(value)
		if err != nil {
			return nil, err
		}
		return []byte(strconv.FormatInt(converted, 10)), nil
	case "float4", "float8", "numeric":
		text, err := toString(value)
		if err != nil {
			return nil, err
		}
		number, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil {
			return nil, fmt.Errorf("parse decimal %q: %w", text, err)
		}
		return []byte(strconv.FormatFloat(number, 'g', -1, 64)), nil
	case "timestamptz", "timestamp":
		timestamp, err := toTime(value)
		if err != nil {
			return nil, err
		}
		return []byte(timestamp.UTC().Format(time.RFC3339Nano)), nil
	case "bytea":
		return toBytes(value)
	default:
		text, err := toString(value)
		if err != nil {
			return nil, err
		}
		return []byte(text), nil
	}
}

func toBool(value any) (bool, error) {
	switch typed := value.(type) {
	case bool:
		return typed, nil
	case []byte:
		return parseBoolText(string(typed))
	case string:
		return parseBoolText(typed)
	}
	number, err := toInt64(value)
	if err != nil {
		return false, fmt.Errorf("parse boolean: %w", err)
	}
	return number != 0, nil
}

func parseBoolText(text string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "1", "t", "true", "yes":
		return true, nil
	case "0", "f", "false", "no":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean %q", text)
	}
}

func toInt64(value any) (int64, error) {
	switch typed := value.(type) {
	case int:
		return int64(typed), nil
	case int8:
		return int64(typed), nil
	case int16:
		return int64(typed), nil
	case int32:
		return int64(typed), nil
	case int64:
		return typed, nil
	case uint:
		if uint64(typed) > math.MaxInt64 {
			return 0, fmt.Errorf("unsigned integer %d overflows int64", typed)
		}
		return int64(typed), nil
	case uint8:
		return int64(typed), nil
	case uint16:
		return int64(typed), nil
	case uint32:
		return int64(typed), nil
	case uint64:
		if typed > math.MaxInt64 {
			return 0, fmt.Errorf("unsigned integer %d overflows int64", typed)
		}
		return int64(typed), nil
	case []byte:
		return parseIntText(string(typed))
	case string:
		return parseIntText(typed)
	default:
		return 0, fmt.Errorf("unsupported integer type %T", value)
	}
}

func parseIntText(text string) (int64, error) {
	number, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse integer %q: %w", text, err)
	}
	return number, nil
}

func toTime(value any) (time.Time, error) {
	switch typed := value.(type) {
	case time.Time:
		return typed, nil
	case []byte:
		return parseTimeText(string(typed))
	case string:
		return parseTimeText(typed)
	default:
		return time.Time{}, fmt.Errorf("unsupported timestamp type %T", value)
	}
}

func parseTimeText(text string) (time.Time, error) {
	text = strings.TrimSpace(text)
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999-07",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if parsed, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("parse timestamp %q: unsupported format", text)
}

func toString(value any) (string, error) {
	switch typed := value.(type) {
	case string:
		return typed, nil
	case []byte:
		return string(typed), nil
	case int:
		return strconv.Itoa(typed), nil
	case int8:
		return strconv.FormatInt(int64(typed), 10), nil
	case int16:
		return strconv.FormatInt(int64(typed), 10), nil
	case int32:
		return strconv.FormatInt(int64(typed), 10), nil
	case int64:
		return strconv.FormatInt(typed, 10), nil
	case uint:
		return strconv.FormatUint(uint64(typed), 10), nil
	case uint8:
		return strconv.FormatUint(uint64(typed), 10), nil
	case uint16:
		return strconv.FormatUint(uint64(typed), 10), nil
	case uint32:
		return strconv.FormatUint(uint64(typed), 10), nil
	case uint64:
		return strconv.FormatUint(typed, 10), nil
	case float32:
		return strconv.FormatFloat(float64(typed), 'g', -1, 32), nil
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64), nil
	case bool:
		return strconv.FormatBool(typed), nil
	case time.Time:
		return typed.UTC().Format(time.RFC3339Nano), nil
	default:
		return "", fmt.Errorf("unsupported text type %T", value)
	}
}

func toBytes(value any) ([]byte, error) {
	switch typed := value.(type) {
	case []byte:
		return append([]byte(nil), typed...), nil
	case string:
		return []byte(typed), nil
	default:
		return nil, fmt.Errorf("unsupported binary type %T", value)
	}
}

func quotePGIdent(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

func quoteMySQLIdent(identifier string) string {
	return "`" + strings.ReplaceAll(identifier, "`", "``") + "`"
}

func quoteQualified(schemaName, table string) string {
	return quotePGIdent(schemaName) + "." + quotePGIdent(table)
}
