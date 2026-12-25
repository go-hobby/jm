package migration

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/go-hobby/jm/internal/config"

	_ "github.com/go-sql-driver/mysql"
)

type Record struct {
	Database string            `json:"database"`
	Table    string            `json:"table"`
	Primary  map[string]string `json:"primary"`
	Original map[string]string `json:"original"`
	Cipher   map[string]string `json:"cipher"`
}

type Options struct {
	Database     string
	Table        string
	BackupPath   string
	BatchSize    int
	DryRun       bool
	ForceRestore bool
}

type Migrator struct {
	Snapshot *config.Snapshot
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
		connection, err := sql.Open("mysql", dataSource(db.Source))
		if err != nil {
			backup.Close()
			return migrated, err
		}
		for _, tableName := range sortedTableNames(db, options.Table) {
			table := db.Tables[tableName]
			if len(table.Primary) == 0 {
				primary, primaryErr := loadPrimaryKeys(ctx, connection, db.Source.Schema, tableName)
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
			records, readErr := buildRecords(ctx, connection, db, tableName, table)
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
				connection.Close()
				continue
			}
			for start := 0; start < len(records); start += options.BatchSize {
				end := start + options.BatchSize
				if end > len(records) {
					end = len(records)
				}
				if err := applyEncrypted(ctx, connection, db.Source.Schema, tableName, table, records[start:end]); err != nil {
					backup.Close()
					connection.Close()
					return migrated, fmt.Errorf("apply batch after row %d: %w", start, err)
				}
				migrated += end - start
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

func (m *Migrator) Verify(ctx context.Context, options Options) (int, error) {
	records, err := readBackup(options.BackupPath)
	if err != nil {
		return 0, err
	}
	verified := 0
	for _, record := range records {
		if options.Database != "" && record.Database != options.Database || options.Table != "" && record.Table != options.Table {
			continue
		}
		db, ok := m.Snapshot.DB[record.Database]
		if !ok {
			return verified, fmt.Errorf("database %s missing from snapshot", record.Database)
		}
		connection, err := sql.Open("mysql", dataSource(db.Source))
		if err != nil {
			return verified, err
		}
		table := db.Tables[strings.ToLower(record.Table)]
		if table == nil {
			connection.Close()
			return verified, fmt.Errorf("table %s missing from snapshot", record.Table)
		}
		values, err := selectCurrent(ctx, connection, db.Source.Schema, record.Table, table, record.Primary, sortedKeys(record.Original))
		connection.Close()
		if err != nil {
			return verified, err
		}
		for column, expected := range record.Cipher {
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
	restored := 0
	for _, record := range records {
		if options.Database != "" && record.Database != options.Database || options.Table != "" && record.Table != options.Table {
			continue
		}
		db, ok := m.Snapshot.DB[record.Database]
		if !ok {
			return restored, fmt.Errorf("database %s missing from snapshot", record.Database)
		}
		connection, err := sql.Open("mysql", dataSource(db.Source))
		if err != nil {
			return restored, err
		}
		table := db.Tables[strings.ToLower(record.Table)]
		values, err := selectCurrent(ctx, connection, db.Source.Schema, record.Table, table, record.Primary, sortedKeys(record.Original))
		if err == nil && !options.ForceRestore {
			for column, expected := range record.Cipher {
				if values[column] != expected {
					connection.Close()
					return restored, fmt.Errorf("current ciphertext changed for %s.%s primary=%v column=%s; restore refused", record.Database, record.Table, record.Primary, column)
				}
			}
		}
		if err == nil {
			err = updateRow(ctx, connection, db.Source.Schema, record.Table, table, record.Primary, record.Original)
		}
		connection.Close()
		if err != nil {
			return restored, err
		}
		restored++
	}
	return restored, nil
}

func buildRecords(ctx context.Context, connection *sql.DB, db *config.Database, tableName string, table *config.Table) ([]Record, error) {
	columns := sortedEncryptedColumns(table)
	queryColumns := append([]string{}, table.Primary...)
	for _, column := range columns {
		queryColumns = append(queryColumns, table.Columns[strings.ToLower(column)].Physical)
	}
	rows, err := connection.QueryContext(ctx, "SELECT "+quotedList(queryColumns)+" FROM "+qualified(db.Source.Schema, tableName))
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
		changed := false
		for index, name := range table.Primary {
			if !values[index].Valid {
				return nil, fmt.Errorf("NULL primary key in %s", tableName)
			}
			record.Primary[name] = values[index].String
		}
		for offset, name := range columns {
			value := values[len(table.Primary)+offset]
			if !value.Valid {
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

func applyEncrypted(ctx context.Context, connection *sql.DB, schema, tableName string, table *config.Table, records []Record) error {
	return inTransaction(ctx, connection, func(tx *sql.Tx) error {
		for _, record := range records {
			if err := updateRowTx(ctx, tx, schema, record.Table, table, sortedKeys(record.Primary), record.Primary, record.Cipher); err != nil {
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

func updateRow(ctx context.Context, db *sql.DB, schema, tableName string, table *config.Table, primaryValues, values map[string]string) error {
	return inTransaction(ctx, db, func(tx *sql.Tx) error {
		return updateRowTx(ctx, tx, schema, tableName, table, sortedKeys(primaryValues), primaryValues, values)
	})
}

func updateRowTx(ctx context.Context, tx *sql.Tx, schema, tableName string, table *config.Table, primary []string, primaryValues, values map[string]string) error {
	var sets, conditions []string
	var args []any
	for _, column := range sortedKeys(values) {
		physical := column
		if rule := table.Columns[strings.ToLower(column)]; rule != nil {
			physical = rule.Physical
		}
		sets = append(sets, quoteIdentifier(physical)+"=?")
		args = append(args, values[column])
	}
	for _, column := range primary {
		conditions = append(conditions, quoteIdentifier(column)+"=?")
		args = append(args, primaryValues[column])
	}
	statement := "UPDATE " + qualified(schema, tableName) + " SET " + strings.Join(sets, ",") + " WHERE " + strings.Join(conditions, " AND ")
	result, err := tx.ExecContext(ctx, statement, args...)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return fmt.Errorf("expected one row for %s %v, affected %d", tableName, primaryValues, affected)
	}
	return nil
}

func selectCurrent(ctx context.Context, db *sql.DB, schema, tableName string, table *config.Table, primaryValues map[string]string, columns []string) (map[string]string, error) {
	var conditions []string
	var args []any
	for _, column := range sortedKeys(primaryValues) {
		conditions = append(conditions, quoteIdentifier(column)+"=?")
		args = append(args, primaryValues[column])
	}
	physicalColumns := make([]string, len(columns))
	for index, column := range columns {
		physicalColumns[index] = column
		if rule := table.Columns[strings.ToLower(column)]; rule != nil {
			physicalColumns[index] = rule.Physical
		}
	}
	query := "SELECT " + quotedList(physicalColumns) + " FROM " + qualified(schema, tableName) + " WHERE " + strings.Join(conditions, " AND ")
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

func loadPrimaryKeys(ctx context.Context, db *sql.DB, schema, table string) ([]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT COLUMN_NAME FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA=? AND TABLE_NAME=? AND CONSTRAINT_NAME='PRIMARY' ORDER BY ORDINAL_POSITION", schema, table)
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

func dataSource(source config.Source) string {
	address := source.Address
	schema := source.Schema
	return fmt.Sprintf("%s:%s@tcp(%s)/%s?timeout=10s&readTimeout=2m&writeTimeout=2m&charset=utf8mb4", source.Username, source.Password, address, schema)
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

func qualified(schema, table string) string {
	table = quoteIdentifier(table)
	if schema == "" {
		return table
	}
	return quoteIdentifier(schema) + "." + table
}

func quotedList(columns []string) string {
	result := make([]string, len(columns))
	for index, column := range columns {
		result[index] = quoteIdentifier(column)
	}
	return strings.Join(result, ",")
}

func quoteIdentifier(value string) string {
	return "`" + strings.ReplaceAll(value, "`", "``") + "`"
}
