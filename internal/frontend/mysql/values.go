package mysql

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/engine"
	"github.com/go-mysql-org/go-mysql/client"
	m "github.com/go-mysql-org/go-mysql/mysql"
)

var le = binary.LittleEndian
var malformed = m.ErrMalformPacket

func bit(b []byte, i int) bool { return b[i/8]&(1<<(i%8)) != 0 }

// split returns the unprefixed bytes and the number of wire bytes consumed.
// Keeping untouched wire spans avoids precision loss for temporal and numeric fields.
func split(b []byte, t byte) ([]byte, int, error) {
	if len(b) == 0 {
		return nil, 0, malformed
	}
	n := 0
	switch t {
	case m.MYSQL_TYPE_TINY:
		n = 1
	case m.MYSQL_TYPE_SHORT, m.MYSQL_TYPE_YEAR:
		n = 2
	case m.MYSQL_TYPE_LONG, m.MYSQL_TYPE_INT24, m.MYSQL_TYPE_FLOAT:
		n = 4
	case m.MYSQL_TYPE_LONGLONG, m.MYSQL_TYPE_DOUBLE:
		n = 8
	case m.MYSQL_TYPE_DATE, m.MYSQL_TYPE_TIME, m.MYSQL_TYPE_DATETIME, m.MYSQL_TYPE_TIMESTAMP, m.MYSQL_TYPE_NEWDATE:
		n = int(b[0]) + 1
	default:
		var size uint64
		switch b[0] {
		case 0xfc:
			if len(b) < 3 {
				return nil, 0, malformed
			}
			size = uint64(le.Uint16(b[1:]))
			n = 3
		case 0xfd:
			if len(b) < 4 {
				return nil, 0, malformed
			}
			size = uint64(le.Uint32(b)&0xffffff00) >> 8
			n = 4
		case 0xfe:
			if len(b) < 9 {
				return nil, 0, malformed
			}
			size = le.Uint64(b[1:])
			n = 9
		case 0xfb, 0xff:
			return nil, 0, malformed
		default:
			size = uint64(b[0])
			n = 1
		}
		if size > uint64(len(b)-n) {
			return nil, 0, malformed
		}
		end := n + int(size)
		return b[n:end], end, nil
	}
	if len(b) < n {
		return nil, 0, malformed
	}
	return b[:n], n, nil
}
func stringValue(raw []byte, t byte, unsigned bool) (string, error) {
	var x uint64
	switch t {
	case m.MYSQL_TYPE_TINY:
		x = uint64(raw[0])
	case m.MYSQL_TYPE_SHORT, m.MYSQL_TYPE_YEAR:
		x = uint64(le.Uint16(raw))
	case m.MYSQL_TYPE_LONG, m.MYSQL_TYPE_INT24:
		x = uint64(le.Uint32(raw))
	case m.MYSQL_TYPE_LONGLONG:
		x = le.Uint64(raw)
	case m.MYSQL_TYPE_STRING, m.MYSQL_TYPE_VAR_STRING, m.MYSQL_TYPE_VARCHAR, m.MYSQL_TYPE_BLOB, m.MYSQL_TYPE_TINY_BLOB, m.MYSQL_TYPE_MEDIUM_BLOB, m.MYSQL_TYPE_LONG_BLOB, m.MYSQL_TYPE_NEWDECIMAL, m.MYSQL_TYPE_DECIMAL:
		return string(raw), nil
	default:
		return "", errors.New("unsupported protected field type")
	}
	if unsigned {
		return strconv.FormatUint(x, 10), nil
	}
	shift := 64 - 8*len(raw)
	return strconv.FormatInt(int64(x<<shift)>>shift, 10), nil
}

type prepared struct {
	plan         *engine.Plan
	stmt         *client.Stmt
	pgName       string
	types        []byte
	long         map[int][]byte
	size         int
	epoch        uint64
	out          []byte
	rendered     []string
	rawValues    []string
	pairs        []engine.ValuePair
	fields       []field
	fieldPackets [][]byte
	fieldChanged bool
	fieldEpoch   uint64
	fieldsCached bool
	cursorActive bool
}

func (s *prepared) reset() { s.long = nil; s.size = 0 }

// Rebuild COM_STMT_EXECUTE with explicit types on every execution. Clients
// may omit unchanged types even after a backend statement has been replaced.
func (s *prepared) execute(data []byte, needSQLAudit, needPairs bool) ([]byte, string, []engine.ValuePair, error) {
	defer s.reset()
	p := s.plan
	n := p.Params
	if len(data) < 10 {
		return nil, "", nil, malformed
	}
	flags := data[5]
	if flags&^m.PARAMETER_COUNT_AVAILABLE != 0 && flags != m.CURSOR_TYPE_READ_ONLY {
		return nil, "", nil, malformed
	}
	out := append(s.out[:0], data[:10]...)
	le.PutUint32(out[1:], s.stmt.ID)
	if n == 0 {
		s.out = out
		if needSQLAudit {
			return out, p.SQL, nil, nil
		}
		return out, "", nil, nil
	}
	pos := 10 + (n+7)/8
	if len(data) <= pos {
		return nil, "", nil, malformed
	}
	bitmap := data[10:pos]
	out = append(out, bitmap...)
	out = append(out, 1)
	flag := data[pos]
	pos++
	if flag == 1 {
		if len(data) < pos+2*n {
			return nil, "", nil, malformed
		}
		s.types = append(s.types[:0], data[pos:pos+2*n]...)
		pos += 2 * n
	} else if flag != 0 || len(s.types) != 2*n {
		return nil, "", nil, malformed
	}
	start := len(out)
	out = append(out, s.types...)
	var rendered []string
	if needSQLAudit {
		rendered = s.rendered[:0]
		for range n {
			rendered = append(rendered, "NULL")
		}
		s.rendered = rendered
	}
	var rawValues []string
	if needPairs {
		rawValues = s.rawValues[:0]
		for range n {
			rawValues = append(rawValues, "")
		}
		s.rawValues = rawValues
	}
	pairs := s.pairs[:0]
	if needPairs {
		pairs = append(pairs, p.Pairs...)
	}
	for i := range n {
		kind := s.types[i*2]
		bind, bound := p.Bindings[i]
		if bit(bitmap, i) || kind == m.MYSQL_TYPE_NULL {
			continue
		}
		raw, long := s.long[i]
		used := 0
		if !long {
			var err error
			raw, used, err = split(data[pos:], kind)
			if err != nil {
				return nil, "", nil, err
			}
		} else {
			kind = m.MYSQL_TYPE_LONG_BLOB
			out[start+2*i] = kind
		}
		if bound {
			val, err := stringValue(raw, kind, s.types[2*i+1]&0x80 != 0)
			if err != nil {
				return nil, "", nil, err
			}
			v, err := bind.Apply(val)
			if err != nil {
				return nil, "", nil, err
			}
			out[start+i*2] = m.MYSQL_TYPE_VAR_STRING
			out[start+i*2+1] = 0
			out = appendLengthEncodedString(out, v)
			if needSQLAudit {
				rendered[i] = quoteSQL(v)
			}
			if needPairs {
				rawValues[i] = v
			}
			if needPairs && bind.Column != nil && !bind.Like {
				pairs = append(pairs, engine.ValuePair{Column: bind.Column, Plain: val, Cipher: v, Row: bind.Row})
			}
		} else if long {
			out = appendLengthEncodedBytes(out, raw)
			if needSQLAudit {
				rendered[i] = "X'" + hex.EncodeToString(raw) + "'"
			}
			if needPairs {
				rawValues[i] = string(raw)
			}
		} else {
			out = append(out, data[pos:pos+used]...)
			if needSQLAudit {
				rendered[i] = preparedLiteral(kind, raw, s.types[2*i+1]&0x80 != 0)
			}
			if needPairs {
				rawValues[i] = preparedRawValue(kind, raw, s.types[2*i+1]&0x80 != 0)
			}
		}
		pos += used
	}
	if pos != len(data) {
		return nil, "", nil, malformed
	}
	if needPairs && p.TableDef != nil && len(p.TableDef.Primary) != 0 && len(p.PrimaryParams) != 0 {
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
	s.out = out
	s.pairs = pairs
	executedSQL := ""
	if needSQLAudit {
		executedSQL = renderPreparedSQL(p.SQL, rendered)
	}
	return out, executedSQL, pairs, nil
}

func appendLengthEncodedPrefix(dst []byte, size int) []byte {
	switch {
	case size < 251:
		return append(dst, byte(size))
	case size < 1<<16:
		return append(dst, 0xfc, byte(size), byte(size>>8))
	case size < 1<<24:
		return append(dst, 0xfd, byte(size), byte(size>>8), byte(size>>16))
	default:
		dst = append(dst, 0xfe)
		return le.AppendUint64(dst, uint64(size))
	}
}

func appendLengthEncodedString(dst []byte, value string) []byte {
	dst = appendLengthEncodedPrefix(dst, len(value))
	return append(dst, value...)
}

func appendLengthEncodedBytes(dst, value []byte) []byte {
	dst = appendLengthEncodedPrefix(dst, len(value))
	return append(dst, value...)
}

func quoteSQL(value string) string {
	if !strings.ContainsAny(value, "\\'\x00") {
		return "'" + value + "'"
	}
	var out strings.Builder
	out.Grow(len(value) + 4)
	out.WriteByte('\'')
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\\':
			out.WriteString(`\\`)
		case '\'':
			out.WriteString("''")
		case 0:
			out.WriteString(`\0`)
		default:
			out.WriteByte(value[i])
		}
	}
	out.WriteByte('\'')
	return out.String()
}

func preparedLiteral(kind byte, raw []byte, unsigned bool) string {
	switch kind {
	case m.MYSQL_TYPE_TINY, m.MYSQL_TYPE_SHORT, m.MYSQL_TYPE_LONG, m.MYSQL_TYPE_LONGLONG, m.MYSQL_TYPE_YEAR:
		value, _ := stringValue(raw, kind, unsigned)
		return value
	case m.MYSQL_TYPE_FLOAT:
		return strconv.FormatFloat(float64(math.Float32frombits(le.Uint32(raw))), 'g', -1, 32)
	case m.MYSQL_TYPE_DOUBLE:
		return strconv.FormatFloat(math.Float64frombits(le.Uint64(raw)), 'g', -1, 64)
	case m.MYSQL_TYPE_DATE, m.MYSQL_TYPE_TIME, m.MYSQL_TYPE_DATETIME, m.MYSQL_TYPE_TIMESTAMP, m.MYSQL_TYPE_NEWDATE, m.MYSQL_TYPE_BLOB, m.MYSQL_TYPE_TINY_BLOB, m.MYSQL_TYPE_MEDIUM_BLOB, m.MYSQL_TYPE_LONG_BLOB, m.MYSQL_TYPE_BIT, m.MYSQL_TYPE_GEOMETRY:
		return "X'" + hex.EncodeToString(raw) + "'"
	default:
		return quoteSQL(string(raw))
	}
}

func preparedRawValue(kind byte, raw []byte, unsigned bool) string {
	switch kind {
	case m.MYSQL_TYPE_TINY, m.MYSQL_TYPE_SHORT, m.MYSQL_TYPE_LONG, m.MYSQL_TYPE_LONGLONG, m.MYSQL_TYPE_YEAR:
		value, _ := stringValue(raw, kind, unsigned)
		return value
	case m.MYSQL_TYPE_FLOAT:
		return strconv.FormatFloat(float64(math.Float32frombits(le.Uint32(raw))), 'g', -1, 32)
	case m.MYSQL_TYPE_DOUBLE:
		return strconv.FormatFloat(math.Float64frombits(le.Uint64(raw)), 'g', -1, 64)
	default:
		return string(raw)
	}
}

func renderPreparedSQL(template string, arguments []string) string {
	var result strings.Builder
	result.Grow(len(template) + len(arguments)*8)
	argument := 0
	var quote byte
	for i := 0; i < len(template); i++ {
		ch := template[i]
		if quote != 0 {
			result.WriteByte(ch)
			if ch == quote {
				if i+1 < len(template) && template[i+1] == quote {
					result.WriteByte(template[i+1])
					i++
				} else {
					quote = 0
				}
			} else if ch == '\\' && i+1 < len(template) {
				result.WriteByte(template[i+1])
				i++
			}
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
			result.WriteByte(ch)
			continue
		}
		if ch == '?' && argument < len(arguments) {
			result.WriteString(arguments[argument])
			argument++
			continue
		}
		result.WriteByte(ch)
	}
	return result.String()
}

type field struct {
	kind        byte
	unsigned    bool
	col         *config.Column
	show        *config.Table
	create      bool
	meta        metaRole
	db          *config.Database
	table       *config.Table
	primary     int
	skipDecrypt bool
	skipMask    bool
}

type metaRole uint8

const (
	metaNone metaRole = iota
	metaSchema
	metaTable
	metaColumn
)

func metadataRole(f *m.Field) metaRole {
	name := f.OrgName
	if len(name) == 0 {
		name = f.Name
	}
	switch strings.ToUpper(string(name)) {
	case "COLUMN_NAME":
		return metaColumn
	case "TABLE_NAME":
		return metaTable
	case "SCHEMA_NAME", "TABLE_SCHEMA", "CONSTRAINT_SCHEMA", "UNIQUE_CONSTRAINT_SCHEMA",
		"REFERENCED_TABLE_SCHEMA", "EVENT_SCHEMA", "ROUTINE_SCHEMA", "TRIGGER_SCHEMA":
		return metaSchema
	default:
		return metaNone
	}
}

func describe(db *config.Database, p *engine.Plan, f *m.Field, i int) (field, bool) {
	d := field{
		kind: f.Type, unsigned: f.Flag&m.UNSIGNED_FLAG != 0, primary: -1,
		skipDecrypt: p.SkipEncrypt, skipMask: p.SkipMask,
	}
	if p.Info {
		d.db = db
		d.meta = metadataRole(f)
		return d, d.meta != metaNone
	}
	if (p.ShowCreate && i == 1) || (p.ShowColumns && i == 0) {
		d.show = db.Tables[p.Table]
		d.create = p.ShowCreate
		return d, d.show != nil
	}
	if string(f.Schema) == db.Source.Schema {
		f.Schema = []byte(db.Name)
		f.Data = nil
	}
	tab := db.Tables[strings.ToLower(string(f.OrgTable))]
	if tab == nil {
		return d, false
	}
	d.table = tab
	columnName := f.OrgName
	if len(columnName) == 0 {
		columnName = f.Name
	}
	for index, primary := range tab.Primary {
		if strings.EqualFold(primary, string(columnName)) {
			d.primary = index
			break
		}
	}
	d.col = tab.Physical[strings.ToLower(string(f.OrgName))]
	if d.col == nil {
		return d, false
	}
	f.Data = nil
	if strings.EqualFold(string(f.Name), d.col.Physical) {
		f.Name = []byte(d.col.Name)
	}
	f.OrgName = []byte(d.col.Name)
	f.Type = m.MYSQL_TYPE_VAR_STRING
	f.Charset = 45
	f.Flag &^= m.BINARY_FLAG | m.UNSIGNED_FLAG
	return d, true
}

// infoRow maps physical schema and protected-column metadata back to the
// logical database. Other fields retain their original wire encoding.
func infoRow(data []byte, fields []field, bin bool, allowedSchemas map[string]bool, out []byte) ([]byte, bool, error) {
	pos := 0
	header := 0
	if bin {
		pos = 1 + (len(fields)+9)/8
		header = pos
		if len(data) < pos || data[0] != 0 {
			return nil, false, malformed
		}
	}
	type cell struct {
		raw   []byte
		span  []byte
		null  bool
		value string
	}
	cells := make([]cell, len(fields))
	tableName := ""
	for i, f := range fields {
		if bin {
			if bit(data[1:], i+2) {
				cells[i].null = true
				continue
			}
		} else if pos < len(data) && data[pos] == 0xfb {
			cells[i] = cell{span: data[pos : pos+1], null: true}
			pos++
			continue
		}
		t := f.kind
		if !bin {
			t = m.MYSQL_TYPE_STRING
		}
		raw, n, err := split(data[pos:], t)
		if err != nil {
			return nil, false, err
		}
		cells[i] = cell{raw: raw, span: data[pos : pos+n]}
		if f.meta != metaNone {
			value, err := stringValue(raw, t, f.unsigned)
			if err != nil {
				return nil, false, err
			}
			cells[i].value = value
			if f.meta == metaTable {
				tableName = value
			}
		}
		pos += n
	}
	if pos != len(data) {
		return nil, false, malformed
	}
	for i, f := range fields {
		if f.meta != metaSchema || cells[i].null {
			continue
		}
		value := cells[i].value
		if strings.EqualFold(value, f.db.Source.Schema) {
			value = f.db.Name
			cells[i].value = value
		}
		if allowedSchemas != nil && !allowedSchemas[strings.ToLower(value)] {
			return nil, false, nil
		}
	}
	if bin {
		out = append(out, data[:header]...)
	}
	for i, f := range fields {
		c := cells[i]
		if c.null {
			if !bin {
				out = append(out, c.span...)
			}
			continue
		}
		if f.meta == metaNone {
			out = append(out, c.span...)
			continue
		}
		value := c.value
		switch f.meta {
		case metaSchema:
			// Already mapped and authorized in the first pass.
		case metaColumn:
			if table := f.db.Tables[strings.ToLower(tableName)]; table != nil {
				if col := table.Physical[strings.ToLower(value)]; col != nil && col.Codec != nil && col.Physical != col.Name {
					value = col.Name
				}
			} else if tableName == "" {
				// COLUMNS projections often omit TABLE_NAME. Map a physical
				// cipher name only when every matching rule agrees on the
				// public column name.
				logical := ""
				for _, table := range f.db.Tables {
					col := table.Physical[strings.ToLower(value)]
					if col == nil || col.Codec == nil || col.Physical == col.Name {
						continue
					}
					if logical != "" && !strings.EqualFold(logical, col.Name) {
						logical = ""
						break
					}
					logical = col.Name
				}
				if logical != "" {
					value = logical
				}
			}
		}
		out = appendLengthEncodedString(out, value)
	}
	return out, true, nil
}
func (f field) decorate(v string) (string, error) {
	if f.show != nil {
		if !f.create {
			if c := f.show.Physical[strings.ToLower(v)]; c != nil {
				return c.Name, nil
			}
			return v, nil
		}
		quote := func(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }
		for _, c := range f.show.Columns {
			v = strings.ReplaceAll(v, quote(c.Physical), quote(c.Name))
		}
		return v, nil
	}
	c := f.col
	if c.Codec != nil && !f.skipDecrypt {
		var err error
		v, err = c.Codec.Decrypt(v)
		if err != nil {
			return "", err
		}
	}
	if c.Mask != nil && !f.skipMask {
		v = c.Mask(v)
	}
	return v, nil
}
func row(data []byte, fields []field, bin bool, pairs *[]engine.ValuePair, out []byte) ([]byte, error) {
	pos := 0
	if bin {
		pos = 1 + (len(fields)+9)/8
		if len(data) < pos || data[0] != 0 {
			return nil, malformed
		}
	}
	out = append(out, data[:pos]...)
	var primaryParts []string
	firstPair := 0
	if pairs != nil {
		for _, f := range fields {
			if f.table != nil && len(f.table.Primary) > 0 {
				primaryParts = make([]string, len(f.table.Primary))
				break
			}
		}
		firstPair = len(*pairs)
	}
	for i, f := range fields {
		t := byte(m.MYSQL_TYPE_STRING)
		if bin {
			if bit(data[1:], i+2) {
				continue
			}
			t = f.kind
		} else if pos < len(data) && data[pos] == 0xfb {
			out = append(out, 0xfb)
			pos++
			continue
		}
		raw, n, err := split(data[pos:], t)
		if err != nil {
			return nil, err
		}
		if pairs != nil && f.primary >= 0 && f.primary < len(primaryParts) {
			if primaryValue, valueErr := stringValue(raw, t, f.unsigned); valueErr == nil {
				primaryParts[f.primary] = primaryValue
			}
		}
		if f.col == nil && f.show == nil {
			out = append(out, data[pos:pos+n]...)
		} else {
			val, err := stringValue(raw, t, f.unsigned)
			if err != nil {
				return nil, err
			}
			cipherValue := val
			val, err = f.decorate(val)
			if err != nil {
				return nil, err
			}
			if pairs != nil && f.col != nil && f.col.Codec != nil && !f.skipDecrypt {
				plain := val
				if f.col.Mask != nil {
					plain, err = f.col.Codec.Decrypt(cipherValue)
					if err != nil {
						return nil, err
					}
				}
				*pairs = append(*pairs, engine.ValuePair{Column: f.col, Plain: plain, Cipher: cipherValue})
			}
			out = appendLengthEncodedString(out, val)
		}
		pos += n
	}
	if pos != len(data) {
		return nil, malformed
	}
	if pairs == nil {
		return out, nil
	}
	completePrimary := len(primaryParts) != 0
	for _, part := range primaryParts {
		if part == "" {
			completePrimary = false
		}
	}
	if completePrimary {
		primary := engine.EncodePrimaryParts(primaryParts)
		for index := firstPair; index < len(*pairs); index++ {
			(*pairs)[index].PrimaryKey = primary
		}
	}
	return out, nil
}
