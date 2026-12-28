package migration

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/go-hobby/jm/internal/config"

	dsgorm "data-safe/utils/gorm"
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
)

type Record struct {
	Database  string            `json:"database"`
	Table     string            `json:"table"`
	Primary   map[string]string `json:"primary"`
	Original  map[string]string `json:"original"`
	Cipher    map[string]string `json:"cipher"`
	Operation string            `json:"operation,omitempty"`
}

type Options struct {
	Database     string
	Table        string
	BackupPath   string
	BatchSize    int
	DryRun       bool
	ForceRestore bool
	Selection    map[string]map[string]bool
	Progress     func(Progress)
}

type Progress struct {
	Phase     string
	Completed int
	Total     int
}

type Migrator struct {
	Snapshot *config.Snapshot
}

type sqlDialect struct {
	postgres bool
}

func dialectFor(source config.Source) sqlDialect {
	return sqlDialect{postgres: strings.EqualFold(strings.TrimSpace(source.Type), "postgres")}
}

func (m *Migrator) Migrate(ctx context.Context, options Options) (int, error) {
	if options.BackupPath == "" {
		return 0, fmt.Errorf("backup path is required")
	}
	if options.BatchSize <= 0 {
		options.BatchSize = 200
	}
	backup, err := os.OpenFile(options.BackupPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	writer := bufio.NewWriter(backup)
	encoder := json.NewEncoder(writer)
	migrated := 0
	for _, databaseName := range sortedDatabaseNames(m.Snapshot, options.Database) {
		db := m.Snapshot.DB[databaseName]
		dialect := dialectFor(db.Source)
		connection, err := openMigrationDB(db.Source)
		if err != nil {
			backup.Close()
			return migrated, err
		}
		for _, tableName := range sortedTableNames(db, options.Table) {
			table := scopedTable(db.Tables[tableName], options.Selection, tableName)
			if table == nil {
				continue
			}
			if len(table.Primary) == 0 {
				primary, primaryErr := loadPrimaryKeys(ctx, connection, dialect, db.Source.Schema, tableName)
				if primaryErr != nil {
					connection.Close()
					backup.Close()
					return migrated, primaryErr
				}
				table.Primary = primary
			}
			if len(table.Primary) == 0 {
				connection.Close()
				backup.Close()
				return migrated, fmt.Errorf("table %s has no primary key; online encryption aborted", tableName)
			}
			records, readErr := buildRecords(ctx, connection, dialect, db, tableName, table)
			if readErr != nil {
				connection.Close()
				backup.Close()
				return migrated, readErr
			}
			for _, record := range records {
				if err := encoder.Encode(record); err != nil {
					connection.Close()
					backup.Close()
					return migrated, err
				}
			}
			if err := writer.Flush(); err != nil {
				connection.Close()
				backup.Close()
				return migrated, err
			}
			if err := backup.Sync(); err != nil {
				connection.Close()
				backup.Close()
				return migrated, err
			}
			if options.DryRun || len(records) == 0 {
				continue
			}
			if err := validateCiphertextCapacity(ctx, connection, dialect, db.Source.Schema, tableName, table, records); err != nil {
				connection.Close()
				backup.Close()
				return migrated, err
			}
			beforeTable := migrated
			reportProgress(options, "encrypting", migrated, beforeTable+len(records))
			for start := 0; start < len(records); start += options.BatchSize {
				end := start + options.BatchSize
				if end > len(records) {
					end = len(records)
				}
				if err := applyEncrypted(ctx, connection, dialect, db.Source.Schema, tableName, table, records[start:end]); err != nil {
					backup.Close()
					connection.Close()
					return migrated, fmt.Errorf("apply batch after row %d: %w", start, err)
				}
				migrated += end - start
				reportProgress(options, "encrypting", migrated, beforeTable+len(records))
			}
		}
		connection.Close()
	}
	if err := writer.Flush(); err != nil {
		backup.Close()
		return migrated, err
	}
	if err := backup.Sync(); err != nil {
		backup.Close()
		return migrated, err
	}
	return migrated, backup.Close()
}

// Decrypt converts selected configured ciphertext columns back to plaintext.
// It writes the same secure JSONL backup format as Migrate so the operation
// can be verified and rolled back with Verify and Restore.
func (m *Migrator) Decrypt(ctx context.Context, options Options) (int, error) {
	if options.BackupPath == "" {
		return 0, fmt.Errorf("backup path is required")
	}
	if options.BatchSize <= 0 {
		options.BatchSize = 200
	}
	backup, err := os.OpenFile(options.BackupPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	writer := bufio.NewWriter(backup)
	encoder := json.NewEncoder(writer)
	decrypted := 0
	for _, databaseName := range sortedDatabaseNames(m.Snapshot, options.Database) {
		db := m.Snapshot.DB[databaseName]
		dialect := dialectFor(db.Source)
		connection, err := openMigrationDB(db.Source)
		if err != nil {
			backup.Close()
			return decrypted, err
		}
		for _, tableName := range sortedTableNames(db, options.Table) {
			table := scopedTable(db.Tables[tableName], options.Selection, tableName)
			if table == nil {
				continue
			}
			if len(table.Primary) == 0 {
				primary, primaryErr := loadPrimaryKeys(ctx, connection, dialect, db.Source.Schema, tableName)
				if primaryErr != nil {
					connection.Close()
					backup.Close()
					return decrypted, primaryErr
				}
				table.Primary = primary
			}
			if len(table.Primary) == 0 {
				connection.Close()
				backup.Close()
				return decrypted, fmt.Errorf("table %s has no primary key; online decryption aborted", tableName)
			}
			records, readErr := buildDecryptRecords(ctx, connection, dialect, db, tableName, table)
			if readErr != nil {
				connection.Close()
				backup.Close()
				return decrypted, readErr
			}
			for _, record := range records {
				if err := encoder.Encode(record); err != nil {
					connection.Close()
					backup.Close()
					return decrypted, err
				}
			}
			if err := writer.Flush(); err != nil {
				connection.Close()
				backup.Close()
				return decrypted, err
			}
			if err := backup.Sync(); err != nil {
				connection.Close()
				backup.Close()
				return decrypted, err
			}
			if options.DryRun || len(records) == 0 {
				continue
			}
			beforeTable := decrypted
			reportProgress(options, "decrypting", decrypted, beforeTable+len(records))
			for start := 0; start < len(records); start += options.BatchSize {
				end := start + options.BatchSize
				if end > len(records) {
					end = len(records)
				}
				if err := applyPlain(ctx, connection, dialect, db.Source.Schema, tableName, table, records[start:end]); err != nil {
					backup.Close()
					connection.Close()
					return decrypted, fmt.Errorf("decrypt batch after row %d: %w", start, err)
				}
				decrypted += end - start
				reportProgress(options, "decrypting", decrypted, beforeTable+len(records))
			}
		}
		connection.Close()
	}
	if err := writer.Flush(); err != nil {
		backup.Close()
		return decrypted, err
	}
	if err := backup.Sync(); err != nil {
		backup.Close()
		return decrypted, err
	}
	return decrypted, backup.Close()
}

func (m *Migrator) Verify(ctx context.Context, options Options) (int, error) {
	records, err := readBackup(options.BackupPath)
	if err != nil {
		return 0, err
	}
	connections := map[string]*sql.DB{}
	defer closeMigrationConnections(connections)
	verified := 0
	for _, record := range records {
		if options.Database != "" && record.Database != options.Database || options.Table != "" && record.Table != options.Table {
			continue
		}
		db, ok := m.Snapshot.DB[record.Database]
		if !ok {
			return verified, fmt.Errorf("database %s missing from snapshot", record.Database)
		}
		dialect := dialectFor(db.Source)
		connection, err := migrationConnection(connections, db.Name, db.Source)
		if err != nil {
			return verified, err
		}
		table := db.Tables[strings.ToLower(record.Table)]
		if table == nil {
			return verified, fmt.Errorf("table %s missing from snapshot", record.Table)
		}
		values, err := selectCurrent(ctx, connection, dialect, db.Source.Schema, record.Table, table, record.Primary, sortedKeys(record.Original))
		if err != nil {
			return verified, err
		}
		for column, expected := range record.Cipher {
			if record.Operation == "decrypt" {
				if values[column] != record.Original[column] {
					return verified, fmt.Errorf("%s.%s primary=%v column=%s plaintext mismatch", record.Database, record.Table, record.Primary, column)
				}
				rule := table.Columns[strings.ToLower(column)]
				if rule == nil || rule.Codec == nil || rule.Codec.Encrypt(values[column]) != expected {
					return verified, fmt.Errorf("%s.%s primary=%v column=%s ciphertext backup mismatch", record.Database, record.Table, record.Primary, column)
				}
				continue
			}
			if values[column] != expected {
				return verified, fmt.Errorf("%s.%s primary=%v column=%s ciphertext mismatch", record.Database, record.Table, record.Primary, column)
			}
			rule := table.Columns[strings.ToLower(column)]
			if rule == nil || rule.Codec == nil {
				return verified, fmt.Errorf("missing codec for %s", column)
			}
			plain, err := rule.Codec.Decrypt(values[column])
			if err != nil || plain != record.Original[column] {
				return verified, fmt.Errorf("decrypt mismatch for %s.%s primary=%v column=%s", record.Database, record.Table, record.Primary, column)
			}
		}
		verified++
	}
	return verified, nil
}

func (m *Migrator) Restore(ctx context.Context, options Options) (int, error) {
	records, err := readBackup(options.BackupPath)
	if err != nil {
		return 0, err
	}
	connections := map[string]*sql.DB{}
	defer closeMigrationConnections(connections)
	restored := 0
	for _, record := range records {
		if options.Database != "" && record.Database != options.Database || options.Table != "" && record.Table != options.Table {
			continue
		}
		db, ok := m.Snapshot.DB[record.Database]
		if !ok {
			return restored, fmt.Errorf("database %s missing from snapshot", record.Database)
		}
		dialect := dialectFor(db.Source)
		connection, err := migrationConnection(connections, db.Name, db.Source)
		if err != nil {
			return restored, err
		}
		table := db.Tables[strings.ToLower(record.Table)]
		values, err := selectCurrent(ctx, connection, dialect, db.Source.Schema, record.Table, table, record.Primary, sortedKeys(record.Original))
		if err == nil && !options.ForceRestore {
			for column, expected := range record.Cipher {
				currentExpected := expected
				if record.Operation == "decrypt" {
					currentExpected = record.Original[column]
				}
				if values[column] != currentExpected {
					return restored, fmt.Errorf("current ciphertext changed for %s.%s primary=%v column=%s; restore refused", record.Database, record.Table, record.Primary, column)
				}
			}
		}
		if err == nil {
			restoreValues := record.Original
			if record.Operation == "decrypt" {
				restoreValues = record.Cipher
			}
			err = updateRow(ctx, connection, dialect, db.Source.Schema, record.Table, table, record.Primary, restoreValues)
		}
		if err != nil {
			return restored, err
		}
		restored++
	}
	return restored, nil
}

func buildRecords(ctx context.Context, connection *sql.DB, dialect sqlDialect, db *config.Database, tableName string, table *config.Table) ([]Record, error) {
	columns := sortedEncryptedColumns(table)
	queryColumns := append([]string{}, table.Primary...)
	for _, column := range columns {
		queryColumns = append(queryColumns, table.Columns[strings.ToLower(column)].Physical)
	}
	rows, err := connection.QueryContext(ctx, "SELECT "+dialect.quotedList(queryColumns)+" FROM "+dialect.qualified(db.Source.Schema, tableName))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Record
	for rows.Next() {
		values := make([]sql.NullString, len(queryColumns))
		destinations := make([]any, len(values))
		for index := range values {
			destinations[index] = &values[index]
		}
		if err := rows.Scan(destinations...); err != nil {
			return nil, err
		}
		record := Record{Database: db.Name, Table: tableName, Primary: map[string]string{}, Original: map[string]string{}, Cipher: map[string]string{}}
		record.Operation = "encrypt"
		changed := false
		for index, name := range table.Primary {
			if !values[index].Valid {
				return nil, fmt.Errorf("NULL primary key in %s", tableName)
			}
			record.Primary[name] = values[index].String
		}
		for offset, name := range columns {
			value := values[len(table.Primary)+offset]
			if !value.Valid || value.String == "" {
				continue
			}
			rule := table.Columns[strings.ToLower(name)]
			plain := value.String
			if strings.HasSuffix(plain, "|^|") {
				if restored, err := rule.Codec.Decrypt(plain); err == nil {
					plain = restored
				}
			} else {
				changed = true
			}
			record.Original[name] = plain
			record.Cipher[name] = rule.Codec.Encrypt(plain)
		}
		if changed {
			result = append(result, record)
		}
	}
	return result, rows.Err()
}

func buildDecryptRecords(ctx context.Context, connection *sql.DB, dialect sqlDialect, db *config.Database, tableName string, table *config.Table) ([]Record, error) {
	columns := sortedEncryptedColumns(table)
	queryColumns := append([]string{}, table.Primary...)
	for _, column := range columns {
		queryColumns = append(queryColumns, table.Columns[strings.ToLower(column)].Physical)
	}
	rows, err := connection.QueryContext(ctx, "SELECT "+dialect.quotedList(queryColumns)+" FROM "+dialect.qualified(db.Source.Schema, tableName))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Record
	for rows.Next() {
		values := make([]sql.NullString, len(queryColumns))
		destinations := make([]any, len(values))
		for index := range values {
			destinations[index] = &values[index]
		}
		if err := rows.Scan(destinations...); err != nil {
			return nil, err
		}
		record := Record{Database: db.Name, Table: tableName, Primary: map[string]string{}, Original: map[string]string{}, Cipher: map[string]string{}, Operation: "decrypt"}
		for index, name := range table.Primary {
			if !values[index].Valid {
				return nil, fmt.Errorf("NULL primary key in %s", tableName)
			}
			record.Primary[name] = values[index].String
		}
		for offset, name := range columns {
			value := values[len(table.Primary)+offset]
			if !value.Valid || value.String == "" {
				continue
			}
			rule := table.Columns[strings.ToLower(name)]
			plain, err := rule.Codec.Decrypt(value.String)
			if err != nil {
				return nil, fmt.Errorf("decrypt %s.%s column %s: %w", tableName, name, name, err)
			}
			if plain == value.String {
				continue
			}
			record.Original[name] = plain
			record.Cipher[name] = value.String
		}
		if len(record.Cipher) != 0 {
			result = append(result, record)
		}
	}
	return result, rows.Err()
}

func applyEncrypted(ctx context.Context, connection *sql.DB, dialect sqlDialect, schema, tableName string, table *config.Table, records []Record) error {
	return inTransaction(ctx, connection, func(tx *sql.Tx) error {
		for _, record := range records {
			if err := updateRowTx(ctx, tx, dialect, schema, record.Table, table, sortedKeys(record.Primary), record.Primary, record.Cipher); err != nil {
				return err
			}
		}
		return nil
	})
}

// validateCiphertextCapacity verifies character columns can hold encrypted
// values. Batch tasks never modify table definitions.
func validateCiphertextCapacity(ctx context.Context, connection *sql.DB, dialect sqlDialect, schema, tableName string, table *config.Table, records []Record) error {
	required := make(map[string]int)
	for _, record := range records {
		for column, cipher := range record.Cipher {
			if len(cipher) > required[column] {
				required[column] = len(cipher)
			}
		}
	}
	columns := make([]string, 0, len(required))
	for column := range required {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	for _, columnName := range columns {
		rule := table.Columns[strings.ToLower(columnName)]
		if rule == nil || rule.Codec == nil {
			continue
		}
		physical := rule.Physical
		if physical == "" {
			physical = columnName
		}
		var info struct {
			DataType      string
			ColumnType    string
			CharMaxLength sql.NullInt64
		}
		var err error
		if dialect.postgres {
			err = connection.QueryRowContext(ctx, `SELECT data_type,character_maximum_length
				FROM information_schema.columns WHERE table_schema=$1 AND table_name=$2 AND column_name=$3`,
				schema, tableName, physical,
			).Scan(&info.DataType, &info.CharMaxLength)
			info.ColumnType = info.DataType
			if info.CharMaxLength.Valid {
				info.ColumnType = fmt.Sprintf("%s(%d)", info.DataType, info.CharMaxLength.Int64)
			}
		} else {
			err = connection.QueryRowContext(ctx, `SELECT DATA_TYPE,COLUMN_TYPE,CHARACTER_MAXIMUM_LENGTH
				FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=? AND TABLE_NAME=? AND COLUMN_NAME=?`,
				schema, tableName, physical,
			).Scan(&info.DataType, &info.ColumnType, &info.CharMaxLength)
		}
		if err != nil {
			return fmt.Errorf("read column capacity for %s.%s: %w", tableName, physical, err)
		}
		needed := required[columnName]
		if err := validateCiphertextColumnCapacity(info.DataType, info.ColumnType, info.CharMaxLength, needed); err != nil {
			return fmt.Errorf("%s.%s: %w; adjust the column explicitly before running the task (batch tasks do not modify table definitions)",
				tableName, physical, err)
		}
	}
	return nil
}

func validateCiphertextColumnCapacity(dataType, columnType string, maxLength sql.NullInt64, needed int) error {
	if needed < 0 {
		needed = 0
	}
	switch strings.ToLower(dataType) {
	case "varchar", "char", "character varying", "character":
		if !maxLength.Valid || maxLength.Int64 < int64(needed) {
			return fmt.Errorf("ciphertext requires %d characters but column is %s", needed, columnType)
		}
	case "tinytext":
		if needed > 255 {
			return fmt.Errorf("ciphertext requires %d bytes but column is %s", needed, columnType)
		}
	case "text":
		if needed > 65535 {
			return fmt.Errorf("ciphertext requires %d bytes but column is %s", needed, columnType)
		}
	case "mediumtext":
		if needed > 16777215 {
			return fmt.Errorf("ciphertext requires %d bytes but column is %s", needed, columnType)
		}
	case "longtext":
		return nil
	default:
		return fmt.Errorf("column type %s cannot hold encrypted text", columnType)
	}
	return nil
}

func applyPlain(ctx context.Context, connection *sql.DB, dialect sqlDialect, schema, tableName string, table *config.Table, records []Record) error {
	return inTransaction(ctx, connection, func(tx *sql.Tx) error {
		for _, record := range records {
			if err := updateRowTx(ctx, tx, dialect, schema, record.Table, table, sortedKeys(record.Primary), record.Primary, record.Original); err != nil {
				return err
			}
		}
		return nil
	})
}

func inTransaction(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func updateRow(ctx context.Context, db *sql.DB, dialect sqlDialect, schema, tableName string, table *config.Table, primaryValues, values map[string]string) error {
	return inTransaction(ctx, db, func(tx *sql.Tx) error {
		return updateRowTx(ctx, tx, dialect, schema, tableName, table, sortedKeys(primaryValues), primaryValues, values)
	})
}

func updateRowTx(ctx context.Context, tx *sql.Tx, dialect sqlDialect, schema, tableName string, table *config.Table, primary []string, primaryValues, values map[string]string) error {
	var sets, conditions []string
	var args []any
	for _, column := range sortedKeys(values) {
		physical := column
		if rule := table.Columns[strings.ToLower(column)]; rule != nil {
			physical = rule.Physical
		}
		sets = append(sets, dialect.quoteIdentifier(physical)+"="+dialect.placeholder(len(args)+1))
		args = append(args, values[column])
	}
	for _, column := range primary {
		conditions = append(conditions, dialect.quoteIdentifier(column)+"="+dialect.placeholder(len(args)+1))
		args = append(args, primaryValues[column])
	}
	statement := "UPDATE " + dialect.qualified(schema, tableName) + " SET " + strings.Join(sets, ",") + " WHERE " + strings.Join(conditions, " AND ")
	result, err := tx.ExecContext(ctx, statement, args...)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return fmt.Errorf("expected one row for %s %v, affected %d", tableName, primaryValues, affected)
	}
	return nil
}

func selectCurrent(ctx context.Context, db *sql.DB, dialect sqlDialect, schema, tableName string, table *config.Table, primaryValues map[string]string, columns []string) (map[string]string, error) {
	var conditions []string
	var args []any
	for _, column := range sortedKeys(primaryValues) {
		conditions = append(conditions, dialect.quoteIdentifier(column)+"="+dialect.placeholder(len(args)+1))
		args = append(args, primaryValues[column])
	}
	physicalColumns := make([]string, len(columns))
	for index, column := range columns {
		physicalColumns[index] = column
		if rule := table.Columns[strings.ToLower(column)]; rule != nil {
			physicalColumns[index] = rule.Physical
		}
	}
	query := "SELECT " + dialect.quotedList(physicalColumns) + " FROM " + dialect.qualified(schema, tableName) + " WHERE " + strings.Join(conditions, " AND ")
	values := make([]sql.NullString, len(columns))
	destinations := make([]any, len(values))
	for index := range values {
		destinations[index] = &values[index]
	}
	if err := db.QueryRowContext(ctx, query, args...).Scan(destinations...); err != nil {
		return nil, err
	}
	result := make(map[string]string, len(columns))
	for index, column := range columns {
		if values[index].Valid {
			result[column] = values[index].String
		}
	}
	return result, nil
}

func loadPrimaryKeys(ctx context.Context, db *sql.DB, dialect sqlDialect, schema, table string) ([]string, error) {
	query := "SELECT COLUMN_NAME FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA=? AND TABLE_NAME=? AND CONSTRAINT_NAME='PRIMARY' ORDER BY ORDINAL_POSITION"
	if dialect.postgres {
		query = `SELECT kcu.column_name
			FROM information_schema.table_constraints tc
			JOIN information_schema.key_column_usage kcu
			  ON tc.constraint_name=kcu.constraint_name
			 AND tc.table_schema=kcu.table_schema
			 AND tc.table_name=kcu.table_name
			WHERE tc.constraint_type='PRIMARY' AND tc.table_schema=$1 AND tc.table_name=$2
			ORDER BY kcu.ordinal_position`
	}
	rows, err := db.QueryContext(ctx, query, schema, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			return nil, err
		}
		result = append(result, column)
	}
	return result, rows.Err()
}

func readBackup(path string) ([]Record, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var records []Record
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 64<<20)
	for scanner.Scan() {
		var record Record
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, scanner.Err()
}

func dataSource(source config.Source) (string, error) {
	host, port, err := net.SplitHostPort(source.Address)
	if err != nil {
		return "", fmt.Errorf("invalid backend address %q: %w", source.Address, err)
	}
	if dialectFor(source).postgres {
		return dsgorm.BuildPostgresDSNWithOptions(
			source.Username,
			source.Password,
			host,
			port,
			source.Database,
			source.Schema,
			"10s",
			source.SSLMode,
			source.CAPath,
			source.CertPath,
			source.KeyPath,
		), nil
	}
	dsn := dsgorm.BuildMysqlDSN(
		source.Username,
		source.Password,
		host,
		port,
		source.Schema,
		"10s",
		source.CAPath,
		source.TLSVersion,
	)
	return dsgorm.EnsureMysqlTLS(dsn)
}

func openMigrationDB(source config.Source) (*sql.DB, error) {
	dsn, err := dataSource(source)
	if err != nil {
		return nil, err
	}
	driver := "mysql"
	if dialectFor(source).postgres {
		driver = "pgx"
	}
	connection, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	connection.SetMaxOpenConns(1)
	connection.SetMaxIdleConns(1)
	return connection, nil
}

func migrationConnection(cache map[string]*sql.DB, databaseName string, source config.Source) (*sql.DB, error) {
	if connection := cache[databaseName]; connection != nil {
		return connection, nil
	}
	connection, err := openMigrationDB(source)
	if err != nil {
		return nil, err
	}
	cache[databaseName] = connection
	return connection, nil
}

func closeMigrationConnections(cache map[string]*sql.DB) {
	for _, connection := range cache {
		_ = connection.Close()
	}
}

func sortedEncryptedColumns(table *config.Table) []string {
	var columns []string
	for _, column := range table.Columns {
		if column.Codec != nil {
			columns = append(columns, column.Name)
		}
	}
	sort.Strings(columns)
	return columns
}

func scopedTable(table *config.Table, selection map[string]map[string]bool, tableName string) *config.Table {
	if table == nil {
		return nil
	}
	if len(selection) == 0 {
		return table
	}
	columns, selected := selection[strings.ToLower(tableName)]
	if !selected {
		return nil
	}
	clone := &config.Table{Columns: make(map[string]*config.Column), Physical: table.Physical, Primary: table.Primary}
	for name, column := range table.Columns {
		if len(columns) == 0 || columns[strings.ToLower(name)] {
			clone.Columns[name] = column
		}
	}
	if len(clone.Columns) == 0 {
		return nil
	}
	return clone
}

func reportProgress(options Options, phase string, completed, total int) {
	if options.Progress != nil && total > 0 {
		options.Progress(Progress{Phase: phase, Completed: completed, Total: total})
	}
}

func sortedDatabaseNames(snapshot *config.Snapshot, filter string) []string {
	var names []string
	for name := range snapshot.DB {
		if filter == "" || filter == name {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func sortedTableNames(db *config.Database, filter string) []string {
	var names []string
	for name := range db.Tables {
		if filter == "" || filter == name {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (d sqlDialect) qualified(schema, table string) string {
	table = d.quoteIdentifier(table)
	if schema == "" {
		return table
	}
	return d.quoteIdentifier(schema) + "." + table
}

func (d sqlDialect) quotedList(columns []string) string {
	result := make([]string, len(columns))
	for index, column := range columns {
		result[index] = d.quoteIdentifier(column)
	}
	return strings.Join(result, ",")
}

func (d sqlDialect) quoteIdentifier(value string) string {
	if d.postgres {
		return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
	}
	return "`" + strings.ReplaceAll(value, "`", "``") + "`"
}

func (d sqlDialect) placeholder(index int) string {
	if d.postgres {
		return "$" + strconv.Itoa(index)
	}
	return "?"
}
