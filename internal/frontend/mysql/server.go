package mysql

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/backend"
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
	LicenseCheck   func() error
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
				licenseCheck: f.LicenseCheck,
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
	pg                          *backend.PostgresConn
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
	licenseCheck                func() error
	transactionID               string
	transactionSeq              int
	xaActive                    bool
	authMethod                  string
	statusFlags                 uint16
	frontPacket                 []byte
	backPacket                  []byte
	rowBuf                      []byte
	backReadBuf                 []byte
	frontOut                    *bufio.Writer
	pgOrigins                   map[uint64]pgColumnOrigin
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
	s.authMethod = frontendAuthPlugin()
	rsaKey := frontendRSAPrivateKey(cfg)
	if s.authMethod == m.AUTH_CACHING_SHA2_PASSWORD && rsaKey == nil {
		log.Print("caching_sha2_password requires an RSA key; falling back to mysql_native_password")
		s.authMethod = m.AUTH_NATIVE_PASSWORD
	}
	proto := server.NewServer(version, 45, s.authMethod, rsaKey, cfg)
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	front, err := proto.NewCustomizedConn(conn, s, s)
	if err != nil {
		return
	}
	conn.SetDeadline(time.Time{})
	wire := front.Conn.Conn
	b := &buffered{wire, bufio.NewWriterSize(wire, 64<<10)}
	front.Conn.Conn = b
	s.frontOut = b.out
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
		if s.rt.SQLAuditEnabled() && data[0] == m.COM_QUERY {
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
			if (boundary == transactionEnd && err == nil) || (s.transactionID != "" && !s.front.IsInTransaction() && !s.xaActive) {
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

var frontendGeneratedRSAKey struct {
	once sync.Once
	key  *rsa.PrivateKey
}

func frontendAuthPlugin() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("JM_FRONTEND_AUTH_PLUGIN"))) {
	case "caching_sha2", "caching_sha2_password":
		return m.AUTH_CACHING_SHA2_PASSWORD
	default:
		return m.AUTH_NATIVE_PASSWORD
	}
}

func frontendRSAPrivateKey(cfg *tls.Config) *rsa.PrivateKey {
	if cfg != nil && len(cfg.Certificates) > 0 {
		if key, ok := cfg.Certificates[0].PrivateKey.(*rsa.PrivateKey); ok {
			return key
		}
	}
	frontendGeneratedRSAKey.once.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err == nil {
			frontendGeneratedRSAKey.key = key
		}
	})
	return frontendGeneratedRSAKey.key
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
	if s.db.Source.Type == "postgres" {
		rows, err := s.pg.QueryRows(s.ctx, `
			SELECT column_name
			FROM information_schema.columns
			WHERE table_schema = $1 AND table_name = $2
			ORDER BY ordinal_position`, s.db.Source.Schema, table)
		if err != nil {
			return nil, s.backendError(err)
		}
		defer rows.Close()
		var names []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, s.backendError(err)
			}
			names = append(names, name)
		}
		if err := rows.Err(); err != nil {
			return nil, s.backendError(err)
		}
		s.columns[table] = names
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
		s.xaActive = false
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
		if s.db.Source.Type == "postgres" {
			return s.postgresFieldList(table, wild)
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
		needSQLAudit := s.rt.SQLAuditEnabled()
		s.auditActive = needSQLAudit
		s.auditOriginal = q
		s.auditExecuted = q
		s.auditCommand = "COM_QUERY"
		if cmd == m.COM_STMT_PREPARE {
			s.auditCommand = "COM_STMT_PREPARE"
		} else {
			statements, err := splitSQLStatements(q)
			if err != nil {
				return err
			}
			if len(statements) == 0 {
				return m.NewError(m.ER_EMPTY_QUERY, "Query was empty")
			}
			if len(statements) > 1 {
				return s.handleMultiQuery(statements)
			}
		}
		p, err := engine.PlanSQL(s.db, q, s.tableColumns)
		if err != nil {
			return err
		}
		s.auditExecuted = p.SQL
		return s.executeQueryPlan(p, cmd, false)
	case m.COM_STMT_FETCH:
		if len(data) < 9 {
			return malformed
		}
		id := le.Uint32(data[1:5])
		st := s.stmts[id]
		if st == nil {
			return m.NewError(m.ER_UNKNOWN_STMT_HANDLER, "prepare statement again")
		}
		if !st.cursorActive {
			return m.NewError(m.ER_UNKNOWN_ERROR, "cursor is not open")
		}
		return s.fetchCursor(st, le.Uint32(data[5:9]))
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
			if st.pgName != "" {
				return s.backendError(s.pg.Deallocate(s.ctx, st.pgName))
			}
			return s.backendError(st.stmt.Close())
		case m.COM_STMT_RESET:
			if st.cursorActive {
				if err := s.resetBackendCursor(st); err != nil {
					return err
				}
			}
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
		if st.cursorActive {
			if err := s.resetBackendCursor(st); err != nil {
				return err
			}
		}
		if s.db.Source.Type == "postgres" {
			if err := s.connect(); err != nil {
				return err
			}
			epoch := s.rt.Epoch.Load()
			if epoch != st.epoch {
				if err := s.repreparePostgres(st, epoch); err != nil {
					return err
				}
			} else {
				s.rt.Hits.Add(1)
			}
			needSQLAudit := s.rt.SQLAuditEnabled()
			s.auditActive = needSQLAudit
			s.auditCommand = "COM_STMT_EXECUTE"
			s.auditOriginal = st.plan.Original
			s.auditExecuted = st.plan.SQL
			needPairs := s.rt.EncryptionAuditEnabled() && st.plan.Operation == "ENCRYPT" && !st.plan.SkipEncrypt
			return s.executePostgresPrepared(st, data, needSQLAudit, needPairs)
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
			st.fieldsCached = false
			st.fields = nil
			st.fieldPackets = nil
		} else {
			s.rt.Hits.Add(1)
		}
		needSQLAudit := s.rt.SQLAuditEnabled()
		s.auditActive = needSQLAudit
		s.auditCommand = "COM_STMT_EXECUTE"
		s.auditOriginal = st.plan.Original
		s.auditExecuted = st.plan.SQL
		needPairs := s.rt.EncryptionAuditEnabled() && st.plan.Operation == "ENCRYPT" && !st.plan.SkipEncrypt
		body, executedSQL, pairs, err := st.execute(data, needSQLAudit, needPairs)
		if err != nil {
			return err
		}
		if needSQLAudit {
			s.auditExecuted = executedSQL
		}
		if needPairs {
			s.auditPairs = append(s.auditPairs, pairs...)
		}
		return s.forward(body, st.plan, needPairs, st, false)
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
	if mapped := postgresMySQLError(err); mapped != nil {
		return mapped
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
	pstate := &prepared{stmt: st, plan: p, epoch: epoch}
	if len(out.RawColumnFields) != 0 {
		fields := make([]field, len(out.RawColumnFields))
		packets := make([][]byte, len(out.RawColumnFields))
		changed := false
		for i, data := range out.RawColumnFields {
			f := new(m.Field)
			if err := f.Parse(data); err != nil {
				st.Close()
				return err
			}
			var edit bool
			fields[i], edit = describe(s.db, p, f, i)
			changed = changed || edit
			packets[i] = f.Dump()
			out.RawColumnFields[i] = packets[i]
		}
		pstate.fields = fields
		pstate.fieldPackets = packets
		pstate.fieldChanged = changed
		pstate.fieldEpoch = epoch
		pstate.fieldsCached = true
	}
	s.stmts[s.next] = pstate
	return s.front.WriteValue(out)
}
