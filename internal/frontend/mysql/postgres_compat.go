package mysql

import (
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/go-hobby/jm/internal/dialect"
	"github.com/go-hobby/jm/internal/engine"
	m "github.com/go-mysql-org/go-mysql/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

var postgresAutoCommitPattern = regexp.MustCompile(`(?is)^\s*set\s+(?:(?:session|local)\s+|@@(?:session\.|local\.)?)?autocommit\s*=\s*(0|1|on|off|true|false)\s*;?\s*$`)
var postgresMetadataConditionPattern = regexp.MustCompile(`(?is)\b(TABLE_SCHEMA|TABLE_NAME|COLUMN_NAME)\s*(=|LIKE)\s*'((?:''|\\.|[^'])*)'`)

func (s *session) handlePostgresSessionControl(sqlText string, more bool) (bool, error) {
	if match := postgresAutoCommitPattern.FindStringSubmatch(sqlText); match != nil {
		if err := s.connect(); err != nil {
			return true, err
		}
		enabled := match[1] == "1" || strings.EqualFold(match[1], "on") || strings.EqualFold(match[1], "true")
		if enabled {
			if s.pg.PgConn().TxStatus() != 'I' {
				if _, err := s.pg.Exec(s.ctx, "COMMIT"); err != nil {
					return true, s.backendError(err)
				}
			}
			s.setSessionStatus((s.statusFlags &^ m.SERVER_STATUS_IN_TRANS) | m.SERVER_STATUS_AUTOCOMMIT)
		} else {
			if s.pg.PgConn().TxStatus() == 'I' {
				if _, err := s.pg.Exec(s.ctx, "BEGIN"); err != nil {
					return true, s.backendError(err)
				}
			}
			s.setSessionStatus((s.statusFlags | m.SERVER_STATUS_IN_TRANS) &^ m.SERVER_STATUS_AUTOCOMMIT)
		}
		return true, s.sendPostgresOK(0, more)
	}
	words := leadingSQLWords(sqlText, 5)
	if len(words) == 0 || words[0] != "SET" {
		return false, nil
	}
	// Connector/J initializes these MySQL session variables before running
	// business SQL. PostgreSQL has no equivalent for several of them; they are
	// safe no-ops in the proxy session.
	setting := words[1:]
	if len(setting) > 0 && (setting[0] == "SESSION" || setting[0] == "LOCAL" || setting[0] == "GLOBAL") {
		setting = setting[1:]
	}
	if len(setting) > 0 {
		switch setting[0] {
		case "NAMES", "CHARACTER", "CHARSET", "SQL_MODE", "TIME_ZONE", "NET_WRITE_TIMEOUT",
			"NET_READ_TIMEOUT", "WAIT_TIMEOUT", "INTERACTIVE_TIMEOUT", "INNODB_LOCK_WAIT_TIMEOUT":
			return true, s.sendPostgresOK(0, more)
		}
		if strings.HasPrefix(setting[0], "CHARACTER_SET_") || strings.HasPrefix(setting[0], "COLLATION_") ||
			strings.HasPrefix(setting[0], "SQL_SELECT_LIMIT") {
			return true, s.sendPostgresOK(0, more)
		}
		if setting[0] == "TRANSACTION" {
			if err := s.connect(); err != nil {
				return true, err
			}
			translated := translatePostgresTransactionSettings(sqlText)
			if translated != "" {
				if _, err := s.pg.Exec(s.ctx, translated); err != nil {
					return true, s.backendError(err)
				}
				return true, s.sendPostgresOK(0, more)
			}
		}
	}
	trimmedSet := strings.TrimSpace(sqlText[len(words[0]):])
	trimmedSet = strings.TrimSpace(strings.TrimPrefix(strings.ToUpper(trimmedSet), "SESSION"))
	trimmedSet = strings.TrimSpace(strings.TrimPrefix(strings.ToUpper(trimmedSet), "LOCAL"))
	if strings.HasPrefix(trimmedSet, "@") {
		return true, s.sendPostgresOK(0, more)
	}
	return false, nil
}

func translatePostgresTransactionSettings(sqlText string) string {
	trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(sqlText), ";"))
	lower := strings.ToLower(trimmed)
	prefixes := []string{"set session transaction ", "set local transaction ", "set transaction "}
	for _, prefix := range prefixes {
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		rest := strings.TrimSpace(trimmed[len(prefix):])
		restLower := strings.ToLower(rest)
		switch {
		case strings.HasPrefix(restLower, "isolation level "):
			return "SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL " + strings.TrimSpace(rest[len("isolation level "):])
		case restLower == "read only" || restLower == "read write":
			return "SET TRANSACTION " + strings.ToUpper(rest)
		}
	}
	return ""
}

func (s *session) ensurePostgresTransaction() error {
	if s.pg == nil {
		if err := s.connect(); err != nil {
			return err
		}
	}
	if s.front.IsAutoCommit() || s.pg.PgConn().TxStatus() != 'I' {
		return nil
	}
	if _, err := s.pg.Exec(s.ctx, "BEGIN"); err != nil {
		return s.backendError(err)
	}
	s.setSessionStatus(s.statusFlags | m.SERVER_STATUS_IN_TRANS)
	return nil
}

func (s *session) updatePostgresTransactionStatus(sqlText string) error {
	words := leadingSQLWords(sqlText, 3)
	if len(words) == 0 {
		return nil
	}
	switch words[0] {
	case "BEGIN":
		s.setSessionStatus(s.statusFlags | m.SERVER_STATUS_IN_TRANS)
	case "START":
		if len(words) > 1 && words[1] == "TRANSACTION" {
			s.setSessionStatus(s.statusFlags | m.SERVER_STATUS_IN_TRANS)
		}
	case "COMMIT":
		return s.finishPostgresTransaction()
	case "ROLLBACK":
		if len(words) > 1 && words[1] == "TO" {
			return nil
		}
		return s.finishPostgresTransaction()
	}
	return nil
}

func (s *session) finishPostgresTransaction() error {
	autoCommit := s.statusFlags&m.SERVER_STATUS_AUTOCOMMIT != 0 || s.front.IsAutoCommit()
	status := s.statusFlags &^ m.SERVER_STATUS_IN_TRANS
	if autoCommit {
		s.setSessionStatus(status | m.SERVER_STATUS_AUTOCOMMIT)
		return nil
	}
	if _, err := s.pg.Exec(s.ctx, "BEGIN"); err != nil {
		return s.backendError(err)
	}
	s.setSessionStatus((status &^ m.SERVER_STATUS_AUTOCOMMIT) | m.SERVER_STATUS_IN_TRANS)
	return nil
}

func (s *session) setSessionStatus(status uint16) {
	s.statusFlags = status
	if s.front != nil {
		s.front.UnsetStatus(0xffff)
		s.front.SetStatus(status)
	}
}

func rewritePostgresSystemVariables(sqlText string, autoCommit bool) string {
	tokens, err := dialect.LexPostgres(sqlText)
	if err != nil {
		return sqlText
	}
	var out strings.Builder
	changed := false
	for index := 0; index < len(tokens); {
		if tokens[index].Kind != dialect.PostgresSymbol || tokens[index].Text != "@" ||
			index+1 >= len(tokens) || tokens[index+1].Kind != dialect.PostgresSymbol || tokens[index+1].Text != "@" {
			out.WriteString(tokens[index].Text)
			index++
			continue
		}
		next := index + 2
		scope := ""
		if next < len(tokens) && tokens[next].Kind == dialect.PostgresWord {
			scope = tokens[next].Upper
			if scope == "SESSION" || scope == "LOCAL" || scope == "GLOBAL" {
				next++
				if next >= len(tokens) || tokens[next].Text != "." {
					out.WriteString(tokens[index].Text + tokens[index+1].Text)
					index += 2
					continue
				}
				next++
			}
		}
		name, ok := postgresVariableName(tokens, next)
		if !ok {
			out.WriteString(tokens[index].Text + tokens[index+1].Text)
			index += 2
			continue
		}
		replacement := postgresSystemVariable(name, autoCommit)
		out.WriteString(replacement)
		changed = true
		index = next + 1
	}
	if !changed {
		return sqlText
	}
	return out.String()
}

func postgresVariableName(tokens []dialect.PostgresToken, index int) (string, bool) {
	if index >= len(tokens) {
		return "", false
	}
	if tokens[index].Kind == dialect.PostgresWord {
		return strings.ToLower(tokens[index].Text), true
	}
	if tokens[index].Kind == dialect.PostgresQuotedIdentifier && len(tokens[index].Text) >= 2 {
		text := tokens[index].Text
		if text[0] == '"' && text[len(text)-1] == '"' {
			inner := strings.ReplaceAll(text[1:len(text)-1], `""`, `"`)
			return strings.ToLower(inner), true
		}
	}
	return "", false
}

func postgresSystemVariable(name string, autoCommit bool) string {
	switch name {
	case "version_comment":
		return quotePostgresSQL("PostgreSQL")
	case "version":
		return "current_setting('server_version')"
	case "auto_increment_increment", "auto_increment_offset":
		return "1"
	case "character_set_client", "character_set_connection", "character_set_results", "character_set_server", "character_set_database":
		return quotePostgresSQL("utf8mb4")
	case "collation_connection", "collation_server", "collation_database":
		return quotePostgresSQL("utf8mb4_general_ci")
	case "sql_mode", "init_connect":
		return quotePostgresSQL("")
	case "lower_case_table_names":
		return "0"
	case "max_allowed_packet":
		return "67108864"
	case "time_zone":
		return quotePostgresSQL("+00:00")
	case "transaction_isolation", "tx_isolation":
		return "current_setting('transaction_isolation')"
	case "transaction_read_only", "tx_read_only":
		return "current_setting('transaction_read_only')"
	case "autocommit":
		if autoCommit {
			return "1"
		}
		return "0"
	case "wait_timeout", "interactive_timeout", "net_read_timeout", "net_write_timeout":
		return "28800"
	default:
		return "NULL"
	}
}

func (s *session) postgresFieldList(table, wildcard string) error {
	if err := s.connect(); err != nil {
		return err
	}
	rows, err := s.pg.QueryRows(s.ctx, `
		SELECT column_name
		FROM information_schema.columns
		WHERE table_schema = $1 AND table_name = $2
		ORDER BY ordinal_position`, s.db.Source.Schema, table)
	if err != nil {
		return s.backendError(err)
	}
	defer rows.Close()
	var fields []*m.Field
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return s.backendError(err)
		}
		if wildcard != "" && !mysqlLikeMatch(wildcard, name) {
			continue
		}
		field := &m.Field{
			Name: []byte(name), OrgName: []byte(name),
			Schema: []byte(s.db.Source.Schema), Table: []byte(table),
			OrgTable: []byte(table), Charset: 45, ColumnLength: 255 * 4,
			Type: m.MYSQL_TYPE_VAR_STRING,
		}
		_, _ = describe(s.db, &engine.Plan{}, field, len(fields))
		fields = append(fields, field)
	}
	if err := rows.Err(); err != nil {
		return s.backendError(err)
	}
	return s.front.WriteValue(fields)
}

func (s *session) executePostgresShowTables(p *engine.Plan, more bool) error {
	if err := s.connect(); err != nil {
		return err
	}
	schema := s.db.Source.Schema
	query := `SELECT table_name, table_type FROM information_schema.tables
		WHERE table_schema = $1 AND table_type IN ('BASE TABLE', 'VIEW')`
	args := []any{schema}
	if p.ShowPattern != "" {
		query += ` AND table_name LIKE $2`
		args = append(args, p.ShowPattern)
	}
	query += ` ORDER BY table_name`
	rows, err := s.pg.QueryRows(s.ctx, query, args...)
	if err != nil {
		return s.backendError(err)
	}
	defer rows.Close()
	names := []string{"Tables_in_" + s.db.Name}
	if p.ShowFull {
		names = append(names, "Table_type")
	}
	var values [][]any
	for rows.Next() {
		var table, kind string
		if err := rows.Scan(&table, &kind); err != nil {
			return s.backendError(err)
		}
		if p.ShowFull {
			values = append(values, []any{table, kind})
		} else {
			values = append(values, []any{table})
		}
	}
	if err := rows.Err(); err != nil {
		return s.backendError(err)
	}
	return s.sendPostgresSimpleText(names, values, more)
}

func (s *session) executePostgresTableMetadata(p *engine.Plan, more bool) error {
	if err := s.connect(); err != nil {
		return err
	}
	rows, err := s.pg.QueryRows(s.ctx, `
		SELECT a.attname,
		       pg_catalog.format_type(a.atttypid, a.atttypmod),
		       CASE WHEN a.attnotnull THEN 'NO' ELSE 'YES' END,
		       pg_catalog.pg_get_expr(d.adbin, d.adrelid),
		       a.attidentity
		FROM pg_catalog.pg_attribute a
		JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = c.oid AND d.adnum = a.attnum
		WHERE n.nspname = $1 AND c.relname = $2
		  AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum`, s.db.Source.Schema, p.Table)
	if err != nil {
		return s.backendError(err)
	}
	defer rows.Close()
	type columnInfo struct {
		name, dataType, nullable, identity string
		defaultValue                       *string
	}
	var columns []columnInfo
	for rows.Next() {
		var column columnInfo
		if err := rows.Scan(&column.name, &column.dataType, &column.nullable, &column.defaultValue, &column.identity); err != nil {
			return s.backendError(err)
		}
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		return s.backendError(err)
	}
	if len(columns) == 0 {
		return m.NewError(m.ER_NO_SUCH_TABLE, "Table '"+s.db.Name+"."+p.Table+"' doesn't exist")
	}
	table := s.db.Tables[p.Table]
	publicName := func(physical string) string {
		if table != nil {
			if column := table.Physical[strings.ToLower(physical)]; column != nil {
				return column.Name
			}
		}
		return physical
	}
	if p.ShowCreate {
		var ddl strings.Builder
		ddl.WriteString("CREATE TABLE ")
		ddl.WriteString(quotePostgresIdentifier(publicName(p.Table)))
		ddl.WriteString(" (\n")
		for index, column := range columns {
			if index != 0 {
				ddl.WriteString(",\n")
			}
			ddl.WriteString("  ")
			ddl.WriteString(quotePostgresIdentifier(publicName(column.name)))
			ddl.WriteString(" ")
			ddl.WriteString(column.dataType)
			if column.nullable == "NO" {
				ddl.WriteString(" NOT NULL")
			}
		}
		if table != nil && len(table.Primary) != 0 {
			ddl.WriteString(",\n  PRIMARY KEY (")
			for index, primary := range table.Primary {
				if index != 0 {
					ddl.WriteString(", ")
				}
				ddl.WriteString(quotePostgresIdentifier(publicName(primary)))
			}
			ddl.WriteString(")")
		}
		ddl.WriteString("\n)")
		return s.sendPostgresSimpleText([]string{"Table", "Create Table"}, [][]any{{s.db.Name, ddl.String()}}, more)
	}
	names := []string{"Field", "Type", "Null", "Key", "Default", "Extra"}
	var values [][]any
	for _, column := range columns {
		logical := publicName(column.name)
		key := ""
		if table != nil {
			for _, primary := range table.Primary {
				if strings.EqualFold(primary, column.name) || strings.EqualFold(primary, logical) {
					key = "PRI"
					break
				}
			}
		}
		var defaultValue any
		if column.defaultValue != nil {
			defaultValue = *column.defaultValue
		}
		extra := ""
		if column.identity != "" {
			extra = "auto_increment"
		}
		values = append(values, []any{logical, column.dataType, column.nullable, key, defaultValue, extra})
	}
	return s.sendPostgresSimpleText(names, values, more)
}

func (s *session) executePostgresShowCompatibility(p *engine.Plan, more bool) error {
	if err := s.connect(); err != nil {
		return err
	}
	words := leadingSQLWords(p.Original, 3)
	if len(words) < 2 {
		return errors.New("unsupported SHOW statement for PostgreSQL backend")
	}
	switch words[1] {
	case "VARIABLES":
		pattern := p.ShowPattern
		if pattern == "" {
			pattern = showLikePattern(p.Original)
		}
		variables := map[string]string{
			"auto_increment_increment": "1", "autocommit": "ON", "character_set_client": "utf8mb4",
			"character_set_connection": "utf8mb4", "character_set_results": "utf8mb4", "character_set_server": "utf8mb4",
			"collation_connection": "utf8mb4_general_ci", "collation_server": "utf8mb4_general_ci",
			"lower_case_table_names": "0", "max_allowed_packet": "67108864", "sql_mode": "",
			"time_zone": "UTC", "transaction_isolation": "READ COMMITTED", "version": "8.0.33-jm-postgres",
			"version_comment": "jm PostgreSQL proxy",
		}
		keys := make([]string, 0, len(variables))
		for key := range variables {
			if pattern == "" || mysqlLikeMatch(pattern, key) {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		values := make([][]any, 0, len(keys))
		for _, key := range keys {
			values = append(values, []any{key, variables[key]})
		}
		return s.sendPostgresSimpleText([]string{"Variable_name", "Value"}, values, more)
	case "STATUS":
		return s.sendPostgresSimpleText([]string{"Variable_name", "Value"}, [][]any{
			{"Threads_connected", strconv.FormatInt(s.rt.Active.Load(), 10)},
			{"Threads_running", strconv.FormatInt(s.rt.Active.Load(), 10)},
		}, more)
	case "WARNINGS", "ERRORS":
		return s.sendPostgresSimpleText([]string{"Level", "Code", "Message"}, nil, more)
	case "ENGINES":
		return s.sendPostgresSimpleText([]string{"Engine", "Support", "Comment", "Transactions", "XA", "Savepoints"}, [][]any{
			{"PostgreSQL", "DEFAULT", "PostgreSQL backend through jm", "YES", "NO", "YES"},
		}, more)
	case "CHARSET":
		return s.sendPostgresSimpleText([]string{"Charset", "Description", "Default collation", "Maxlen"}, [][]any{
			{"utf8mb4", "UTF-8 Unicode", "utf8mb4_general_ci", "4"},
		}, more)
	case "COLLATION":
		return s.sendPostgresSimpleText([]string{"Collation", "Charset", "Id", "Default", "Compiled", "Sortlen"}, [][]any{
			{"utf8mb4_general_ci", "utf8mb4", "45", "Yes", "Yes", "1"},
		}, more)
	case "INDEX", "KEYS":
		return s.sendPostgresSimpleText([]string{
			"Table", "Non_unique", "Key_name", "Seq_in_index", "Column_name", "Collation",
			"Cardinality", "Sub_part", "Packed", "Null", "Index_type", "Comment", "Index_comment", "Visible", "Expression",
		}, nil, more)
	default:
		return errors.New("unsupported SHOW statement for PostgreSQL backend")
	}
}

func isPostgresJDBCColumnsMetadata(sqlText string) bool {
	upper := strings.ToUpper(sqlText)
	return strings.Contains(upper, "INFORMATION_SCHEMA.COLUMNS") &&
		strings.Contains(upper, "AS IS_AUTOINCREMENT") &&
		strings.Contains(upper, "COLUMN_TYPE")
}

// executePostgresJDBCColumnsMetadata emulates the MySQL-specific
// INFORMATION_SCHEMA.COLUMNS projection generated by Connector/J
// DatabaseMetaData.getColumns. Returning the JDBC result directly avoids
// pretending PostgreSQL implements MySQL-only LOCATE/COLUMN_TYPE expressions.
func (s *session) executePostgresJDBCColumnsMetadata(p *engine.Plan, more bool) error {
	if err := s.connect(); err != nil {
		return err
	}
	conditions := make(map[string]struct {
		operator string
		value    string
	})
	for _, match := range postgresMetadataConditionPattern.FindAllStringSubmatch(p.Original, -1) {
		value := strings.ReplaceAll(match[3], `\\`, `\`)
		value = strings.ReplaceAll(value, `\'`, `'`)
		value = strings.ReplaceAll(value, `''`, `'`)
		conditions[strings.ToUpper(match[1])] = struct {
			operator string
			value    string
		}{operator: strings.ToUpper(match[2]), value: value}
	}
	if schema, ok := conditions["TABLE_SCHEMA"]; ok {
		if !mysqlLikeMatch(schema.value, s.db.Name) && !mysqlLikeMatch(schema.value, s.db.Source.Schema) {
			return s.sendPostgresSimpleText(postgresJDBCColumnNames(), nil, more)
		}
	}
	rows, err := s.pg.QueryRows(s.ctx, `
		SELECT c.relname,
		       a.attname,
		       pg_catalog.format_type(a.atttypid, a.atttypmod),
		       a.attnotnull,
		       pg_catalog.pg_get_expr(d.adbin, d.adrelid),
		       pg_catalog.col_description(a.attrelid, a.attnum),
		       a.attidentity,
		       a.attnum,
		       COALESCE(ic.character_maximum_length, ic.numeric_precision, ic.datetime_precision, 0)::bigint,
		       COALESCE(ic.numeric_scale, 0)::bigint
		FROM pg_catalog.pg_class c
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid
		LEFT JOIN information_schema.columns ic
		  ON ic.table_schema = n.nspname AND ic.table_name = c.relname AND ic.column_name = a.attname
		LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = c.oid AND d.adnum = a.attnum
		WHERE n.nspname = $1 AND c.relkind IN ('r', 'p', 'v', 'm', 'f')
		  AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY c.relname, a.attnum`, s.db.Source.Schema)
	if err != nil {
		return s.backendError(err)
	}
	defer rows.Close()
	databaseTermSchema := strings.Contains(
		strings.ToUpper(strings.Join(strings.Fields(p.Original), " ")),
		"SELECT TABLE_CATALOG, TABLE_SCHEMA",
	)
	var values [][]any
	for rows.Next() {
		var table, column, typeName, identity string
		var notNull bool
		var defaultValue, comment *string
		var ordinal, columnSize, decimalDigits int64
		if err := rows.Scan(&table, &column, &typeName, &notNull, &defaultValue, &comment,
			&identity, &ordinal, &columnSize, &decimalDigits); err != nil {
			return s.backendError(err)
		}
		logicalColumn := column
		if configured := s.db.Tables[strings.ToLower(table)]; configured != nil {
			if mapped := configured.Physical[strings.ToLower(column)]; mapped != nil {
				logicalColumn = mapped.Name
			}
		}
		if condition, ok := conditions["TABLE_NAME"]; ok && !metadataPatternMatches(condition.operator, condition.value, table) {
			continue
		}
		if condition, ok := conditions["COLUMN_NAME"]; ok && !metadataPatternMatches(condition.operator, condition.value, logicalColumn) {
			continue
		}
		nullable := int64(0)
		isNullable := "NO"
		if !notNull {
			nullable = 1
			isNullable = "YES"
		}
		var remarks, columnDefault any
		if comment != nil {
			remarks = *comment
		}
		if defaultValue != nil {
			columnDefault = *defaultValue
		}
		jdbcType, mysqlType, charOctets := postgresJDBCType(typeName, columnSize, decimalDigits)
		autoIncrement := "NO"
		if identity != "" {
			autoIncrement = "YES"
		}
		firstColumns := []any{s.db.Name, nil}
		if databaseTermSchema {
			firstColumns[0], firstColumns[1] = s.db.Name, s.db.Name
		}
		row := append(firstColumns,
			table, logicalColumn, jdbcType, mysqlType, columnSize, int64(0), decimalDigits, int64(10),
			nullable, remarks, columnDefault, int64(0), int64(0), charOctets, ordinal, isNullable,
			nil, nil, nil, nil, autoIncrement, "NO")
		values = append(values, row)
	}
	if err := rows.Err(); err != nil {
		return s.backendError(err)
	}
	return s.sendPostgresSimpleText(postgresJDBCColumnNames(), values, more)
}

func metadataPatternMatches(operator, pattern, value string) bool {
	if operator == "LIKE" {
		return mysqlLikeMatch(pattern, value)
	}
	return pattern == value
}

func postgresJDBCColumnNames() []string {
	return []string{
		"TABLE_SCHEMA", "TABLE_CATALOG", "TABLE_NAME", "COLUMN_NAME", "DATA_TYPE", "TYPE_NAME",
		"COLUMN_SIZE", "BUFFER_LENGTH", "DECIMAL_DIGITS", "NUM_PREC_RADIX", "NULLABLE", "REMARKS",
		"COLUMN_DEF", "SQL_DATA_TYPE", "SQL_DATETIME_SUB", "CHAR_OCTET_LENGTH", "ORDINAL_POSITION",
		"IS_NULLABLE", "SCOPE_CATALOG", "SCOPE_SCHEMA", "SCOPE_TABLE", "SOURCE_DATA_TYPE",
		"IS_AUTOINCREMENT", "IS_GENERATEDCOLUMN",
	}
}

func postgresJDBCType(typeName string, size, scale int64) (int64, string, int64) {
	lower := strings.ToLower(typeName)
	switch {
	case strings.HasPrefix(lower, "int8"), strings.HasPrefix(lower, "bigint"):
		return -5, "BIGINT", int64(19)
	case strings.HasPrefix(lower, "int4"), strings.HasPrefix(lower, "integer"):
		return 4, "INT", int64(10)
	case strings.HasPrefix(lower, "int2"), strings.HasPrefix(lower, "smallint"):
		return 5, "SMALLINT", int64(5)
	case strings.HasPrefix(lower, "bool"):
		return -7, "BIT", int64(1)
	case strings.HasPrefix(lower, "float4"), strings.HasPrefix(lower, "real"):
		return 7, "FLOAT", size
	case strings.HasPrefix(lower, "float8"), strings.HasPrefix(lower, "double"):
		return 8, "DOUBLE", size
	case strings.HasPrefix(lower, "numeric"), strings.HasPrefix(lower, "decimal"):
		return 2, "DECIMAL", size
	case strings.HasPrefix(lower, "bytea"):
		return -4, "LONGBLOB", size
	case strings.HasPrefix(lower, "timestamp"):
		return 93, "TIMESTAMP", int64(19)
	case lower == "date":
		return 91, "DATE", int64(10)
	case strings.HasPrefix(lower, "time"):
		return 92, "TIME", int64(8)
	case strings.HasPrefix(lower, "json"):
		return 12, "JSON", size
	case strings.HasPrefix(lower, "varchar"), strings.HasPrefix(lower, "character varying"):
		return 12, "VARCHAR", size * 4
	case strings.HasPrefix(lower, "text"):
		return 12, "TEXT", int64(65535 * 4)
	default:
		return 12, strings.ToUpper(typeName), size
	}
}

func (s *session) sendPostgresSimpleText(names []string, values [][]any, more bool) error {
	fields := make([]*m.Field, len(names))
	packets := make([][]byte, len(names))
	for index, name := range names {
		fields[index] = &m.Field{
			Name: []byte(name), OrgName: []byte(name), Charset: 45,
			ColumnLength: 1024, Type: m.MYSQL_TYPE_VAR_STRING,
		}
		packets[index] = fields[index].Dump()
	}
	status := s.statusFlags
	if status == 0 {
		status = m.SERVER_STATUS_AUTOCOMMIT
	}
	if more {
		status |= m.SERVER_MORE_RESULTS_EXISTS
	}
	if err := s.send(m.PutLengthEncodedInt(uint64(len(fields)))); err != nil {
		return err
	}
	for _, packet := range packets {
		if err := s.send(packet); err != nil {
			return err
		}
	}
	if err := s.send(postgresEOFPacket(status)); err != nil {
		return err
	}
	for _, row := range values {
		var packet []byte
		for _, value := range row {
			if value == nil {
				packet = append(packet, 0xfb)
				continue
			}
			formatted, err := m.FormatTextValue(value)
			if err != nil {
				return err
			}
			packet = appendLengthEncodedBytes(packet, formatted)
		}
		if err := s.send(packet); err != nil {
			return err
		}
		s.auditRows++
	}
	return s.send(postgresEOFPacket(status))
}

func quotePostgresIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func showLikePattern(sqlText string) string {
	lower := strings.ToLower(sqlText)
	index := strings.Index(lower, " like ")
	if index < 0 {
		return ""
	}
	value := strings.TrimSpace(sqlText[index+len(" like "):])
	value = strings.TrimSuffix(value, ";")
	if len(value) >= 2 && (value[0] == '\'' || value[0] == '"') && value[len(value)-1] == value[0] {
		value = strings.ReplaceAll(value[1:len(value)-1], value[:1]+value[:1], value[:1])
		return value
	}
	return ""
}

func mysqlLikeMatch(pattern, value string) bool {
	var expression strings.Builder
	expression.WriteByte('^')
	for _, ch := range pattern {
		switch ch {
		case '%':
			expression.WriteString(".*")
		case '_':
			expression.WriteByte('.')
		default:
			expression.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	expression.WriteByte('$')
	matched, _ := regexp.MatchString("(?is)"+expression.String(), value)
	return matched
}

func postgresMySQLError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return nil
	}
	code := uint16(m.ER_UNKNOWN_ERROR)
	switch pgErr.Code {
	case "23505":
		code = m.ER_DUP_ENTRY
	case "23503":
		code = m.ER_NO_REFERENCED_ROW_2
	case "23502":
		code = m.ER_BAD_NULL_ERROR
	case "42P01":
		code = m.ER_NO_SUCH_TABLE
	case "42703":
		code = m.ER_BAD_FIELD_ERROR
	case "42601", "42P18":
		code = m.ER_PARSE_ERROR
	case "40001", "40P01":
		code = m.ER_LOCK_DEADLOCK
	case "28P01":
		code = m.ER_ACCESS_DENIED_ERROR
	}
	message := pgErr.Message
	if pgErr.Detail != "" {
		message += ": " + pgErr.Detail
	}
	return m.NewError(code, message)
}
