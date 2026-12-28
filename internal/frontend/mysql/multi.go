package mysql

import (
	"errors"
	"strings"

	"github.com/go-hobby/jm/internal/engine"
	m "github.com/go-mysql-org/go-mysql/mysql"
)

// splitSQLStatements splits a COM_QUERY payload on semicolons that are outside
// quoted literals and comments. Stored-program bodies and custom DELIMITER
// directives are outside this scope and are rejected by the planner instead of
// being silently mis-split here.
func splitSQLStatements(query string) ([]string, error) {
	var statements []string
	start := 0
	var quote byte
	lineComment := false
	blockComment := false
	for index := 0; index < len(query); index++ {
		ch := query[index]
		if lineComment {
			if ch == '\n' {
				lineComment = false
			}
			continue
		}
		if blockComment {
			if ch == '*' && index+1 < len(query) && query[index+1] == '/' {
				blockComment = false
				index++
			}
			continue
		}
		if quote != 0 {
			if ch == '\\' {
				index++
				continue
			}
			if ch == quote {
				if index+1 < len(query) && query[index+1] == quote {
					index++
					continue
				}
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
		case '#':
			lineComment = true
		case '-':
			if index+1 < len(query) && query[index+1] == '-' {
				next := index + 2
				if next == len(query) || query[next] == ' ' || query[next] == '\t' || query[next] == '\r' || query[next] == '\n' {
					lineComment = true
					index++
				}
			}
		case '/':
			if index+1 < len(query) && query[index+1] == '*' {
				blockComment = true
				index++
			}
		case ';':
			if statement := strings.TrimSpace(query[start:index]); statement != "" {
				statements = append(statements, statement)
			}
			start = index + 1
		}
	}
	if quote != 0 || blockComment {
		return nil, errors.New("unterminated SQL literal or comment")
	}
	if statement := strings.TrimSpace(query[start:]); statement != "" {
		statements = append(statements, statement)
	}
	if len(statements) > 256 {
		return nil, errors.New("too many statements in one query")
	}
	return statements, nil
}

func (s *session) handleMultiQuery(statements []string) error {
	executed := make([]string, 0, len(statements))
	for index, statement := range statements {
		plan, err := engine.PlanSQL(s.db, statement, s.tableColumns)
		if err != nil {
			executed = append(executed, statement)
			s.auditExecuted = strings.Join(executed, "; ")
			return err
		}
		executed = append(executed, plan.SQL)
		s.auditExecuted = strings.Join(executed, "; ")
		if err := s.executeQueryPlan(plan, m.COM_QUERY, index < len(statements)-1); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) executeQueryPlan(p *engine.Plan, cmd byte, forceMore bool) error {
	if p.Info && !s.grants["information_schema"] && !s.grants["*"] {
		return errors.New("information_schema access denied")
	}
	if p.Use != "" || p.ShowDB {
		if cmd != m.COM_QUERY {
			return errors.New("cannot prepare this statement")
		}
		if p.Use != "" {
			if err := s.use(p.Use); err != nil {
				return err
			}
			return s.sendLocalOK(forceMore)
		}
		return s.sendLocalDatabases(forceMore)
	}
	if p.Noop {
		return s.sendLocalOK(forceMore)
	}
	if s.db.Source.Type == "postgres" {
		return s.executePostgresQueryPlan(p, cmd, forceMore)
	}
	if err := s.connect(); err != nil {
		return err
	}
	if p.DDL {
		if err := s.configureDDLLockTimeout(); err != nil {
			return err
		}
	}
	if p.XA {
		if cmd != m.COM_QUERY {
			return errors.New("XA statements cannot be prepared")
		}
		err := s.forward(append([]byte{cmd}, p.SQL...), p, false, nil, forceMore)
		if err == nil {
			words := leadingSQLWords(p.SQL, 2)
			if len(words) >= 2 {
				switch words[1] {
				case "START", "BEGIN":
					s.xaActive = true
				case "COMMIT", "ROLLBACK":
					s.xaActive = false
				}
			}
		}
		return err
	}
	if cmd == m.COM_STMT_PREPARE {
		return s.prepare(p)
	}
	if p.Params != 0 {
		return malformed
	}
	needPairs := s.rt.EncryptionAuditEnabled() && p.Operation == "ENCRYPT" && !p.SkipEncrypt
	if needPairs {
		s.auditPairs = append(s.auditPairs, p.Pairs...)
	}
	return s.forward(append([]byte{cmd}, p.SQL...), p, needPairs, nil, forceMore)
}

func (s *session) sendLocalDatabases(moreResults bool) error {
	var rows [][]any
	for _, name := range s.names() {
		rows = append(rows, []any{name})
	}
	rs, err := m.BuildSimpleTextResultset([]string{"Database"}, rows)
	if err != nil {
		return err
	}
	if !moreResults {
		return s.front.WriteValue(m.NewResult(rs))
	}
	base := s.statusFlags
	if base == 0 {
		base = m.SERVER_STATUS_AUTOCOMMIT
	}
	s.front.UnsetStatus(0xffff)
	s.front.SetStatus(base | m.SERVER_MORE_RESULTS_EXISTS)
	err = s.front.WriteValue(m.NewResult(rs))
	s.front.UnsetStatus(0xffff)
	s.front.SetStatus(base)
	return err
}
