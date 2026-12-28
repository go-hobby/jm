package mysql

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/go-hobby/jm/internal/engine"
	m "github.com/go-mysql-org/go-mysql/mysql"
	"github.com/go-mysql-org/go-mysql/server"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type pgColumnOrigin struct {
	table  string
	column string
}

func pgOriginKey(tableOID uint32, attribute uint16) uint64 {
	return uint64(tableOID)<<16 | uint64(attribute)
}

func (s *session) loadPGColumnOrigins() error {
	if s.pgOrigins != nil {
		return nil
	}
	rows, err := s.pg.QueryRows(s.ctx, `
		SELECT c.oid::bigint, a.attnum, c.relname, a.attname
		FROM pg_catalog.pg_class c
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid
		WHERE n.nspname = $1
		  AND c.relkind IN ('r', 'p', 'v', 'm', 'f')
		  AND a.attnum > 0 AND NOT a.attisdropped`, s.db.Source.Schema)
	if err != nil {
		return s.backendError(err)
	}
	defer rows.Close()
	origins := make(map[uint64]pgColumnOrigin)
	for rows.Next() {
		var oid int64
		var attribute int16
		var table, column string
		if err := rows.Scan(&oid, &attribute, &table, &column); err != nil {
			return s.backendError(err)
		}
		origins[pgOriginKey(uint32(oid), uint16(attribute))] = pgColumnOrigin{table: table, column: column}
	}
	if err := rows.Err(); err != nil {
		return s.backendError(err)
	}
	s.pgOrigins = origins
	return nil
}

func (s *session) postgresField(p *engine.Plan, fd pgconn.FieldDescription, index int) (*m.Field, field, bool) {
	fieldType, flags := postgresMySQLType(fd.DataTypeOID)
	mf := &m.Field{
		Name: []byte(fd.Name), OrgName: []byte(fd.Name),
		Schema: []byte(s.db.Source.Schema), Table: []byte(fd.Name),
		OrgTable: []byte(fd.Name), Charset: 45,
		ColumnLength: 255 * 4, Type: fieldType, Flag: flags,
	}
	origin, hasOrigin := s.pgOrigins[pgOriginKey(fd.TableOID, fd.TableAttributeNumber)]
	if hasOrigin {
		mf.OrgTable = []byte(origin.table)
		mf.OrgName = []byte(origin.column)
		mf.Table = []byte(origin.table)
	}
	described, changed := describe(s.db, p, mf, index)
	return mf, described, changed
}

func postgresMySQLType(oid uint32) (byte, uint16) {
	switch oid {
	case pgtype.BoolOID:
		return m.MYSQL_TYPE_TINY, 0
	case pgtype.Int2OID:
		return m.MYSQL_TYPE_SHORT, 0
	case pgtype.Int4OID:
		return m.MYSQL_TYPE_LONG, 0
	case pgtype.Int8OID:
		return m.MYSQL_TYPE_LONGLONG, 0
	case pgtype.Float4OID:
		return m.MYSQL_TYPE_FLOAT, 0
	case pgtype.Float8OID:
		return m.MYSQL_TYPE_DOUBLE, 0
	case pgtype.ByteaOID:
		return m.MYSQL_TYPE_BLOB, m.BINARY_FLAG
	default:
		// Dates, numeric decimals and JSON are returned as textual MySQL
		// values. This avoids lossy binary conversions while clients still
		// receive an accurate result-set type for common integers and floats.
		return m.MYSQL_TYPE_VAR_STRING, 0
	}
}

func (s *session) executePostgresQueryPlan(p *engine.Plan, command byte, forceMore bool) error {
	if p.ShowTables {
		return s.executePostgresShowTables(p, forceMore)
	}
	if p.ShowColumns || p.ShowCreate {
		return s.executePostgresTableMetadata(p, forceMore)
	}
	if len(leadingSQLWords(p.Original, 1)) != 0 && leadingSQLWords(p.Original, 1)[0] == "SHOW" {
		return s.executePostgresShowCompatibility(p, forceMore)
	}
	if p.Info && isPostgresJDBCColumnsMetadata(p.Original) {
		return s.executePostgresJDBCColumnsMetadata(p, forceMore)
	}
	if handled, err := s.handlePostgresSessionControl(p.Original, forceMore); handled {
		return err
	}
	if err := s.connect(); err != nil {
		return err
	}
	if p.DDL {
		if err := s.configureDDLLockTimeout(); err != nil {
			return err
		}
	}
	if command == m.COM_STMT_PREPARE {
		return s.preparePostgres(p)
	}
	if p.Params != 0 {
		return malformed
	}
	if err := s.ensurePostgresTransaction(); err != nil {
		return err
	}
	needPairs := s.rt.EncryptionAuditEnabled() && p.Operation == "ENCRYPT" && !p.SkipEncrypt
	if needPairs {
		s.auditPairs = append(s.auditPairs, p.Pairs...)
	}
	if err := s.loadPGColumnOrigins(); err != nil {
		return err
	}
	sqlText := rewritePostgresSystemVariables(p.SQL, s.front.IsAutoCommit())
	if sqlText != s.auditExecuted {
		s.auditExecuted = sqlText
	}
	rows, err := s.pg.QueryRows(s.ctx, sqlText)
	if err != nil {
		return s.backendError(err)
	}
	result, err := s.sendPostgresRows(p, rows, nil, nil, false, forceMore)
	if err != nil {
		return err
	}
	s.auditAffected += result.affected
	s.auditRows += result.rows
	if needPairs && len(s.auditPairs) != 0 {
		s.rt.RecordEncryption(s.user, s.ip, s.db, p, s.auditPairs)
	}
	if err := s.updatePostgresTransactionStatus(p.Original); err != nil {
		return err
	}
	if p.DDL {
		s.rt.Invalidate(s.db.Name)
	}
	return nil
}

type postgresResultStats struct {
	affected int64
	rows     int64
}

func (s *session) sendPostgresRows(p *engine.Plan, rows pgx.Rows, fixed []field, fixedPackets [][]byte, binaryProtocol, more bool) (postgresResultStats, error) {
	var stats postgresResultStats
	if rows == nil {
		return stats, malformed
	}
	defer rows.Close()
	descriptions := rows.FieldDescriptions()
	if len(descriptions) == 0 && len(fixed) == 0 {
		rows.Close()
		if err := rows.Err(); err != nil {
			return stats, s.backendError(err)
		}
		stats.affected = rows.CommandTag().RowsAffected()
		return stats, s.sendPostgresOK(stats.affected, more)
	}
	fields := fixed
	fieldPackets := fixedPackets
	if len(fields) == 0 {
		fields = make([]field, len(descriptions))
		fieldPackets = make([][]byte, len(descriptions))
		for index, fd := range descriptions {
			mf, described, _ := s.postgresField(p, fd, index)
			fields[index] = described
			fieldPackets[index] = mf.Dump()
		}
	}
	status := s.statusFlags
	if status == 0 {
		status = m.SERVER_STATUS_AUTOCOMMIT
	}
	if more {
		status |= m.SERVER_MORE_RESULTS_EXISTS
	}
	if err := s.send(m.PutLengthEncodedInt(uint64(len(fields)))); err != nil {
		return stats, err
	}
	for _, packet := range fieldPackets {
		if err := s.send(packet); err != nil {
			return stats, err
		}
	}
	if err := s.send(postgresEOFPacket(status)); err != nil {
		return stats, err
	}
	allowed := s.allowedInformationSchemas()
	for rows.Next() {
		raw := rows.RawValues()
		if len(raw) != len(fields) {
			s.broken = true
			return stats, malformed
		}
		values, nulls, err := s.decoratePostgresRow(fields, raw, descriptions, p.Info, allowed)
		if err != nil {
			if errors.Is(err, errSkipPostgresRow) {
				continue
			}
			s.broken = true
			return stats, err
		}
		var encoded []byte
		if binaryProtocol {
			encoded = encodePostgresBinaryRow(fields, values, nulls)
		} else {
			encoded = encodePostgresTextRow(values, nulls)
		}
		if err := s.send(encoded); err != nil {
			return stats, err
		}
		stats.rows++
	}
	if err := rows.Err(); err != nil {
		s.broken = true
		return stats, s.backendError(err)
	}
	rows.Close()
	stats.affected = rows.CommandTag().RowsAffected()
	if err := s.send(postgresEOFPacket(status)); err != nil {
		return stats, err
	}
	return stats, nil
}

func (s *session) sendPostgresOK(affected int64, more bool) error {
	status := s.statusFlags
	if status == 0 {
		status = m.SERVER_STATUS_AUTOCOMMIT
	}
	if more {
		status |= m.SERVER_MORE_RESULTS_EXISTS
	}
	packet := []byte{m.OK_HEADER}
	packet = append(packet, m.PutLengthEncodedInt(uint64(affected))...)
	packet = append(packet, 0)
	packet = append(packet, byte(status), byte(status>>8), 0, 0)
	return s.send(packet)
}

func postgresEOFPacket(status uint16) []byte {
	return []byte{m.EOF_HEADER, 0, 0, byte(status), byte(status >> 8)}
}

func encodePostgresTextRow(values [][]byte, nulls []bool) []byte {
	var out []byte
	for index, value := range values {
		if nulls[index] {
			out = append(out, 0xfb)
			continue
		}
		out = appendLengthEncodedBytes(out, value)
	}
	return out
}

func encodePostgresBinaryRow(fields []field, values [][]byte, nulls []bool) []byte {
	bitmapLength := (len(fields) + 9) / 8
	out := make([]byte, 1+bitmapLength)
	for index, f := range fields {
		if nulls[index] {
			out[1+(index+2)/8] |= 1 << uint((index+2)%8)
			continue
		}
		value := values[index]
		switch f.kind {
		case m.MYSQL_TYPE_TINY:
			n, _ := strconv.ParseUint(string(value), 10, 8)
			out = append(out, byte(n))
		case m.MYSQL_TYPE_SHORT:
			n, _ := strconv.ParseInt(string(value), 10, 16)
			out = le.AppendUint16(out, uint16(n))
		case m.MYSQL_TYPE_LONG:
			n, _ := strconv.ParseInt(string(value), 10, 32)
			out = le.AppendUint32(out, uint32(n))
		case m.MYSQL_TYPE_LONGLONG:
			if f.unsigned {
				n, _ := strconv.ParseUint(string(value), 10, 64)
				out = le.AppendUint64(out, n)
			} else {
				n, _ := strconv.ParseInt(string(value), 10, 64)
				out = le.AppendUint64(out, uint64(n))
			}
		case m.MYSQL_TYPE_FLOAT:
			n, _ := strconv.ParseFloat(string(value), 32)
			out = le.AppendUint32(out, uint32(float32(n)))
		case m.MYSQL_TYPE_DOUBLE:
			n, _ := strconv.ParseFloat(string(value), 64)
			out = le.AppendUint64(out, math.Float64bits(n))
		default:
			out = appendLengthEncodedBytes(out, value)
		}
	}
	return out
}

func (s *session) decoratePostgresRow(fields []field, raw [][]byte, descriptions []pgconn.FieldDescription, info bool, allowed map[string]bool) ([][]byte, []bool, error) {
	values := make([][]byte, len(raw))
	nulls := make([]bool, len(raw))
	for index := range raw {
		if raw[index] == nil {
			nulls[index] = true
			continue
		}
		values[index] = postgresRawValue(descriptions, index, raw[index])
	}
	if info {
		tableName := ""
		for index, f := range fields {
			if f.meta == metaTable && !nulls[index] {
				tableName = string(values[index])
			}
		}
		for index, f := range fields {
			if f.meta != metaSchema || nulls[index] {
				continue
			}
			value := string(values[index])
			if strings.EqualFold(value, f.db.Source.Schema) {
				value = f.db.Name
				values[index] = []byte(value)
			}
			if allowed != nil && !allowed[strings.ToLower(value)] {
				return nil, nil, errSkipPostgresRow
			}
		}
		for index, f := range fields {
			if f.meta != metaColumn || nulls[index] {
				continue
			}
			value := string(values[index])
			if table := f.db.Tables[strings.ToLower(tableName)]; table != nil {
				if column := table.Physical[strings.ToLower(value)]; column != nil {
					values[index] = []byte(column.Name)
				}
			} else if tableName == "" {
				logical := ""
				for _, table := range f.db.Tables {
					column := table.Physical[strings.ToLower(value)]
					if column == nil || column.Name == column.Physical {
						continue
					}
					if logical != "" && !strings.EqualFold(logical, column.Name) {
						logical = ""
						break
					}
					logical = column.Name
				}
				if logical != "" {
					values[index] = []byte(logical)
				}
			}
		}
		return values, nulls, nil
	}
	for index, f := range fields {
		if nulls[index] || (f.col == nil && f.show == nil) {
			continue
		}
		value, err := f.decorate(string(values[index]))
		if err != nil {
			return nil, nil, err
		}
		values[index] = []byte(value)
	}
	return values, nulls, nil
}

var errSkipPostgresRow = errors.New("skip unauthorized information_schema row")

func postgresRawValue(descriptions []pgconn.FieldDescription, index int, raw []byte) []byte {
	if index >= len(descriptions) {
		return append([]byte(nil), raw...)
	}
	switch descriptions[index].DataTypeOID {
	case pgtype.BoolOID:
		if string(raw) == "t" {
			return []byte("1")
		}
		return []byte("0")
	case pgtype.ByteaOID:
		if strings.HasPrefix(string(raw), `\x`) {
			decoded := make([]byte, hex.DecodedLen(len(raw)-2))
			if _, err := hex.Decode(decoded, raw[2:]); err == nil {
				return decoded
			}
		}
	}
	return append([]byte(nil), raw...)
}

func (s *session) allowedInformationSchemas() map[string]bool {
	allowed := map[string]bool{"information_schema": true}
	for name := range s.state.DB {
		if s.grants["*"] || s.grants[name] {
			allowed[strings.ToLower(name)] = true
		}
	}
	return allowed
}

func (s *session) preparePostgres(p *engine.Plan) error {
	if len(s.stmts) >= 1024 {
		return errors.New("too many prepared statements")
	}
	if err := s.connect(); err != nil {
		return err
	}
	if err := s.loadPGColumnOrigins(); err != nil {
		return err
	}
	s.next++
	name := fmt.Sprintf("jm_%x_%d", s.front.ConnectionID(), s.next)
	description, err := s.pg.Prepare(s.ctx, name, p.SQL)
	if err != nil {
		return s.backendError(err)
	}
	if len(description.ParamOIDs) != p.Params {
		_ = s.pg.Deallocate(s.ctx, name)
		return malformed
	}
	fields := make([]field, len(description.Fields))
	packets := make([][]byte, len(description.Fields))
	changed := false
	for index, fd := range description.Fields {
		mf, described, edit := s.postgresField(p, fd, index)
		fields[index] = described
		packets[index] = mf.Dump()
		changed = changed || edit
	}
	statement := &server.Stmt{Query: p.SQL}
	statement.ID = s.next
	statement.Params = p.Params
	statement.Columns = len(packets)
	statement.RawColumnFields = packets
	statement.RawParamFields = make([][]byte, p.Params)
	parameterField := (&m.Field{Name: []byte("?")}).Dump()
	for index := range statement.RawParamFields {
		statement.RawParamFields[index] = parameterField
	}
	s.stmts[s.next] = &prepared{
		plan: p, pgName: name, epoch: s.rt.Epoch.Load(),
		fields: fields, fieldPackets: packets, fieldChanged: changed,
		fieldEpoch: s.rt.Epoch.Load(), fieldsCached: len(fields) != 0,
	}
	return s.front.WriteValue(statement)
}

func (s *session) repreparePostgres(st *prepared, epoch uint64) error {
	old := st.pgName
	s.next++
	name := fmt.Sprintf("jm_%x_%d", s.front.ConnectionID(), s.next)
	description, err := s.pg.Prepare(s.ctx, name, st.plan.SQL)
	if err != nil {
		return s.backendError(err)
	}
	if len(description.ParamOIDs) != st.plan.Params {
		_ = s.pg.Deallocate(s.ctx, name)
		return malformed
	}
	if old != "" {
		_ = s.pg.Deallocate(s.ctx, old)
	}
	fields := make([]field, len(description.Fields))
	packets := make([][]byte, len(description.Fields))
	for index, fd := range description.Fields {
		mf, described, _ := s.postgresField(st.plan, fd, index)
		fields[index] = described
		packets[index] = mf.Dump()
	}
	st.pgName = name
	st.epoch = epoch
	st.fields = fields
	st.fieldPackets = packets
	st.fieldsCached = true
	st.fieldEpoch = epoch
	return nil
}

func (s *session) executePostgresPrepared(st *prepared, data []byte, needSQLAudit, needPairs bool) error {
	args, executed, pairs, err := st.executePostgres(data, needSQLAudit, needPairs)
	if err != nil {
		return err
	}
	if needSQLAudit {
		s.auditExecuted = executed
	}
	if needPairs {
		s.auditPairs = append(s.auditPairs, pairs...)
	}
	if err := s.ensurePostgresTransaction(); err != nil {
		return err
	}
	rows, err := s.pg.QueryPrepared(s.ctx, st.pgName, args...)
	if err != nil {
		return s.backendError(err)
	}
	result, err := s.sendPostgresRows(st.plan, rows, st.fields, st.fieldPackets, true, false)
	if err != nil {
		return err
	}
	s.auditAffected += result.affected
	s.auditRows += result.rows
	if len(s.auditPairs) != 0 && st.plan.Operation == "ENCRYPT" {
		s.rt.RecordEncryption(s.user, s.ip, s.db, st.plan, s.auditPairs)
	}
	return s.updatePostgresTransactionStatus(st.plan.Original)
}

func (st *prepared) executePostgres(data []byte, needSQLAudit, needPairs bool) ([]any, string, []engine.ValuePair, error) {
	defer st.reset()
	p := st.plan
	n := p.Params
	if len(data) < 10 {
		return nil, "", nil, malformed
	}
	flags := data[5]
	if flags&(m.CURSOR_TYPE_READ_ONLY|m.CURSOR_TYPE_FOR_UPDATE|m.CURSOR_TYPE_SCROLLABLE) != 0 {
		return nil, "", nil, errors.New("server-side cursors are not supported for PostgreSQL backends")
	}
	if flags&^m.PARAMETER_COUNT_AVAILABLE != 0 {
		return nil, "", nil, malformed
	}
	if n == 0 {
		return nil, p.SQL, nil, nil
	}
	pos := 10 + (n+7)/8
	if len(data) <= pos {
		return nil, "", nil, malformed
	}
	bitmap := data[10:pos]
	if data[pos] != 0 && data[pos] != 1 {
		return nil, "", nil, malformed
	}
	newTypes := data[pos] == 1
	pos++
	if newTypes {
		if len(data) < pos+2*n {
			return nil, "", nil, malformed
		}
		st.types = append(st.types[:0], data[pos:pos+2*n]...)
		pos += 2 * n
	} else if len(st.types) != 2*n {
		return nil, "", nil, malformed
	}
	args := make([]any, n)
	rendered := make([]string, n)
	rawValues := make([]string, n)
	pairs := append([]engine.ValuePair(nil), p.Pairs...)
	for index := range n {
		kind := st.types[index*2]
		unsigned := st.types[index*2+1]&0x80 != 0
		if bit(bitmap, index) || kind == m.MYSQL_TYPE_NULL {
			args[index] = nil
			rendered[index] = "NULL"
			continue
		}
		raw, long := st.long[index]
		used := 0
		if !long {
			var err error
			raw, used, err = split(data[pos:], kind)
			if err != nil {
				return nil, "", nil, err
			}
		} else {
			kind = m.MYSQL_TYPE_LONG_BLOB
		}
		value, text, err := postgresPreparedArgument(kind, raw, unsigned)
		if err != nil {
			return nil, "", nil, err
		}
		if bind, bound := p.Bindings[index]; bound {
			cipher, err := bind.Apply(text)
			if err != nil {
				return nil, "", nil, err
			}
			value = cipher
			text = cipher
			rendered[index] = quotePostgresSQL(cipher)
			if needPairs && bind.Column != nil && !bind.Like {
				pairs = append(pairs, engine.ValuePair{Column: bind.Column, Plain: rawString(raw, kind, unsigned), Cipher: cipher, Row: bind.Row})
			}
		} else {
			rendered[index] = postgresSQLLiteral(value)
		}
		rawValues[index] = text
		args[index] = value
		pos += used
	}
	if pos != len(data) {
		return nil, "", nil, malformed
	}
	if needPairs && p.TableDef != nil && len(p.TableDef.Primary) != 0 {
		parts := make([]string, len(p.TableDef.Primary))
		for position, value := range p.PrimaryLiterals {
			if position >= 0 && position < len(parts) {
				parts[position] = value
			}
		}
		for parameter, position := range p.PrimaryParams {
			if parameter >= 0 && parameter < len(rawValues) && position >= 0 && position < len(parts) {
				parts[position] = rawValues[parameter]
			}
		}
		complete := true
		for _, value := range parts {
			if value == "" {
				complete = false
			}
		}
		if complete {
			primary := engine.EncodePrimaryParts(parts)
			for index := range pairs {
				pairs[index].PrimaryKey = primary
			}
		}
	}
	executed := ""
	if needSQLAudit {
		executed = renderPostgresPreparedSQL(p.SQL, rendered)
	}
	return args, executed, pairs, nil
}

func postgresPreparedArgument(kind byte, raw []byte, unsigned bool) (any, string, error) {
	switch kind {
	case m.MYSQL_TYPE_TINY, m.MYSQL_TYPE_SHORT, m.MYSQL_TYPE_LONG, m.MYSQL_TYPE_LONGLONG, m.MYSQL_TYPE_YEAR:
		text, err := stringValue(raw, kind, unsigned)
		if err != nil {
			return nil, "", err
		}
		if unsigned {
			value, parseErr := strconv.ParseUint(text, 10, 64)
			return value, text, parseErr
		}
		value, parseErr := strconv.ParseInt(text, 10, 64)
		return value, text, parseErr
	case m.MYSQL_TYPE_FLOAT:
		value := float64(math.Float32frombits(le.Uint32(raw)))
		return value, strconv.FormatFloat(value, 'g', -1, 32), nil
	case m.MYSQL_TYPE_DOUBLE:
		value := math.Float64frombits(le.Uint64(raw))
		return value, strconv.FormatFloat(value, 'g', -1, 64), nil
	case m.MYSQL_TYPE_DATE, m.MYSQL_TYPE_NEWDATE, m.MYSQL_TYPE_DATETIME, m.MYSQL_TYPE_TIMESTAMP, m.MYSQL_TYPE_TIME:
		text, err := postgresTemporalText(kind, raw)
		return text, text, err
	case m.MYSQL_TYPE_BLOB, m.MYSQL_TYPE_TINY_BLOB, m.MYSQL_TYPE_MEDIUM_BLOB, m.MYSQL_TYPE_LONG_BLOB, m.MYSQL_TYPE_GEOMETRY:
		value := append([]byte(nil), raw...)
		return value, string(value), nil
	default:
		text := string(raw)
		return text, text, nil
	}
}

func postgresTemporalText(kind byte, raw []byte) (string, error) {
	if len(raw) < 1 {
		return "", malformed
	}
	if kind == m.MYSQL_TYPE_TIME {
		if len(raw) == 1 && raw[0] == 0 {
			return "00:00:00", nil
		}
		if len(raw) < 9 {
			return "", malformed
		}
		days := le.Uint32(raw[1:5])
		hours := days*24 + uint32(raw[5])
		return fmt.Sprintf("%02d:%02d:%02d", hours, raw[6], raw[7]), nil
	}
	if raw[0] == 0 {
		return "0000-00-00", nil
	}
	if len(raw) < 5 {
		return "", malformed
	}
	year := le.Uint16(raw[1:3])
	month, day := raw[3], raw[4]
	if len(raw) == 5 {
		return fmt.Sprintf("%04d-%02d-%02d", year, month, day), nil
	}
	if len(raw) < 8 {
		return "", malformed
	}
	value := fmt.Sprintf("%04d-%02d-%02d %02d:%02d:%02d", year, month, day, raw[5], raw[6], raw[7])
	if len(raw) >= 12 {
		microseconds := le.Uint32(raw[8:12])
		value += fmt.Sprintf(".%06d", microseconds)
	}
	return value, nil
}

func rawString(raw []byte, kind byte, unsigned bool) string {
	if text, err := stringValue(raw, kind, unsigned); err == nil {
		return text
	}
	return string(raw)
}

func quotePostgresSQL(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func postgresSQLLiteral(value any) string {
	switch typed := value.(type) {
	case nil:
		return "NULL"
	case string:
		return quotePostgresSQL(typed)
	case []byte:
		return `decode('` + hex.EncodeToString(typed) + `', 'hex')`
	case int64:
		return strconv.FormatInt(typed, 10)
	case uint64:
		return strconv.FormatUint(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64)
	default:
		return quotePostgresSQL(fmt.Sprint(value))
	}
}

func renderPostgresPreparedSQL(template string, arguments []string) string {
	var out strings.Builder
	out.Grow(len(template) + len(arguments)*8)
	var quote byte
	for index := 0; index < len(template); index++ {
		ch := template[index]
		if quote != 0 {
			out.WriteByte(ch)
			if ch == quote {
				if index+1 < len(template) && template[index+1] == quote {
					out.WriteByte(template[index+1])
					index++
				} else {
					quote = 0
				}
			} else if ch == '\\' && index+1 < len(template) {
				out.WriteByte(template[index+1])
				index++
			}
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
			out.WriteByte(ch)
			continue
		}
		if ch == '$' && index+1 < len(template) && template[index+1] >= '1' && template[index+1] <= '9' {
			end := index + 1
			for end < len(template) && template[end] >= '0' && template[end] <= '9' {
				end++
			}
			position, _ := strconv.Atoi(template[index+1 : end])
			if position >= 1 && position <= len(arguments) {
				out.WriteString(arguments[position-1])
				index = end - 1
				continue
			}
		}
		out.WriteByte(ch)
	}
	return out.String()
}
