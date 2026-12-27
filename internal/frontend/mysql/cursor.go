package mysql

import (
	"errors"

	m "github.com/go-mysql-org/go-mysql/mysql"
)

// resetBackendCursor closes an open server-side cursor on the backend
// connection without sending a packet to the frontend client.
func (s *session) resetBackendCursor(st *prepared) error {
	if st == nil || st.stmt == nil || !st.cursorActive {
		return nil
	}
	s.broken = true
	s.back.ResetSequence()
	id := st.stmt.ID
	packet := append(s.backPacket[:0], 0, 0, 0, 0, m.COM_STMT_RESET,
		byte(id), byte(id>>8), byte(id>>16), byte(id>>24))
	s.backPacket = packet
	if err := s.back.WritePacket(packet); err != nil {
		return err
	}
	response, err := s.read()
	if err != nil {
		return err
	}
	switch response[0] {
	case m.ERR_HEADER:
		s.broken = false
		return s.back.HandleErrorPacket(response)
	case m.OK_HEADER:
		result := s.back.HandleOKPacket(response)
		s.status(result.Status)
		st.cursorActive = false
		st.reset()
		s.broken = false
		return nil
	default:
		return malformed
	}
}

// fetchCursor forwards COM_STMT_FETCH and streams decrypted/masked binary rows.
func (s *session) fetchCursor(st *prepared, rowCount uint32) error {
	if st == nil || st.stmt == nil {
		return malformed
	}
	if !st.fieldsCached || len(st.fields) == 0 {
		return errors.New("cursor metadata unavailable")
	}
	s.broken = true
	s.back.ResetSequence()
	id := st.stmt.ID
	packet := append(s.backPacket[:0], 0, 0, 0, 0, m.COM_STMT_FETCH,
		byte(id), byte(id>>8), byte(id>>16), byte(id>>24),
		byte(rowCount), byte(rowCount>>8), byte(rowCount>>16), byte(rowCount>>24))
	s.backPacket = packet
	if err := s.back.WritePacket(packet); err != nil {
		return err
	}
	for {
		data, err := s.read()
		if err != nil {
			return err
		}
		if data[0] == m.ERR_HEADER {
			s.broken = false
			return s.back.HandleErrorPacket(data)
		}
		if eof(data) {
			s.status(le.Uint16(data[3:]))
			if err := s.send(data); err != nil {
				return err
			}
			s.broken = false
			return nil
		}
		decoded, err := row(data, st.fields, true, nil, s.rowBuf[:0])
		if err != nil {
			return err
		}
		s.rowBuf = decoded
		if err := s.send(decoded); err != nil {
			return err
		}
	}
}
