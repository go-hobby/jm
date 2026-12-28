package mysql

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"sort"
	"strings"

	m "github.com/go-mysql-org/go-mysql/mysql"
	"github.com/go-mysql-org/go-mysql/server"
)

func (s *session) UseDB(db string) error { s.pending = db; return nil }

func (s *session) GetCredential(user string) (server.Credential, bool, error) {
	s.user = user
	s.password, s.grants = s.state.Account(user, s.ip)
	authMethod := s.authMethod
	if authMethod == "" {
		authMethod = m.AUTH_NATIVE_PASSWORD
	}
	return server.Credential{Passwords: []string{s.password}, AuthPluginName: authMethod}, s.password != "", nil
}

func (s *session) OnAuthSuccess(c *server.Conn) error {
	if _, ok := c.Conn.Conn.(*tls.Conn); s.requireTLS && !ok {
		return m.NewError(m.ER_ACCESS_DENIED_ERROR, "TLS required")
	}
	if err := s.validateLicense(); err != nil {
		s.rt.LicenseRejected.Add(1)
		return licenseAccessDenied(err)
	}
	s.front = c
	c.SetStatus(m.SERVER_STATUS_AUTOCOMMIT)
	s.statusFlags = m.SERVER_STATUS_AUTOCOMMIT
	names := s.names()
	if len(names) == 0 {
		return m.NewError(m.ER_ACCESS_DENIED_ERROR, "no authorized database")
	}
	if s.pending == "" {
		s.pending = names[0]
	}
	return s.use(s.pending)
}

func (s *session) validateLicense() error {
	if s.licenseCheck == nil {
		return errors.New("license guard is not configured")
	}
	return s.licenseCheck()
}

func licenseAccessDenied(err error) error {
	return m.NewError(m.ER_ACCESS_DENIED_ERROR, "license invalid: "+err.Error())
}

func (s *session) OnAuthFailure(*server.Conn, error) {}

func (s *session) names() []string {
	var names []string
	for name := range s.state.DB {
		if s.grants["*"] || s.grants[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func (s *session) release(reuse bool) {
	if s.back != nil {
		if s.xaActive {
			reuse = false
			s.xaActive = false
		}
		if reuse {
			for _, st := range s.stmts {
				if st.cursorActive {
					reuse = false
					break
				}
			}
		}
		if !s.stopBack() {
			reuse = false
		}
		s.state.Pools[s.db.Name].Release(s.back, reuse && !s.broken && s.ctx.Err() == nil)
		s.back = nil
	}
	if s.pg != nil {
		if s.xaActive {
			reuse = false
			s.xaActive = false
		}
		if s.stopBack != nil {
			s.stopBack()
			s.stopBack = nil
		}
		s.state.Pools[s.db.Name].ReleasePostgres(s.pg, reuse && !s.broken && s.ctx.Err() == nil)
		s.pg = nil
	}
	s.pgOrigins = nil
	clear(s.stmts)
	clear(s.columns)
}

func (s *session) use(name string) error {
	if strings.EqualFold(name, "information_schema") {
		if !s.grants["information_schema"] && !s.grants["*"] {
			return m.NewError(m.ER_DBACCESS_DENIED_ERROR, "database access denied")
		}
		if s.xaActive || s.front.IsInTransaction() || !s.front.IsAutoCommit() {
			return errors.New("cannot switch database in a transaction")
		}
		if !s.infoSchema {
			s.release(true)
			s.infoSchema = true
		}
		return nil
	}
	db := s.state.DB[name]
	if db == nil || (!s.grants[name] && !s.grants["*"]) {
		return m.NewError(m.ER_DBACCESS_DENIED_ERROR, "database access denied")
	}
	if s.db == db && !s.infoSchema {
		return nil
	}
	if s.xaActive || s.front.IsInTransaction() || !s.front.IsAutoCommit() {
		return errors.New("cannot switch database in a transaction")
	}
	s.release(true)
	s.db = db
	s.infoSchema = false
	return nil
}

func (s *session) refresh() error {
	if err := s.validateLicense(); err != nil {
		s.rt.LicenseRejected.Add(1)
		return licenseAccessDenied(err)
	}
	next := s.rt.Current.Load()
	if next == s.state {
		return nil
	}
	pw, grants := next.Account(s.user, s.ip)
	db := next.DB[s.db.Name]
	if pw != s.password || db == nil || (!grants["*"] && !grants[s.db.Name]) || s.xaActive || s.front.IsInTransaction() || !s.front.IsAutoCommit() {
		return errors.New("configuration changed, reconnect")
	}
	if s.infoSchema && !grants["information_schema"] && !grants["*"] {
		return errors.New("information_schema permission changed, reconnect")
	}
	s.release(false)
	s.state = next
	s.db = db
	s.grants = grants
	return nil
}

func (s *session) connect() error {
	if s.back != nil || s.pg != nil {
		return nil
	}
	if s.db.Source.Type == "postgres" {
		return s.connectPostgres()
	}
	c, err := s.state.Pools[s.db.Name].Acquire(s.ctx)
	if err != nil {
		return m.NewError(m.ER_CON_COUNT_ERROR, "backend unavailable")
	}
	targetSchema := s.db.Source.Schema
	if s.infoSchema {
		targetSchema = "information_schema"
	}
	if err := c.UseDB(targetSchema); err != nil {
		s.state.Pools[s.db.Name].Release(c, false)
		return s.backendError(err)
	}
	s.back = c
	socket := c.Conn.Conn
	s.stopBack = context.AfterFunc(s.ctx, func() { socket.Close() })
	return nil
}

func (s *session) connectPostgres() error {
	c, err := s.state.Pools[s.db.Name].AcquirePostgres(s.ctx)
	if err != nil {
		return m.NewError(m.ER_CON_COUNT_ERROR, "backend unavailable")
	}
	targetSchema := s.db.Source.Schema
	if s.infoSchema {
		targetSchema = "information_schema"
	}
	if err := c.UseSchema(s.ctx, targetSchema); err != nil {
		s.state.Pools[s.db.Name].ReleasePostgres(c, false)
		return s.backendError(err)
	}
	s.pg = c
	s.pgOrigins = nil
	if socket := c.PgConn().Conn(); socket != nil {
		s.stopBack = context.AfterFunc(s.ctx, func() { _ = socket.Close() })
	}
	return nil
}

// configureDDLLockTimeout prevents schema changes from waiting indefinitely
// behind long-lived application transactions and stalling client reads.
func (s *session) configureDDLLockTimeout() error {
	if s.db.Source.Type == "postgres" {
		_, err := s.pg.Exec(s.ctx, fmt.Sprintf("SET lock_timeout = '%ds'", ddlLockWaitTimeoutSeconds()))
		if err != nil {
			s.broken = true
			return s.backendError(err)
		}
		return nil
	}
	result, err := s.back.Execute(fmt.Sprintf("SET SESSION lock_wait_timeout = %d", ddlLockWaitTimeoutSeconds()))
	if err != nil {
		s.broken = true
		return s.backendError(err)
	}
	if result != nil {
		result.Close()
	}
	return nil
}
