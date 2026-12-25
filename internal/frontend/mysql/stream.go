package mysql

import (
	"strings"

	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/engine"
	m "github.com/go-mysql-org/go-mysql/mysql"
)

func (s *session) status(status uint16) {
	s.front.UnsetStatus(0xffff)
	s.front.SetStatus(status)
}
func (s *session) send(data []byte) error {
	return s.front.WritePacket(append(make([]byte, 4, len(data)+4), data...))
}
func (s *session) read() ([]byte, error) {
	d, err := s.back.ReadPacket()
	if err == nil && len(d) == 0 {
		return nil, malformed
	}
	return d, err
}
func eof(b []byte) bool { return len(b) >= 5 && len(b) < 9 && b[0] == m.EOF_HEADER }

// Once a partial result has been sent, a framing error must close both
// sockets. Returning either connection to a pool would desynchronize it.
func (s *session) forward(body []byte, p *engine.Plan, counts map[*config.Column]int) error {
	s.broken = true
	s.back.ResetSequence()
	if err := s.back.WritePacket(append(make([]byte, 4, len(body)+4), body...)); err != nil {
		return err
	}
	first, err := s.read()
	if err != nil {
		return err
	}
	switch first[0] {
	case m.ERR_HEADER:
		s.broken = false
		err := s.back.HandleErrorPacket(first)
		s.auditError = err.Error()
		return err
	case m.OK_HEADER:
		r := s.back.HandleOKPacket(first)
		s.status(r.Status)
		s.auditAffected = int64(r.AffectedRows)
		if p.DDL {
			s.rt.Invalidate(s.db.Name)
		}
		s.rt.RecordEncryption(s.user, s.ip, s.db, p, counts, s.auditPairs)
		if err = s.send(first); err != nil {
			return err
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
	fields := make([]field, n)
	changed := false
	if err = s.send(first); err != nil {
		return err
	}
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
		if err = s.send(f.Dump()); err != nil {
			return err
		}
	}
	end, err := s.read()
	if err != nil {
		return err
	}
	if !eof(end) {
		return malformed
	}
	if err = s.send(end); err != nil {
		return err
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
			if eof(d) {
				s.status(le.Uint16(d[3:]))
				s.rt.RecordEncryption(s.user, s.ip, s.db, p, counts, s.auditPairs)
			} else {
				s.rt.Failures.Add(1)
				if backendErr := s.back.HandleErrorPacket(d); backendErr != nil {
					s.auditError = backendErr.Error()
				}
			}
			if err = s.send(d); err != nil {
				return err
			}
			s.broken = false
			return nil
		}
		if changed {
			if p.Info {
				var keep bool
				d, keep, err = infoRow(d, fields, body[0] == m.COM_STMT_EXECUTE, allowedSchemas)
				if err == nil && !keep {
					continue
				}
			} else {
				d, err = row(d, fields, body[0] == m.COM_STMT_EXECUTE, counts, &s.auditPairs)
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
