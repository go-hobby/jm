package mysql

import (
	"strconv"
	"strings"

	"github.com/go-hobby/jm/internal/engine"
	m "github.com/go-mysql-org/go-mysql/mysql"
)

func (s *session) status(status uint16) {
	s.statusFlags = status
	s.front.UnsetStatus(0xffff)
	s.front.SetStatus(status)
}

func addMoreResultsFlag(packet []byte) []byte {
	if len(packet) == 0 {
		return packet
	}
	if packet[0] == m.EOF_HEADER && len(packet) >= 5 && len(packet) < 9 {
		le.PutUint16(packet[3:5], le.Uint16(packet[3:5])|m.SERVER_MORE_RESULTS_EXISTS)
		return packet
	}
	if packet[0] == m.OK_HEADER && len(packet) >= 7 {
		position := 1
		for i := 0; i < 2; i++ {
			_, _, consumed := m.LengthEncodedInt(packet[position:])
			if consumed <= 0 || position+consumed > len(packet) {
				return packet
			}
			position += consumed
		}
		if position+2 <= len(packet) {
			le.PutUint16(packet[position:position+2], le.Uint16(packet[position:position+2])|m.SERVER_MORE_RESULTS_EXISTS)
		}
	}
	return packet
}

func (s *session) sendLocalOK(moreResults bool) error {
	status := s.statusFlags
	if status == 0 {
		status = m.SERVER_STATUS_AUTOCOMMIT
	}
	if moreResults {
		status |= m.SERVER_MORE_RESULTS_EXISTS
	}
	return s.send([]byte{0x00, 0x00, 0x00, byte(status), byte(status >> 8), 0x00, 0x00})
}
func (s *session) send(data []byte) error {
	if s.frontOut != nil && s.front.Compression == m.MYSQL_COMPRESS_NONE && len(data) < m.MaxPayloadLen {
		length := len(data)
		header := [4]byte{byte(length), byte(length >> 8), byte(length >> 16), s.front.Sequence}
		if _, err := s.frontOut.Write(header[:]); err != nil {
			return err
		}
		if _, err := s.frontOut.Write(data); err != nil {
			return err
		}
		s.front.Sequence++
		return nil
	}
	buf := append(s.frontPacket[:0], 0, 0, 0, 0)
	buf = append(buf, data...)
	s.frontPacket = buf
	return s.front.WritePacket(buf)
}
func (s *session) read() ([]byte, error) {
	d, err := s.back.ReadPacketReuseMem(s.backReadBuf[:0])
	if err != nil {
		return nil, err
	}
	if len(d) == 0 {
		return nil, malformed
	}
	s.backReadBuf = d
	return d, nil
}
func eof(b []byte) bool { return len(b) >= 5 && len(b) < 9 && b[0] == m.EOF_HEADER }

// Once a partial result has been sent, a framing error must close both
// sockets. Returning either connection to a pool would desynchronize it.
func (s *session) forward(body []byte, p *engine.Plan, capturePairs bool, stmt *prepared, forceMore bool) error {
	var pairs *[]engine.ValuePair
	if capturePairs {
		pairs = &s.auditPairs
	}
	s.broken = true
	s.back.ResetSequence()
	packet := append(s.backPacket[:0], 0, 0, 0, 0)
	packet = append(packet, body...)
	s.backPacket = packet
	if err := s.back.WritePacket(packet); err != nil {
		return err
	}
	for {
		first, err := s.read()
		if err != nil {
			return err
		}
		switch first[0] {
		case m.ERR_HEADER:
			s.broken = false
			backendErr := s.back.HandleErrorPacket(first)
			if backendErr != nil {
				s.auditError = backendErr.Error()
			}
			return backendErr
		case m.OK_HEADER:
			r := s.back.HandleOKPacket(first)
			backendMore := r.Status&m.SERVER_MORE_RESULTS_EXISTS != 0
			s.status(r.Status &^ m.SERVER_MORE_RESULTS_EXISTS)
			s.auditAffected += int64(r.AffectedRows)
			if capturePairs {
				s.fillInsertAuditPrimary(p, r.InsertId)
				s.resolveAuditPrimaryKeys(p)
			}
			if p.DDL {
				s.rt.Invalidate(s.db.Name)
			}
			if capturePairs && len(s.auditPairs) != 0 {
				s.rt.RecordEncryption(s.user, s.ip, s.db, p, s.auditPairs)
			}
			if backendMore || forceMore {
				first = addMoreResultsFlag(first)
			}
			if err = s.send(first); err != nil {
				return err
			}
			if backendMore {
				continue
			}
			s.broken = false
			return nil
		case m.LocalInFile_HEADER:
			return malformed
		}
		n, null, _ := m.LengthEncodedInt(first)
		if n > 65535 || n == 0 || null {
			return malformed
		}
		fieldCount := int(n)
		changed := false
		cacheOK := stmt != nil && !p.MultiResult && stmt.fieldsCached && stmt.fieldEpoch == s.rt.Epoch.Load() &&
			len(stmt.fields) == fieldCount && len(stmt.fieldPackets) == fieldCount
		var fields []field
		if cacheOK {
			fields = stmt.fields
			changed = stmt.fieldChanged
		} else {
			fields = make([]field, fieldCount)
		}
		if err = s.send(first); err != nil {
			return err
		}
		if cacheOK {
			for i := 0; i < fieldCount; i++ {
				if _, err = s.read(); err != nil {
					return err
				}
				if err = s.send(stmt.fieldPackets[i]); err != nil {
					return err
				}
			}
		} else {
			packets := make([][]byte, fieldCount)
			for i := range fields {
				data, err := s.read()
				if err != nil {
					return err
				}
				f := new(m.Field)
				if err = f.Parse(data); err != nil {
					return err
				}
				var edit bool
				fields[i], edit = describe(s.db, p, f, i)
				changed = changed || edit
				packets[i] = f.Dump()
				if err = s.send(packets[i]); err != nil {
					return err
				}
			}
			if stmt != nil && !p.MultiResult {
				stmt.fields = fields
				stmt.fieldPackets = packets
				stmt.fieldChanged = changed
				stmt.fieldEpoch = s.rt.Epoch.Load()
				stmt.fieldsCached = true
			}
		}
		end, err := s.read()
		if err != nil {
			return err
		}
		if !eof(end) {
			return malformed
		}
		endStatus := le.Uint16(end[3:])
		if err = s.send(end); err != nil {
			return err
		}
		if stmt != nil && endStatus&m.SERVER_STATUS_CURSOR_EXISTS != 0 {
			s.status(endStatus)
			stmt.cursorActive = true
			s.broken = false
			return nil
		}
		var allowedSchemas map[string]bool
		if p.Info {
			allowedSchemas = map[string]bool{"information_schema": true}
			for name := range s.state.DB {
				if s.grants["*"] || s.grants[name] {
					allowedSchemas[strings.ToLower(name)] = true
				}
			}
		}
		for {
			d, err := s.read()
			if err != nil {
				return err
			}
			if eof(d) || d[0] == m.ERR_HEADER {
				backendMore := false
				if eof(d) {
					status := le.Uint16(d[3:])
					backendMore = status&m.SERVER_MORE_RESULTS_EXISTS != 0
					s.status(status &^ m.SERVER_MORE_RESULTS_EXISTS)
					if capturePairs && len(s.auditPairs) != 0 {
						s.rt.RecordEncryption(s.user, s.ip, s.db, p, s.auditPairs)
					}
					if backendMore || forceMore {
						d = addMoreResultsFlag(d)
					}
				} else {
					s.rt.Failures.Add(1)
					if backendErr := s.back.HandleErrorPacket(d); backendErr != nil {
						s.auditError = backendErr.Error()
					}
				}
				if err = s.send(d); err != nil {
					return err
				}
				if eof(d) && backendMore {
					break
				}
				s.broken = false
				return nil
			}
			if changed {
				if p.Info {
					var keep bool
					d, keep, err = infoRow(d, fields, body[0] == m.COM_STMT_EXECUTE, allowedSchemas, s.rowBuf[:0])
					if err == nil {
						s.rowBuf = d
					}
					if err == nil && !keep {
						continue
					}
				} else {
					d, err = row(d, fields, body[0] == m.COM_STMT_EXECUTE, pairs, s.rowBuf[:0])
					if err == nil {
						s.rowBuf = d
					}
				}
				if err != nil {
					return err
				}
			}
			s.auditRows++
			if err = s.send(d); err != nil {
				return err
			}
		}
	}
}

// Auto-increment values are assigned by the backend and returned in the OK
// packet. Backfill them after a successful INSERT so field-level audit records
// can be grouped by the real primary key even when the client omitted it.
func (s *session) fillInsertAuditPrimary(p *engine.Plan, insertID uint64) {
	if insertID == 0 || p == nil || !p.Insert || p.TableDef == nil || len(p.TableDef.Primary) != 1 || s.db == nil {
		return
	}
	step := s.db.AutoIncrement
	if step == 0 {
		step = 1
	}
	for i := range s.auditPairs {
		pair := &s.auditPairs[i]
		if pair.PrimaryKey != "" || pair.Column == nil || pair.Column.Codec == nil {
			continue
		}
		id := insertID + uint64(pair.Row)*step
		pair.PrimaryKey = engine.EncodePrimaryParts([]string{strconv.FormatUint(id, 10)})
	}
}

// For an UPDATE whose WHERE clause does not uniquely identify the primary key,
// read the affected rows back by the stored ciphertext. Deterministic codecs
// make this lookup possible without changing the client SQL or result.
func (s *session) resolveAuditPrimaryKeys(p *engine.Plan) {
	if p == nil || p.Insert || p.TableDef == nil || len(p.TableDef.Primary) == 0 ||
		s.back == nil || s.db == nil || len(s.auditPairs) == 0 {
		return
	}
	resolved := make([]engine.ValuePair, 0, len(s.auditPairs))
	for _, pair := range s.auditPairs {
		if pair.PrimaryKey != "" || pair.Column == nil || pair.Column.Codec == nil || pair.Cipher == "" {
			resolved = append(resolved, pair)
			continue
		}
		keys, ok := s.lookupAuditPrimaryKeys(p, pair)
		if !ok {
			continue
		}
		for _, key := range keys {
			record := pair
			record.PrimaryKey = key
			resolved = append(resolved, record)
		}
	}
	s.auditPairs = resolved
}

func (s *session) lookupAuditPrimaryKeys(p *engine.Plan, pair engine.ValuePair) ([]string, bool) {
	table := p.PhysicalTable
	if table == "" {
		table = p.Table
	}
	query := strings.Builder{}
	query.WriteString("SELECT ")
	for i, primary := range p.TableDef.Primary {
		if i != 0 {
			query.WriteByte(',')
		}
		query.WriteString(quoteIdentifier(primary))
	}
	query.WriteString(" FROM ")
	if s.db.Source.Schema != "" {
		query.WriteString(quoteIdentifier(s.db.Source.Schema))
		query.WriteByte('.')
	}
	query.WriteString(quoteIdentifier(table))
	query.WriteString(" WHERE ")
	query.WriteString(quoteIdentifier(pair.Column.Physical))
	query.WriteString("=? LIMIT 4097")
	result, err := s.back.Execute(query.String(), pair.Cipher)
	if err != nil {
		return nil, false
	}
	defer result.Close()
	if len(result.Values) > 4096 {
		return nil, false
	}
	keys := make([]string, 0, len(result.Values))
	for row := range result.Values {
		parts := make([]string, len(p.TableDef.Primary))
		complete := true
		for column := range parts {
			value, valueErr := result.GetString(row, column)
			if valueErr != nil {
				complete = false
				break
			}
			parts[column] = strings.Clone(value)
		}
		if complete {
			keys = append(keys, engine.EncodePrimaryParts(parts))
		}
	}
	return keys, true
}

func quoteIdentifier(value string) string {
	return "`" + strings.ReplaceAll(value, "`", "``") + "`"
}
