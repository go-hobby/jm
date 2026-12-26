package mysql

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/engine"
	"github.com/go-mysql-org/go-mysql/client"
	m "github.com/go-mysql-org/go-mysql/mysql"
	"github.com/go-mysql-org/go-mysql/server"
)

type Frontend struct {
	TLS            *tls.Config
	AllowPlaintext bool
	Runtime        *cluster.Runtime
	Drain          time.Duration
}

func (f Frontend) Serve(ctx context.Context, ln net.Listener) error {
	sessions, cancelSessions := context.WithCancel(context.Background())
	defer cancelSessions()
	var serveErr error
	var wg sync.WaitGroup
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() == nil {
				serveErr = err
			}
			break
		}
		if !f.Runtime.Serving() {
			conn.Close()
			continue
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			clientProcess := identifyClientProcess(conn)
			stopConn := context.AfterFunc(sessions, func() { conn.Close() })
			defer stopConn()
			defer conn.Close()
			f.Runtime.Active.Add(1)
			defer f.Runtime.Active.Add(-1)
			defer func() {
				if recover() != nil {
					log.Print("closed invalid MySQL session")
				}
			}()

			sess := &session{
				rt: f.Runtime, state: f.Runtime.Current.Load(), ctx: sessions,
				stmts: map[uint32]*prepared{}, clientProcess: clientProcess,
			}
			defer sess.release(false)
			sess.run(conn, f.TLS, f.AllowPlaintext)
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

type buffered struct {
	net.Conn
	out *bufio.Writer
}

func (b *buffered) Write(p []byte) (int, error) { return b.out.Write(p) }

type session struct {
	server.EmptyHandler
	requireTLS                  bool
	columns                     map[string][]string
	columnEpoch                 uint64
	stopBack                    func() bool
	ctx                         context.Context
	rt                          *cluster.Runtime
	state                       *cluster.State
	front                       *server.Conn
	back                        *client.Conn
	db                          *config.Database
	ip, user, password, pending string
	grants                      map[string]bool
	stmts                       map[uint32]*prepared
	next                        uint32
	broken                      bool
	infoSchema                  bool
	auditActive                 bool
	auditCommand                string
	auditOriginal               string
	auditExecuted               string
	auditError                  string
	auditAffected               int64
	auditRows                   int64
	auditPairs                  []engine.ValuePair
	clientProcess               clientProcessInfo
	transactionID               string
	transactionSeq              int
}

func (s *session) UseDB(db string) error { s.pending = db; return nil }
func (s *session) GetCredential(user string) (server.Credential, bool, error) {
	s.user = user
	s.password, s.grants = s.state.Account(user, s.ip)
	return server.Credential{Passwords: []string{s.password}, AuthPluginName: m.AUTH_NATIVE_PASSWORD}, s.password != "", nil
}
func (s *session) OnAuthSuccess(c *server.Conn) error {
	if _, ok := c.Conn.Conn.(*tls.Conn); s.requireTLS && !ok {
		return m.NewError(m.ER_ACCESS_DENIED_ERROR, "TLS required")
	}
	s.front = c
	c.SetStatus(m.SERVER_STATUS_AUTOCOMMIT)
	names := s.names()
	if len(names) == 0 {
		return m.NewError(m.ER_ACCESS_DENIED_ERROR, "no authorized database")
	}
	if s.pending == "" {
		s.pending = names[0]
	}
	return s.use(s.pending)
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
		if !s.stopBack() {
			reuse = false
		}
		s.state.Pools[s.db.Name].Release(s.back, reuse && !s.broken && s.ctx.Err() == nil)
		s.back = nil
	}
	clear(s.stmts)
	clear(s.columns)
}
func (s *session) use(name string) error {
	if strings.EqualFold(name, "information_schema") {
		if !s.grants["information_schema"] && !s.grants["*"] {
			return m.NewError(m.ER_DBACCESS_DENIED_ERROR, "database access denied")
		}
		if s.front.IsInTransaction() || !s.front.IsAutoCommit() {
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
	if s.front.IsInTransaction() || !s.front.IsAutoCommit() {
		return errors.New("cannot switch database in a transaction")
	}
	s.release(true)
	s.db = db
	s.infoSchema = false
	return nil
}
func (s *session) refresh() error {
	next := s.rt.Current.Load()
	if next == s.state {
		return nil
	}
	pw, grants := next.Account(s.user, s.ip)
	db := next.DB[s.db.Name]
	if pw != s.password || db == nil || (!grants["*"] && !grants[s.db.Name]) || s.front.IsInTransaction() || !s.front.IsAutoCommit() {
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
	if s.back != nil {
		return nil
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

// configureDDLLockTimeout prevents schema changes from waiting indefinitely
// behind long-lived application transactions and stalling client reads.
func (s *session) configureDDLLockTimeout() error {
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

func (s *session) run(conn net.Conn, cfg *tls.Config, allowPlaintext bool) {
	s.requireTLS = cfg != nil && !allowPlaintext
	s.ip, _, _ = net.SplitHostPort(conn.RemoteAddr().String())
	props := s.state.Global.Props
	version := props["proxy-server-version"]
	if version == "" {
		version = "8.0.33"
	}
	if suffix := props["proxy-server-version-suffix"]; suffix != "" {
		version += "-" + suffix
	}
	proto := server.NewServer(version, 45, m.AUTH_NATIVE_PASSWORD, nil, cfg)
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	front, err := proto.NewCustomizedConn(conn, s, s)
	if err != nil {
		return
	}
	conn.SetDeadline(time.Time{})
	wire := front.Conn.Conn
	b := &buffered{wire, bufio.NewWriterSize(wire, 64<<10)}
	front.Conn.Conn = b
	for {
		front.ResetSequence()
		data, err := front.ReadPacket()
		if err != nil || len(data) == 0 || data[0] == m.COM_QUIT {
			s.release(true)
			return
		}
		conn.SetWriteDeadline(time.Now().Add(2 * time.Minute))
		if err = s.refresh(); err != nil {
			front.WriteValue(err)
			b.out.Flush()
			return
		}
		started := time.Now()
		s.auditActive = false
		s.auditCommand, s.auditOriginal, s.auditExecuted = "", "", ""
		s.auditError, s.auditAffected, s.auditRows = "", 0, 0
		s.auditPairs = nil
		boundary := transactionNone
		if data[0] == m.COM_QUERY {
			boundary = classifyTransactionControl(string(data[1:]))
			if boundary == transactionBegin {
				s.transactionID = nextAuditTransactionID()
				s.transactionSeq = 0
			}
		}
		err = s.handle(data)
		if data[0] == m.COM_QUERY || data[0] == m.COM_STMT_EXECUTE {
			s.rt.Observe(time.Since(started))
		}
		if s.auditActive {
			recordTransactionID := ""
			recordTransactionSeq := 0
			if s.transactionID == "" && boundary != transactionEnd && s.front.IsInTransaction() {
				s.transactionID = nextAuditTransactionID()
				s.transactionSeq = 1
			} else if s.transactionID != "" {
				s.transactionSeq++
			}
			if s.transactionID != "" {
				recordTransactionID = s.transactionID
				recordTransactionSeq = s.transactionSeq
			}
			errorMessage := s.auditError
			if err != nil && errorMessage == "" {
				errorMessage = err.Error()
			}
			success := err == nil && s.auditError == ""
			databaseName := ""
			if s.db != nil {
				databaseName = s.db.Name
			}
			s.rt.RecordSQL(audit.SQLRecord{
				Timestamp: time.Now().UTC(), Username: s.user, ClientIP: s.ip,
				TransactionID: recordTransactionID, TransactionSeq: recordTransactionSeq,
				DatabaseName: databaseName, Command: s.auditCommand,
				Operation:   classifyAuditOperation(s.auditCommand, s.auditOriginal),
				Technical:   isTechnicalAuditStatement(s.auditCommand, s.auditOriginal),
				OriginalSQL: s.auditOriginal, ExecutedSQL: s.auditExecuted,
				Success: success, ErrorMessage: errorMessage,
				DurationMicros: time.Since(started).Microseconds(),
				AffectedRows:   s.auditAffected, ResultRows: s.auditRows,
				ProcessPID: s.clientProcess.PID, ProcessName: s.clientProcess.Name,
				ProcessExe: s.clientProcess.Exe, ProcessCommand: s.clientProcess.Command,
			})
			if boundary == transactionEnd && err == nil || s.transactionID != "" && !s.front.IsInTransaction() {
				s.transactionID = ""
				s.transactionSeq = 0
			}
		}
		if err != nil {
			s.rt.Failures.Add(1)
			if s.broken || data[0] == m.COM_STMT_SEND_LONG_DATA || data[0] == m.COM_STMT_CLOSE {
				return
			}
			if front.WriteValue(err) != nil {
				return
			}
		}
		if b.out.Flush() != nil {
			return
		}
	}
}

// Metadata is session-local so temporary tables never share column order.
// SELECT * excludes invisible columns, matching MySQL positional inserts.
func (s *session) tableColumns(table string) ([]string, error) {
	if err := s.connect(); err != nil {
		return nil, err
	}
	if epoch := s.rt.Epoch.Load(); s.columns == nil || s.columnEpoch != epoch {
		s.columns = make(map[string][]string)
		s.columnEpoch = epoch
	}
	if names := s.columns[table]; names != nil {
		return names, nil
	}
	q := "SELECT * FROM `" + strings.ReplaceAll(table, "`", "``") + "` LIMIT 0"
	result, err := s.back.Execute(q)
	if err != nil {
		return nil, s.backendError(err)
	}
	defer result.Close()
	names := make([]string, len(result.Fields))
	for i, f := range result.Fields {
		names[i] = string(f.Name)
	}
	s.columns[table] = names
	return names, nil
}

func (s *session) handle(data []byte) error {
	cmd := data[0]
	switch cmd {
	case m.COM_PING:
		return s.front.WriteValue(nil)
	case m.COM_RESET_CONNECTION:
		s.release(true)
		s.status(m.SERVER_STATUS_AUTOCOMMIT)
		return s.front.WriteValue(nil)
	case m.COM_INIT_DB:
		if err := s.use(string(data[1:])); err != nil {
			return err
		}
		return s.front.WriteValue(nil)
	case m.COM_FIELD_LIST:
		table, wild, _ := strings.Cut(string(data[1:]), "\x00")
		if strings.ContainsAny(table, ".\x00") {
			return malformed
		}
		if err := s.connect(); err != nil {
			return err
		}
		fields, err := s.back.FieldList(table, wild)
		if err != nil {
			return s.backendError(err)
		}
		for i, f := range fields {
			describe(s.db, &engine.Plan{}, f, i)
		}
		return s.front.WriteValue(fields)
	case m.COM_QUERY, m.COM_STMT_PREPARE:
		q := string(data[1:])
		s.auditActive = true
		s.auditOriginal = q
		s.auditExecuted = q
		s.auditCommand = "COM_QUERY"
		if cmd == m.COM_STMT_PREPARE {
			s.auditCommand = "COM_STMT_PREPARE"
		}
		p, err := engine.PlanSQL(s.db, q, s.tableColumns)
		if err != nil {
			return err
		}
		s.auditExecuted = p.SQL
		s.auditPairs = append(s.auditPairs, p.Pairs...)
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
				return s.front.WriteValue(nil)
			}
			var rows [][]any
			for _, name := range s.names() {
				rows = append(rows, []any{name})
			}
			rs, err := m.BuildSimpleTextResultset([]string{"Database"}, rows)
			if err != nil {
				return err
			}
			return s.front.WriteValue(m.NewResult(rs))
		}
		if p.Noop {
			return s.front.WriteValue(nil)
		}
		if err = s.connect(); err != nil {
			return err
		}
		if p.DDL {
			if err = s.configureDDLLockTimeout(); err != nil {
				return err
			}
		}
		if cmd == m.COM_STMT_PREPARE {
			return s.prepare(p)
		}
		if p.Params != 0 {
			return malformed
		}
		return s.forward(append([]byte{cmd}, p.SQL...), p, p.Counts)
	case m.COM_STMT_CLOSE, m.COM_STMT_RESET, m.COM_STMT_SEND_LONG_DATA, m.COM_STMT_EXECUTE:
		if len(data) < 5 {
			return malformed
		}
		id := le.Uint32(data[1:])
		st := s.stmts[id]
		if st == nil {
			if cmd == m.COM_STMT_CLOSE {
				return nil
			}
			return m.NewError(m.ER_UNKNOWN_STMT_HANDLER, "prepare statement again")
		}
		switch cmd {
		case m.COM_STMT_CLOSE:
			delete(s.stmts, id)
			return s.backendError(st.stmt.Close())
		case m.COM_STMT_RESET:
			st.reset()
			return s.front.WriteValue(nil)
		case m.COM_STMT_SEND_LONG_DATA:
			if len(data) < 7 {
				return malformed
			}
			idx := int(le.Uint16(data[5:]))
			st.size += len(data) - 7
			if idx >= st.plan.Params || st.size > 64<<20 {
				return malformed
			}
			if st.long == nil {
				st.long = map[int][]byte{}
			}
			st.long[idx] = append(st.long[idx], data[7:]...)
			return nil
		}
		if epoch := s.rt.Epoch.Load(); epoch != st.epoch {
			replacement, err := s.back.Prepare(st.plan.SQL)
			if err != nil {
				return s.backendError(err)
			}
			if replacement.Params != st.plan.Params {
				replacement.Close()
				return malformed
			}
			st.stmt.Close()
			st.stmt = replacement
			st.epoch = epoch
		} else {
			s.rt.Hits.Add(1)
		}
		s.auditActive = true
		s.auditCommand = "COM_STMT_EXECUTE"
		s.auditOriginal = st.plan.Original
		s.auditExecuted = st.plan.SQL
		body, counts, executedSQL, pairs, err := st.execute(data)
		if err != nil {
			return err
		}
		s.auditExecuted = executedSQL
		s.auditPairs = append(s.auditPairs, pairs...)
		return s.forward(body, st.plan, counts)
	default:
		return m.NewError(m.ER_UNKNOWN_COM_ERROR, "unsupported command")
	}
}
func (s *session) backendError(err error) error {
	if err == nil {
		return nil
	}
	var sqlerr *m.MyError
	if errors.As(err, &sqlerr) {
		return sqlerr
	}
	s.broken = true
	return err
}
func (s *session) prepare(p *engine.Plan) error {
	if len(s.stmts) >= 1024 {
		return errors.New("too many prepared statements")
	}
	epoch := s.rt.Epoch.Load()
	st, err := s.back.Prepare(p.SQL)
	if err != nil {
		return s.backendError(err)
	}
	if st.Params != p.Params {
		st.Close()
		return malformed
	}
	s.next++
	out := &server.Stmt{PreparedStmt: st.PreparedStmt}
	out.ID = s.next
	for i, data := range out.RawColumnFields {
		f := new(m.Field)
		if err := f.Parse(data); err != nil {
			st.Close()
			return err
		}
		describe(s.db, p, f, i)
		out.RawColumnFields[i] = f.Dump()
	}
	s.stmts[s.next] = &prepared{stmt: st, plan: p, epoch: epoch}
	return s.front.WriteValue(out)
}
