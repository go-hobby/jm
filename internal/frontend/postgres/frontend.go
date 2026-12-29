// Package postgres implements a native PostgreSQL wire-protocol frontend.
// Sessions are pinned to PostgreSQL backends and reuse the SQL planner for
// configured encryption, masking, LIKE and audit behavior.
package postgres

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/backend"
	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/dialect"
	"github.com/go-hobby/jm/internal/engine"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type Frontend struct {
	TLS            *tls.Config
	AllowPlaintext bool
	Runtime        *cluster.Runtime
	Drain          time.Duration
	LicenseCheck   func() error
}

var connectionSequence atomic.Uint32

func (f Frontend) Serve(ctx context.Context, listener net.Listener) error {
	sessions, cancelSessions := context.WithCancel(context.Background())
	defer cancelSessions()
	var wg sync.WaitGroup
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	var serveErr error
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() == nil {
				serveErr = err
			}
			break
		}
		if !f.Runtime.Serving() {
			_ = conn.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			stopConn := context.AfterFunc(sessions, func() { _ = conn.Close() })
			defer stopConn()
			defer conn.Close()
			f.Runtime.Active.Add(1)
			defer f.Runtime.Active.Add(-1)
			defer func() {
				if recover() != nil {
					log.Print("closed invalid PostgreSQL session")
				}
			}()
			s := &session{
				rt: f.Runtime, state: f.Runtime.Current.Load(), ctx: sessions,
				tlsConfig: f.TLS, allowPlaintext: f.AllowPlaintext,
				licenseCheck: f.LicenseCheck,
			}
			s.run(conn)
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(f.Drain):
		cancelSessions()
		<-done
	}
	return serveErr
}

type session struct {
	rt             *cluster.Runtime
	state          *cluster.State
	ctx            context.Context
	conn           *wireConn
	tlsConfig      *tls.Config
	allowPlaintext bool
	licenseCheck   func() error
	ip             string
	user, password string
	grants         map[string]bool
	db             *config.Database
	back           *backend.PostgresConn
	stopBack       func() bool
	prepared       map[string]*statement
	portals        map[string]*portal
	nextStatement  atomic.Uint64
	ignoreToSync   bool
}

type statement struct {
	name        string
	original    string
	plan        *engine.Plan
	paramOIDs   []uint32
	fields      []fieldMeta
	backendName string
}

type portal struct {
	statement *statement
	args      []any
	pairs     []engine.ValuePair
	formats   []int16
}

type fieldMeta struct {
	name        string
	typeOID     uint32
	typeSize    int16
	column      *config.Column
	skipMask    bool
	skipDecrypt bool
}

func (s *session) run(conn net.Conn) {
	s.conn = newWireConn(conn)
	s.prepared = map[string]*statement{}
	s.portals = map[string]*portal{}
	s.ip, _, _ = net.SplitHostPort(conn.RemoteAddr().String())
	if err := s.startup(); err != nil {
		log.Printf("PostgreSQL startup failed from %s: %v", s.ip, err)
		return
	}
	defer s.release()
	for {
		kind, body, err := s.conn.readMessage()
		if err != nil {
			return
		}
		if s.ignoreToSync && kind != 'S' && kind != 'X' {
			continue
		}
		switch kind {
		case 'Q':
			s.simpleQuery(strings.TrimSuffix(string(body), "\x00"))
		case 'P':
			s.parseMessage(body)
		case 'B':
			s.bindMessage(body)
		case 'D':
			s.describeMessage(body)
		case 'E':
			s.executeMessage(body)
		case 'C':
			s.closeMessage(body)
		case 'S':
			s.ignoreToSync = false
			s.sendReady()
		case 'H':
		case 'X':
			return
		default:
			s.sendError("0A000", "unsupported frontend message "+string(kind), "")
			s.ignoreToSync = true
		}
	}
}

func (s *session) startup() error {
	for {
		body, err := s.conn.readStartup()
		if err != nil {
			return err
		}
		if len(body) < 4 {
			return errors.New("invalid startup packet")
		}
		code := binary.BigEndian.Uint32(body[:4])
		switch code {
		case sslRequestCode:
			if s.tlsConfig == nil {
				if err := s.conn.writeRaw([]byte{'N'}); err != nil {
					return err
				}
				continue
			}
			if err := s.conn.upgradeTLS(s.tlsConfig); err != nil {
				return err
			}
			continue
		case 80877104: // GSSENCRequest
			if err := s.conn.writeRaw([]byte{'N'}); err != nil {
				return err
			}
			continue
		case cancelRequestCode:
			return errors.New("cancel requests are not supported")
		case protocol30:
			if s.tlsConfig != nil && !s.allowPlaintext {
				if _, ok := s.conn.Conn.(*tls.Conn); !ok {
					_ = s.conn.writeMessage('E', errorResponse("28000", "TLS is required", ""))
					return errors.New("plaintext PostgreSQL connection rejected")
				}
			}
			return s.authenticate(body[4:])
		default:
			_ = s.conn.writeMessage('E', errorResponse("08P01", "unsupported protocol version", ""))
			return errors.New("unsupported PostgreSQL startup protocol")
		}
	}
}

func (s *session) authenticate(parameters []byte) error {
	params := map[string]string{}
	for offset := 0; offset < len(parameters) && parameters[offset] != 0; {
		key, ok := readCString(parameters, &offset)
		if !ok {
			return errors.New("invalid startup parameters")
		}
		value, ok := readCString(parameters, &offset)
		if !ok {
			return errors.New("invalid startup parameters")
		}
		params[key] = value
	}
	s.user = strings.TrimSpace(params["user"])
	databaseName := strings.TrimSpace(params["database"])
	if databaseName == "" {
		databaseName = s.user
	}
	s.password, s.grants = s.state.Account(s.user, s.ip)
	if s.user == "" || s.password == "" {
		_ = s.conn.writeMessage('E', errorResponse("28P01", "password authentication failed", ""))
		return errors.New("unknown PostgreSQL account")
	}
	db := s.state.DB[databaseName]
	if db == nil || (!s.grants[databaseName] && !s.grants["*"]) {
		_ = s.conn.writeMessage('E', errorResponse("3D000", "database access denied", databaseName))
		return errors.New("database access denied")
	}
	if db.Source.Type != "postgres" {
		_ = s.conn.writeMessage('E', errorResponse("0A000", "database does not use a PostgreSQL backend", ""))
		return errors.New("non-PostgreSQL logical database")
	}
	if s.licenseCheck != nil {
		if err := s.licenseCheck(); err != nil {
			s.rt.LicenseRejected.Add(1)
			_ = s.conn.writeMessage('E', errorResponse("28000", "license invalid: "+err.Error(), ""))
			return err
		}
	} else {
		_ = s.conn.writeMessage('E', errorResponse("28000", "license guard is not configured", ""))
		return errors.New("license guard is not configured")
	}
	s.db = db

	if err := s.conn.writeMessage('R', authSASL()); err != nil {
		return err
	}
	kind, passwordMessage, err := s.conn.readMessage()
	if err != nil || kind != 'p' {
		return errors.New("expected SASL initial response")
	}
	offset := 0
	mechanism, ok := readCString(passwordMessage, &offset)
	if !ok || mechanism != "SCRAM-SHA-256" || offset+4 > len(passwordMessage) {
		return errors.New("unsupported SASL mechanism")
	}
	length := int(int32(binary.BigEndian.Uint32(passwordMessage[offset : offset+4])))
	offset += 4
	if length < 0 || offset+length > len(passwordMessage) {
		return errors.New("invalid SASL initial response")
	}
	scram, err := newSCRAMServer(s.password)
	if err != nil {
		return err
	}
	serverFirst, err := scram.first(string(passwordMessage[offset : offset+length]))
	if err != nil {
		_ = s.conn.writeMessage('E', errorResponse("28P01", "SCRAM authentication failed", ""))
		return err
	}
	continuation := authRequest(11)
	continuation = append(continuation, serverFirst...)
	if err := s.conn.writeMessage('R', continuation); err != nil {
		return err
	}
	kind, finalMessage, err := s.conn.readMessage()
	if err != nil || kind != 'p' {
		return errors.New("expected SASL final response")
	}
	finalPayload := strings.TrimSuffix(string(finalMessage), "\x00")
	serverFinal, err := scram.final(finalPayload)
	if err != nil {
		_ = s.conn.writeMessage('E', errorResponse("28P01", "password authentication failed", ""))
		return err
	}
	saslFinal := authRequest(12)
	saslFinal = append(saslFinal, serverFinal...)
	if err := s.conn.writeMessage('R', saslFinal); err != nil {
		return err
	}
	if err := s.conn.writeMessage('R', authRequest(0)); err != nil {
		return err
	}
	for _, parameter := range [][2]string{
		{"server_version", "16.0-srun-proxy"},
		{"server_encoding", "UTF8"},
		{"client_encoding", "UTF8"},
		{"DateStyle", "ISO, MDY"},
		{"integer_datetimes", "on"},
		{"standard_conforming_strings", "on"},
		{"application_name", params["application_name"]},
	} {
		body := appendCString(nil, parameter[0])
		body = appendCString(body, parameter[1])
		if err := s.conn.writeMessage('S', body); err != nil {
			return err
		}
	}
	backendKey := make([]byte, 8)
	binary.BigEndian.PutUint32(backendKey[0:4], connectionSequence.Add(1))
	binary.BigEndian.PutUint32(backendKey[4:8], uint32(time.Now().UnixNano()))
	if err := s.conn.writeMessage('K', backendKey); err != nil {
		return err
	}
	s.sendReady()
	return nil
}

func (s *session) sendReady() {
	status := byte('I')
	if s.back != nil {
		status = s.back.PgConn().TxStatus()
	}
	_ = s.conn.writeMessage('Z', []byte{status})
}

func (s *session) sendError(code, message, detail string) {
	_ = s.conn.writeMessage('E', errorResponse(code, message, detail))
}

func (s *session) release() {
	for name, st := range s.prepared {
		if st.backendName != "" {
			_ = s.back.Deallocate(context.Background(), st.backendName)
		}
		delete(s.prepared, name)
	}
	if s.back != nil {
		if s.stopBack != nil {
			s.stopBack()
			s.stopBack = nil
		}
		s.state.Pools[s.db.Name].ReleasePostgres(s.back, s.ctx.Err() == nil)
		s.back = nil
	}
}

func (s *session) connect() error {
	if s.back != nil {
		return nil
	}
	if s.licenseCheck != nil {
		if err := s.licenseCheck(); err != nil {
			return err
		}
	}
	connection, err := s.state.Pools[s.db.Name].AcquirePostgres(s.ctx)
	if err != nil {
		return fmt.Errorf("backend unavailable: %w", err)
	}
	if err := connection.UseSchema(s.ctx, s.db.Source.Schema); err != nil {
		s.state.Pools[s.db.Name].ReleasePostgres(connection, false)
		return err
	}
	s.back = connection
	if socket := connection.PgConn().Conn(); socket != nil {
		s.stopBack = context.AfterFunc(s.ctx, func() { _ = socket.Close() })
	}
	return nil
}

func (s *session) rawPlan(sqlText, operation string) *engine.Plan {
	return &engine.Plan{
		Original: sqlText, SQL: sqlText, Operation: operation,
		SkipEncrypt: true, SkipMask: true,
	}
}

func (s *session) planQuery(sqlText string) (*engine.Plan, error) {
	if !postgresSQLReferencesTable(sqlText, s.db.Tables) {
		operation := "QUERY"
		words := leadingWords(sqlText)
		if len(words) > 0 {
			switch words[0] {
			case "INSERT":
				operation = "ENCRYPT"
			case "UPDATE", "DELETE":
				operation = "ENCRYPT"
			case "BEGIN", "COMMIT", "ROLLBACK", "SET":
				operation = "CONTROL"
			}
		}
		return s.rawPlan(sqlText, operation), nil
	}
	plannerSQL := postgresSQLForPlanner(sqlText)
	plan, err := engine.PlanSQL(s.db, plannerSQL, nil)
	if err != nil {
		return nil, err
	}
	plan.Original = sqlText
	return plan, nil
}

func postgresSQLForPlanner(sqlText string) string {
	tokens, err := dialect.LexPostgres(sqlText)
	if err != nil {
		return sqlText
	}
	var out strings.Builder
	for index := 0; index < len(tokens); index++ {
		if tokens[index].Kind == dialect.PostgresQuotedIdentifier {
			identifier := postgresIdentifierName(tokens[index].Text)
			out.WriteByte('`')
			out.WriteString(strings.ReplaceAll(identifier, "`", "``"))
			out.WriteByte('`')
			continue
		}
		if tokens[index].Text == "$" && index+1 < len(tokens) &&
			tokens[index+1].Kind == dialect.PostgresNumber {
			if _, err := strconv.Atoi(tokens[index+1].Text); err == nil {
				out.WriteByte('?')
				index++
				continue
			}
		}
		out.WriteString(tokens[index].Text)
	}
	return out.String()
}

func leadingWords(sqlText string) []string {
	fields := strings.Fields(strings.ToUpper(strings.TrimSpace(sqlText)))
	if len(fields) == 0 {
		return nil
	}
	return strings.FieldsFunc(fields[0], func(r rune) bool {
		return r < 'A' || r > 'Z'
	})
}

func (s *session) simpleQuery(sqlText string) {
	started := time.Now()
	if strings.TrimSpace(sqlText) == "" {
		_ = s.conn.writeMessage('I', nil)
		s.sendReady()
		return
	}
	originalSQL := sqlText
	sqlText = s.rewriteCurrentDatabase(sqlText)
	if err := s.connect(); err != nil {
		s.sendError("08006", err.Error(), "")
		s.sendReady()
		return
	}
	plan, err := s.planQuery(sqlText)
	if err != nil {
		s.recordSQL(originalSQL, sqlText, "QUERY", err, started, 0, 0, nil)
		s.sendError("42601", err.Error(), "")
		s.sendReady()
		return
	}
	plan.Original = originalSQL
	if len(plan.Pairs) != 0 {
		s.rt.RecordEncryption(s.user, s.ip, s.db, plan, plan.Pairs)
	}
	s.executePlan(plan, nil, nil, true, started, "Q")
	s.sendReady()
}

func (s *session) executePlan(plan *engine.Plan, args []any, formats []int16, describe bool, started time.Time, command string) (int64, int64, error) {
	rows, err := s.back.QueryRows(s.ctx, plan.SQL, args...)
	if err != nil {
		mapped := nativeError(err)
		s.recordSQL(plan.Original, plan.SQL, plan.Operation, err, started, 0, 0, nil)
		s.sendError(mapped.code, mapped.message, mapped.detail)
		return 0, 0, err
	}
	defer rows.Close()
	descriptions := rows.FieldDescriptions()
	fields := s.describeFields(plan, descriptions)
	datnameIndex := -1
	var logicalDatabases map[string][]string
	if isDatabaseCatalogQuery(plan.Original) || isDatabaseCatalogQuery(plan.SQL) {
		datnameIndex = databaseNameProjectionIndex(plan.Original)
		if datnameIndex < 0 || datnameIndex >= len(descriptions) {
			datnameIndex = databaseNameColumnIndex(descriptions)
		}
		if datnameIndex >= 0 {
			logicalDatabases = s.logicalDatabaseMapping()
		}
	}
	if len(fields) > 0 && describe {
		s.sendRowDescription(fields, formats)
	}
	var rowCount int64
	for rows.Next() {
		values := rows.RawValues()
		if datnameIndex >= 0 {
			physical := ""
			if datnameIndex < len(values) && values[datnameIndex] != nil {
				physical = string(values[datnameIndex])
			}
			for _, logical := range logicalDatabases[physical] {
				logicalValues := append([][]byte(nil), values...)
				logicalValues[datnameIndex] = []byte(logical)
				if code, err := s.writeDataRow(fields, formats, logicalValues); err != nil {
					if code != "" {
						s.sendError(code, err.Error(), "")
					}
					return rowCount, rowCount, err
				}
				rowCount++
			}
			continue
		}
		if code, err := s.writeDataRow(fields, formats, values); err != nil {
			if code == "" {
				code = "XX000"
			}
			s.recordSQL(plan.Original, plan.SQL, plan.Operation, err, started, 0, rowCount, nil)
			s.sendError(code, err.Error(), "")
			return rowCount, rowCount, err
		}
		rowCount++
	}
	if err := rows.Err(); err != nil {
		mapped := nativeError(err)
		s.recordSQL(plan.Original, plan.SQL, plan.Operation, err, started, 0, rowCount, nil)
		s.sendError(mapped.code, mapped.message, mapped.detail)
		return rowCount, rowCount, err
	}
	rows.Close()
	tag := rows.CommandTag().String()
	if tag == "" {
		tag = commandTag(plan, len(fields), rowCount)
	}
	body := appendCString(nil, tag)
	_ = s.conn.writeMessage('C', body)
	affected := rows.CommandTag().RowsAffected()
	s.recordSQL(plan.Original, plan.SQL, plan.Operation, nil, started, affected, rowCount, nil)
	return affected, rowCount, nil
}

func (s *session) writeDataRow(fields []fieldMeta, formats []int16, values [][]byte) (string, error) {
	packet := make([]byte, 2)
	binary.BigEndian.PutUint16(packet, uint16(len(fields)))
	for index := range fields {
		if index >= len(values) || values[index] == nil {
			packet = append(packet, 0xff, 0xff, 0xff, 0xff)
			continue
		}
		value := values[index]
		if fields[index].column != nil {
			text := string(value)
			var err error
			if fields[index].column.Codec != nil && !fields[index].skipDecrypt {
				text, err = fields[index].column.Codec.Decrypt(text)
			}
			if err == nil && fields[index].column.Mask != nil && !fields[index].skipMask {
				text = fields[index].column.Mask(text)
			}
			if err != nil {
				return "XX000", err
			}
			value = []byte(text)
		}
		format := int16(0)
		if len(formats) == 1 {
			format = formats[0]
		} else if index < len(formats) {
			format = formats[index]
		}
		if format == 1 {
			encoded, err := encodeBinaryValue(fields[index].typeOID, value)
			if err != nil {
				return "0A000", err
			}
			value = encoded
		}
		length := make([]byte, 4)
		binary.BigEndian.PutUint32(length, uint32(len(value)))
		packet = append(packet, length...)
		packet = append(packet, value...)
	}
	return "", s.conn.writeMessage('D', packet)
}

func commandTag(plan *engine.Plan, fieldCount int, rows int64) string {
	if fieldCount > 0 || strings.HasPrefix(strings.ToUpper(strings.TrimSpace(plan.SQL)), "SELECT") {
		return fmt.Sprintf("SELECT %d", rows)
	}
	word := strings.ToUpper(strings.TrimSpace(plan.SQL))
	switch {
	case strings.HasPrefix(word, "INSERT"):
		return "INSERT 0 1"
	case strings.HasPrefix(word, "UPDATE"):
		return "UPDATE 1"
	case strings.HasPrefix(word, "DELETE"):
		return "DELETE 1"
	default:
		return strings.ToUpper(strings.Fields(word + " OK")[0])
	}
}

func (s *session) describeFields(plan *engine.Plan, descriptions []pgconn.FieldDescription) []fieldMeta {
	fields := make([]fieldMeta, len(descriptions))
	for index, fd := range descriptions {
		fields[index] = fieldMeta{
			name: string(fd.Name), typeOID: fd.DataTypeOID, typeSize: fd.DataTypeSize,
			skipMask: plan.SkipMask, skipDecrypt: plan.SkipEncrypt,
		}
		if plan.TableDef != nil {
			if column := plan.TableDef.Physical[strings.ToLower(string(fd.Name))]; column != nil {
				fields[index].name = column.Name
				fields[index].column = column
			} else if column := plan.TableDef.Columns[strings.ToLower(string(fd.Name))]; column != nil {
				fields[index].column = column
			}
		}
	}
	return fields
}

func (s *session) sendRowDescription(fields []fieldMeta, formats []int16) {
	body := make([]byte, 2)
	binary.BigEndian.PutUint16(body, uint16(len(fields)))
	for index, field := range fields {
		body = appendCString(body, field.name)
		meta := make([]byte, 18)
		binary.BigEndian.PutUint32(meta[0:4], 0) // table OID
		binary.BigEndian.PutUint16(meta[4:6], 0) // attribute number
		oid := field.typeOID
		if oid == 0 {
			oid = pgtype.TextOID
		}
		binary.BigEndian.PutUint32(meta[6:10], oid)
		size := field.typeSize
		if size == 0 {
			size = -1
		}
		binary.BigEndian.PutUint16(meta[10:12], uint16(int16(size)))
		binary.BigEndian.PutUint32(meta[12:16], 0xffffffff) // typmod -1
		format := uint16(0)
		if len(formats) == 1 {
			format = uint16(formats[0])
		} else if index < len(formats) {
			format = uint16(formats[index])
		}
		binary.BigEndian.PutUint16(meta[16:18], format)
		body = append(body, meta...)
	}
	_ = s.conn.writeMessage('T', body)
}

func (s *session) parseMessage(body []byte) {
	offset := 0
	name, ok := readCString(body, &offset)
	query, ok2 := readCString(body, &offset)
	if !ok || !ok2 || offset+2 > len(body) {
		s.protocolError("08P01", "invalid Parse message")
		return
	}
	count := int(binary.BigEndian.Uint16(body[offset : offset+2]))
	offset += 2
	if offset+count*4 != len(body) {
		s.protocolError("08P01", "invalid Parse parameter OIDs")
		return
	}
	if _, exists := s.prepared[name]; exists && name != "" {
		s.protocolError("42P05", "prepared statement already exists")
		return
	}
	originalQuery := query
	query = s.rewriteCurrentDatabase(query)
	if err := s.connect(); err != nil {
		s.protocolError("08006", err.Error())
		return
	}
	plan, err := s.planQuery(query)
	if err != nil {
		s.protocolError("42601", err.Error())
		return
	}
	plan.Original = originalQuery
	s.nextStatement.Add(1)
	backendName := fmt.Sprintf("srun_proxy_%d_%d", time.Now().UnixNano(), s.nextStatement.Load())
	description, err := s.back.Prepare(s.ctx, backendName, plan.SQL)
	if err != nil {
		mapped := nativeError(err)
		s.protocolError(mapped.code, mapped.message)
		return
	}
	fields := s.describeFields(plan, description.Fields)
	paramOIDs := description.ParamOIDs
	if len(paramOIDs) == 0 && count > 0 {
		paramOIDs = make([]uint32, count)
		for i := range paramOIDs {
			paramOIDs[i] = pgtype.TextOID
		}
	}
	st := &statement{
		name: name, original: originalQuery, plan: plan, paramOIDs: paramOIDs,
		fields: fields, backendName: backendName,
	}
	s.prepared[name] = st
	_ = s.conn.writeMessage('1', nil)
}

func (s *session) bindMessage(body []byte) {
	offset := 0
	portalName, ok := readCString(body, &offset)
	statementName, ok2 := readCString(body, &offset)
	if !ok || !ok2 || offset+2 > len(body) {
		s.protocolError("08P01", "invalid Bind message")
		return
	}
	st := s.prepared[statementName]
	if st == nil {
		s.protocolError("26000", "prepared statement does not exist")
		return
	}
	formatCount := int(binary.BigEndian.Uint16(body[offset : offset+2]))
	offset += 2
	if offset+formatCount*2 > len(body) {
		s.protocolError("08P01", "invalid Bind parameter formats")
		return
	}
	formats := make([]int16, formatCount)
	for i := range formats {
		formats[i] = int16(binary.BigEndian.Uint16(body[offset : offset+2]))
		offset += 2
	}
	if offset+2 > len(body) {
		s.protocolError("08P01", "invalid Bind parameter count")
		return
	}
	valueCount := int(binary.BigEndian.Uint16(body[offset : offset+2]))
	offset += 2
	if valueCount != len(st.paramOIDs) {
		s.protocolError("08P01", fmt.Sprintf("expected %d parameters, got %d", len(st.paramOIDs), valueCount))
		return
	}
	args := make([]any, valueCount)
	pairs := append([]engine.ValuePair(nil), st.plan.Pairs...)
	for i := 0; i < valueCount; i++ {
		if offset+4 > len(body) {
			s.protocolError("08P01", "invalid Bind parameter value")
			return
		}
		length := int(int32(binary.BigEndian.Uint32(body[offset : offset+4])))
		offset += 4
		if length < 0 {
			args[i] = nil
			continue
		}
		if offset+length > len(body) {
			s.protocolError("08P01", "invalid Bind parameter length")
			return
		}
		raw := body[offset : offset+length]
		offset += length
		format := int16(0)
		if len(formats) == 1 {
			format = formats[0]
		} else if i < len(formats) {
			format = formats[i]
		}
		value, text, err := decodeParameter(st.paramOIDs[i], format, raw)
		if err != nil {
			s.protocolError("22P02", err.Error())
			return
		}
		if binding, bound := st.plan.Bindings[i]; bound {
			encrypted, err := binding.Apply(text)
			if err != nil {
				s.protocolError("22000", err.Error())
				return
			}
			value = encrypted
			text = encrypted
			if binding.Column != nil && binding.Column.Codec != nil && !binding.Like {
				pairs = append(pairs, engine.ValuePair{
					Column: binding.Column, Plain: rawText(raw, format), Cipher: encrypted,
				})
			}
		}
		args[i] = value
		_ = text
	}
	if offset+2 > len(body) {
		s.protocolError("08P01", "invalid Bind result formats")
		return
	}
	resultFormatCount := int(binary.BigEndian.Uint16(body[offset : offset+2]))
	offset += 2
	formatsOut := make([]int16, resultFormatCount)
	for i := 0; i < resultFormatCount; i++ {
		if offset+2 > len(body) {
			s.protocolError("08P01", "invalid Bind result format")
			return
		}
		formatsOut[i] = int16(binary.BigEndian.Uint16(body[offset : offset+2]))
		if formatsOut[i] != 0 && formatsOut[i] != 1 {
			s.protocolError("08P01", "invalid result format code")
			return
		}
		offset += 2
	}
	if resultFormatCount != 0 && resultFormatCount != 1 && resultFormatCount != len(st.fields) {
		s.protocolError("08P01", "result format count does not match column count")
		return
	}
	s.portals[portalName] = &portal{statement: st, args: args, pairs: pairs, formats: formatsOut}
	_ = s.conn.writeMessage('2', nil)
}

func (s *session) describeMessage(body []byte) {
	if len(body) < 2 {
		s.protocolError("08P01", "invalid Describe message")
		return
	}
	target := body[0]
	name := strings.TrimSuffix(string(body[1:]), "\x00")
	var st *statement
	if target == 'S' {
		st = s.prepared[name]
	} else if target == 'P' && s.portals[name] != nil {
		st = s.portals[name].statement
	}
	if st == nil {
		s.protocolError("26000", "statement or portal does not exist")
		return
	}
	if target == 'S' {
		param := make([]byte, 2+len(st.paramOIDs)*4)
		binary.BigEndian.PutUint16(param[:2], uint16(len(st.paramOIDs)))
		for i, oid := range st.paramOIDs {
			binary.BigEndian.PutUint32(param[2+i*4:], oid)
		}
		_ = s.conn.writeMessage('t', param)
	}
	if len(st.fields) == 0 {
		_ = s.conn.writeMessage('n', nil)
	} else {
		var formats []int16
		if target == 'P' {
			formats = s.portals[name].formats
		}
		s.sendRowDescription(st.fields, formats)
	}
}

func (s *session) executeMessage(body []byte) {
	offset := 0
	name, ok := readCString(body, &offset)
	if !ok || offset+4 > len(body) {
		s.protocolError("08P01", "invalid Execute message")
		return
	}
	maxRows := binary.BigEndian.Uint32(body[offset : offset+4])
	portal := s.portals[name]
	if portal == nil {
		s.protocolError("34000", "portal does not exist")
		return
	}
	started := time.Now()
	st := portal.statement
	if len(portal.pairs) != 0 {
		s.rt.RecordEncryption(s.user, s.ip, s.db, st.plan, portal.pairs)
	}
	_, _, err := s.executePlan(st.plan, portal.args, portal.formats, false, started, "E")
	if err == nil && maxRows > 0 {
		// Portals are executed completely in this implementation. Commands that
		// request row paging still receive a valid completion response.
	}
}

func (s *session) closeMessage(body []byte) {
	if len(body) < 2 {
		s.protocolError("08P01", "invalid Close message")
		return
	}
	target := body[0]
	name := strings.TrimSuffix(string(body[1:]), "\x00")
	if target == 'S' {
		if st := s.prepared[name]; st != nil {
			if st.backendName != "" {
				_ = s.back.Deallocate(context.Background(), st.backendName)
			}
			delete(s.prepared, name)
		}
	} else {
		delete(s.portals, name)
	}
	_ = s.conn.writeMessage('3', nil)
}

func (s *session) protocolError(code, message string) {
	s.sendError(code, message, "")
	s.ignoreToSync = true
}

func decodeParameter(oid uint32, format int16, raw []byte) (any, string, error) {
	if format == 0 {
		text := string(raw)
		switch oid {
		case pgtype.Int2OID, pgtype.Int4OID, pgtype.Int8OID:
			value, err := strconv.ParseInt(text, 10, 64)
			return value, text, err
		case pgtype.Float4OID, pgtype.Float8OID:
			value, err := strconv.ParseFloat(text, 64)
			return value, text, err
		case pgtype.BoolOID:
			if lower := strings.ToLower(text); lower == "t" || lower == "true" || lower == "1" {
				return true, text, nil
			}
			return false, text, nil
		case pgtype.ByteaOID:
			if strings.HasPrefix(text, `\x`) {
				value, err := hex.DecodeString(text[2:])
				return value, text, err
			}
		}
		return text, text, nil
	}
	if format != 1 {
		return nil, "", errors.New("unsupported parameter format")
	}
	switch oid {
	case pgtype.Int2OID:
		if len(raw) != 2 {
			return nil, "", errors.New("invalid int2 parameter")
		}
		return int64(int16(binary.BigEndian.Uint16(raw))), strconv.Itoa(int(int16(binary.BigEndian.Uint16(raw)))), nil
	case pgtype.Int4OID:
		if len(raw) != 4 {
			return nil, "", errors.New("invalid int4 parameter")
		}
		value := int64(int32(binary.BigEndian.Uint32(raw)))
		return value, strconv.FormatInt(value, 10), nil
	case pgtype.Int8OID:
		if len(raw) != 8 {
			return nil, "", errors.New("invalid int8 parameter")
		}
		value := int64(binary.BigEndian.Uint64(raw))
		return value, strconv.FormatInt(value, 10), nil
	case pgtype.BoolOID:
		if len(raw) != 1 {
			return nil, "", errors.New("invalid bool parameter")
		}
		return raw[0] != 0, strconv.FormatBool(raw[0] != 0), nil
	case pgtype.ByteaOID:
		return append([]byte(nil), raw...), string(raw), nil
	default:
		text := string(raw)
		return text, text, nil
	}
}

func rawText(raw []byte, format int16) string {
	if format == 0 {
		return string(raw)
	}
	return hex.EncodeToString(raw)
}

func encodeBinaryValue(oid uint32, value []byte) ([]byte, error) {
	switch oid {
	case pgtype.Int2OID:
		number, err := strconv.ParseInt(string(value), 10, 16)
		if err != nil {
			return nil, err
		}
		out := make([]byte, 2)
		binary.BigEndian.PutUint16(out, uint16(int16(number)))
		return out, nil
	case pgtype.Int4OID:
		number, err := strconv.ParseInt(string(value), 10, 32)
		if err != nil {
			return nil, err
		}
		out := make([]byte, 4)
		binary.BigEndian.PutUint32(out, uint32(int32(number)))
		return out, nil
	case pgtype.Int8OID:
		number, err := strconv.ParseInt(string(value), 10, 64)
		if err != nil {
			return nil, err
		}
		out := make([]byte, 8)
		binary.BigEndian.PutUint64(out, uint64(number))
		return out, nil
	case pgtype.Float4OID:
		number, err := strconv.ParseFloat(string(value), 32)
		if err != nil {
			return nil, err
		}
		out := make([]byte, 4)
		binary.BigEndian.PutUint32(out, math.Float32bits(float32(number)))
		return out, nil
	case pgtype.Float8OID:
		number, err := strconv.ParseFloat(string(value), 64)
		if err != nil {
			return nil, err
		}
		out := make([]byte, 8)
		binary.BigEndian.PutUint64(out, math.Float64bits(number))
		return out, nil
	case pgtype.BoolOID:
		if string(value) == "t" || strings.EqualFold(string(value), "true") || string(value) == "1" {
			return []byte{1}, nil
		}
		return []byte{0}, nil
	case pgtype.ByteaOID:
		text := string(value)
		if strings.HasPrefix(text, `\x`) {
			decoded := make([]byte, hex.DecodedLen(len(value)-2))
			if _, err := hex.Decode(decoded, value[2:]); err != nil {
				return nil, err
			}
			return decoded, nil
		}
		return append([]byte(nil), value...), nil
	case pgtype.TextOID, pgtype.VarcharOID, pgtype.NameOID, pgtype.UnknownOID, 0:
		return append([]byte(nil), value...), nil
	default:
		return nil, fmt.Errorf("binary result format is not supported for OID %d", oid)
	}
}

type nativeErrorInfo struct {
	code, message, detail string
}

func nativeError(err error) nativeErrorInfo {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return nativeErrorInfo{code: pgErr.Code, message: pgErr.Message, detail: pgErr.Detail}
	}
	return nativeErrorInfo{code: "XX000", message: err.Error()}
}

func (s *session) recordSQL(original, executed, operation string, err error, started time.Time, affected, rows int64, pairs []engine.ValuePair) {
	if !s.rt.SQLAuditEnabled() {
		return
	}
	success := err == nil
	message := ""
	if err != nil {
		message = err.Error()
	}
	command := "Q"
	if operation == "ENCRYPT" || len(pairs) != 0 {
		command = "E"
	}
	s.rt.RecordSQL(audit.SQLRecord{
		Timestamp: time.Now().UTC(), Username: s.user, ClientIP: s.ip,
		DatabaseName: s.db.Name, Command: command,
		Operation:   classifyOperation(operation, original),
		OriginalSQL: original, ExecutedSQL: executed,
		Success: success, ErrorMessage: message,
		DurationMicros: time.Since(started).Microseconds(),
		AffectedRows:   affected, ResultRows: rows,
	})
}

func classifyOperation(operation, sqlText string) string {
	words := leadingWords(sqlText)
	if len(words) == 0 {
		return "OTHER"
	}
	switch words[0] {
	case "SELECT", "SHOW", "DESCRIBE", "EXPLAIN":
		return "QUERY"
	case "INSERT":
		return "INSERT"
	case "UPDATE":
		return "UPDATE"
	case "DELETE":
		return "DELETE"
	case "CREATE", "ALTER", "DROP", "TRUNCATE", "RENAME":
		return "DDL"
	case "BEGIN", "COMMIT", "ROLLBACK", "SET":
		return "CONTROL"
	default:
		return "OTHER"
	}
}
