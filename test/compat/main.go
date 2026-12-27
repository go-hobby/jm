// Command compat runs the SQL/protocol compatibility matrix against a jm proxy.
// Each line reports CASE, name, status (PASS/LIMIT/FAIL) and detail.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/go-mysql-org/go-mysql/client"
	m "github.com/go-mysql-org/go-mysql/mysql"
	mysqldriver "github.com/go-sql-driver/mysql"
)

const (
	targetUser = "soak"
	tableName  = "jm_people"
)

type result struct {
	name   string
	status string
	detail string
}

func main() {
	dsn := flag.String("dsn", "", "jm proxy DSN with multiStatements=true and tls=skip-verify")
	addr := flag.String("addr", "", "jm proxy host:port for raw protocol tests")
	user := flag.String("user", targetUser, "proxy user")
	password := flag.String("password", "", "proxy password")
	database := flag.String("database", "soak", "logical database")
	requested := flag.String("case", "", "run only one case")
	flag.Parse()
	if *dsn == "" || *addr == "" || *password == "" {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	db, err := sql.Open("mysql", *dsn)
	if err != nil {
		fatal(err)
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		fatal(err)
	}
	if err := seedFixture(ctx, db); err != nil {
		fatal(err)
	}

	cases := []struct {
		name          string
		expectSupport bool
		run           func(context.Context) (string, error)
	}{
		{"basic_select", true, func(ctx context.Context) (string, error) {
			var one int
			if err := db.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
				return "", err
			}
			if one != 1 {
				return "", fmt.Errorf("SELECT 1 returned %d", one)
			}
			return "SELECT 1", nil
		}},
		{"prepared_statement", true, func(ctx context.Context) (string, error) {
			return preparedSelect(ctx, db)
		}},
		{"hint_skip_encrypt", true, func(ctx context.Context) (string, error) {
			return hintSkipEncrypt(ctx, db)
		}},
		{"hint_skip_mask", true, func(ctx context.Context) (string, error) {
			return hintSkipMask(ctx, db)
		}},
		{"savepoint_rollback", true, func(ctx context.Context) (string, error) {
			return savepointRollback(ctx, db)
		}},
		{"xa_commit", true, func(ctx context.Context) (string, error) {
			return xaTransaction(ctx, db, "jmxa_commit", "xa-committed", true)
		}},
		{"xa_rollback", true, func(ctx context.Context) (string, error) {
			return xaTransaction(ctx, db, "jmxa_rollback", "xa-rolled", false)
		}},
		{"server_cursor", true, func(ctx context.Context) (string, error) {
			_ = ctx
			return serverCursor(*addr, *user, *password, *database)
		}},
		{"caching_sha2_password", false, func(ctx context.Context) (string, error) {
			return cachingSha2Connect(ctx, *dsn)
		}},
		{"multi_statement", true, func(ctx context.Context) (string, error) {
			return multiStatement(ctx, db)
		}},
		{"multi_statement_session", true, func(ctx context.Context) (string, error) {
			return multiStatementSession(ctx, db)
		}},
		{"multi_result_procedure", true, func(ctx context.Context) (string, error) {
			return multiResultProcedure(ctx, db)
		}},
		{"stored_procedure_encrypted", true, func(ctx context.Context) (string, error) {
			return storedProcedureEncrypted(ctx, db)
		}},
		{"plain_join", true, func(ctx context.Context) (string, error) {
			var userID, orderID int64
			if err := db.QueryRowContext(ctx, "SELECT u.id, o.id FROM jm_people u JOIN jm_orders o ON o.user_id = u.id WHERE u.id = ?", 1).Scan(&userID, &orderID); err != nil {
				return "", err
			}
			if userID != 1 || orderID != 10 {
				return "", fmt.Errorf("unexpected plain join result %d/%d", userID, orderID)
			}
			return "plain join passed", nil
		}},
		{"cross_database", false, func(ctx context.Context) (string, error) {
			var count int
			if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM ss_config.jm_sql_audit").Scan(&count); err != nil {
				return "", err
			}
			return fmt.Sprintf("cross database unexpectedly worked, count=%d", count), nil
		}},
		{"encrypted_join", false, func(ctx context.Context) (string, error) {
			var count int
			if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM jm_people u JOIN jm_people v ON v.phone = u.phone WHERE u.id = 1").Scan(&count); err != nil {
				return "", err
			}
			return fmt.Sprintf("encrypted join count=%d", count), nil
		}},
		{"encrypted_subquery", false, func(ctx context.Context) (string, error) {
			var count int
			if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM jm_people WHERE phone IN (SELECT phone FROM jm_people WHERE id = 1)").Scan(&count); err != nil {
				return "", err
			}
			return fmt.Sprintf("encrypted subquery count=%d", count), nil
		}},
		{"encrypted_group", false, func(ctx context.Context) (string, error) {
			rows, err := db.QueryContext(ctx, "SELECT phone, COUNT(*) FROM jm_people GROUP BY phone")
			if err != nil {
				return "", err
			}
			defer rows.Close()
			count := 0
			for rows.Next() {
				var phone string
				var n int
				if err := rows.Scan(&phone, &n); err != nil {
					return "", err
				}
				count++
			}
			return fmt.Sprintf("encrypted group rows=%d", count), rows.Err()
		}},
	}

	var results []result
	for _, item := range cases {
		if *requested != "" && *requested != item.name {
			continue
		}
		detail, err := item.run(ctx)
		status := "PASS"
		if err != nil {
			if item.expectSupport {
				status = "FAIL"
			} else {
				status = "LIMIT"
			}
			detail = err.Error()
		}
		results = append(results, result{name: item.name, status: status, detail: strings.ReplaceAll(detail, "\n", " ")})
		fmt.Printf("CASE\t%s\t%s\t%s\n", item.name, status, strings.ReplaceAll(detail, "\n", " "))
	}
	pass, limit, fail := 0, 0, 0
	for _, r := range results {
		switch r.status {
		case "PASS":
			pass++
		case "LIMIT":
			limit++
		default:
			fail++
		}
	}
	fmt.Printf("SUMMARY pass=%d limit=%d fail=%d\n", pass, limit, fail)
	if fail != 0 {
		os.Exit(1)
	}
}

func seedFixture(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, "DELETE FROM jm_people WHERE id IN (1,2,3)"); err != nil {
		return fmt.Errorf("clean fixture: %w", err)
	}
	for id := int64(1); id <= 3; id++ {
		if _, err := db.ExecContext(ctx,
			"INSERT INTO jm_people(id,phone,note,email) VALUES(?,?,?,?)",
			id, phoneForID(id), noteForID(id), fmt.Sprintf("u%d@example.org", id)); err != nil {
			return fmt.Errorf("seed row %d: %w", id, err)
		}
	}
	return nil
}

func phoneForID(id int64) string { return fmt.Sprintf("199%08d", id) }
func noteForID(id int64) string  { return fmt.Sprintf("note-%d", id) }

func verifyNote(ctx context.Context, db *sql.DB, want string) error {
	var got string
	if err := db.QueryRowContext(ctx, "SELECT note FROM jm_people WHERE id = 1").Scan(&got); err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("note = %q, want %q", got, want)
	}
	return nil
}

func preparedSelect(ctx context.Context, db *sql.DB) (string, error) {
	stmt, err := db.PrepareContext(ctx, "SELECT phone,note FROM jm_people WHERE id=?")
	if err != nil {
		return "", err
	}
	defer stmt.Close()
	var phone, note string
	if err := stmt.QueryRowContext(ctx, 1).Scan(&phone, &note); err != nil {
		return "", err
	}
	if phone != phoneForID(1) || note != noteForID(1) {
		return "", fmt.Errorf("unexpected decrypted values %q/%q", phone, note)
	}
	return "prepared select decrypted", nil
}

func hintSkipEncrypt(ctx context.Context, db *sql.DB) (string, error) {
	var value string
	if err := db.QueryRowContext(ctx,
		"/* SHARDINGSPHERE_HINT: ENCRYPT=false, MASK=false */ SELECT phone FROM jm_people WHERE id=1",
	).Scan(&value); err != nil {
		return "", err
	}
	if value == phoneForID(1) || !strings.Contains(value, "|^|") {
		return "", fmt.Errorf("encrypt=false returned %q instead of stored ciphertext", value)
	}
	return "encrypt=false returned raw ciphertext", nil
}

func hintSkipMask(ctx context.Context, db *sql.DB) (string, error) {
	var normal, hinted string
	if err := db.QueryRowContext(ctx, "SELECT email FROM jm_people WHERE id=1").Scan(&normal); err != nil {
		return "", err
	}
	if err := db.QueryRowContext(ctx,
		"/* ShardingSphere hint: mask=false */ SELECT email FROM jm_people WHERE id=1",
	).Scan(&hinted); err != nil {
		return "", err
	}
	if normal != "**@example.org" || hinted != "u1@example.org" {
		return "", fmt.Errorf("mask hint returned normal=%q hinted=%q", normal, hinted)
	}
	return "mask=false returned unmasked email", nil
}

func savepointRollback(ctx context.Context, db *sql.DB) (string, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "START TRANSACTION"); err != nil {
		return "", err
	}
	if _, err := conn.ExecContext(ctx, "UPDATE jm_people SET note=? WHERE id=1", "savepoint-changed"); err != nil {
		return "", err
	}
	if _, err := conn.ExecContext(ctx, "SAVEPOINT jm_sp"); err != nil {
		return "", err
	}
	if _, err := conn.ExecContext(ctx, "UPDATE jm_people SET note=? WHERE id=1", "savepoint-changed-2"); err != nil {
		return "", err
	}
	if _, err := conn.ExecContext(ctx, "ROLLBACK TO SAVEPOINT jm_sp"); err != nil {
		return "", err
	}
	if _, err := conn.ExecContext(ctx, "ROLLBACK"); err != nil {
		return "", err
	}
	if err := verifyNote(ctx, db, noteForID(1)); err != nil {
		return "", err
	}
	return "savepoint rollback passed", nil
}

func xaTransaction(ctx context.Context, db *sql.DB, xid, note string, commit bool) (string, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "XA START '"+xid+"'"); err != nil {
		return "", err
	}
	if _, err := conn.ExecContext(ctx, "UPDATE jm_people SET note=? WHERE id=1", note); err != nil {
		_, _ = conn.ExecContext(ctx, "XA END '"+xid+"'")
		_, _ = conn.ExecContext(ctx, "XA ROLLBACK '"+xid+"'")
		return "", err
	}
	if _, err := conn.ExecContext(ctx, "XA END '"+xid+"'"); err != nil {
		return "", err
	}
	if _, err := conn.ExecContext(ctx, "XA PREPARE '"+xid+"'"); err != nil {
		return "", err
	}
	action := "XA ROLLBACK '"
	if commit {
		action = "XA COMMIT '"
	}
	if _, err := conn.ExecContext(ctx, action+xid+"'"); err != nil {
		return "", err
	}
	want := noteForID(1)
	if commit {
		want = note
	}
	if err := verifyNote(ctx, db, want); err != nil {
		return "", err
	}
	if commit {
		if _, err := db.ExecContext(ctx, "UPDATE jm_people SET note=? WHERE id=1", noteForID(1)); err != nil {
			return "", err
		}
	}
	return "XA " + map[bool]string{true: "commit", false: "rollback"}[commit] + " passed", nil
}

func cachingSha2Connect(ctx context.Context, dsn string) (string, error) {
	cfg, err := mysqldriver.ParseDSN(dsn)
	if err != nil {
		return "", err
	}
	cfg.AllowNativePasswords = false
	cfg.MultiStatements = false
	cfg.DBName = "soak"
	clientDB, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return "", err
	}
	defer clientDB.Close()
	if err := clientDB.PingContext(ctx); err != nil {
		return "", err
	}
	return "caching_sha2-only client connected", nil
}

func multiStatement(ctx context.Context, db *sql.DB) (string, error) {
	rows, err := db.QueryContext(ctx, "SELECT 1 AS a; SELECT 2 AS b")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var first int
	if !rows.Next() {
		return "", rows.Err()
	}
	if err := rows.Scan(&first); err != nil {
		return "", err
	}
	if first != 1 {
		return "", fmt.Errorf("first result = %d", first)
	}
	if !rows.NextResultSet() {
		return "", fmt.Errorf("missing second result set")
	}
	if !rows.Next() {
		return "", rows.Err()
	}
	var second int
	if err := rows.Scan(&second); err != nil {
		return "", err
	}
	if second != 2 {
		return "", fmt.Errorf("second result = %d", second)
	}
	return "two result sets returned", rows.Err()
}

func multiStatementSession(ctx context.Context, db *sql.DB) (string, error) {
	rows, err := db.QueryContext(ctx, "SET @jm_compat_value = 7; SELECT @jm_compat_value")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	found := false
	got := 0
	for {
		for rows.Next() {
			if err := rows.Scan(&got); err != nil {
				return "", err
			}
			found = true
		}
		if err := rows.Err(); err != nil {
			return "", err
		}
		if found || !rows.NextResultSet() {
			break
		}
	}
	if !found || got != 7 {
		return "", fmt.Errorf("session variable result = %d, found=%t", got, found)
	}
	return "session state preserved across statements", rows.Err()
}

func multiResultProcedure(ctx context.Context, db *sql.DB) (string, error) {
	rows, err := db.QueryContext(ctx, "CALL jm_multi_result()")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	if !rows.Next() {
		return "", rows.Err()
	}
	var first int
	if err := rows.Scan(&first); err != nil {
		return "", err
	}
	if first != 1 {
		return "", fmt.Errorf("first procedure result = %d", first)
	}
	if !rows.NextResultSet() {
		return "", fmt.Errorf("missing second procedure result set")
	}
	if !rows.Next() {
		return "", rows.Err()
	}
	var second int
	if err := rows.Scan(&second); err != nil {
		return "", err
	}
	if second != 2 {
		return "", fmt.Errorf("second procedure result = %d", second)
	}
	return "procedure returned two result sets", rows.Err()
}

func storedProcedureEncrypted(ctx context.Context, db *sql.DB) (string, error) {
	rows, err := db.QueryContext(ctx, "CALL jm_read_person(1)")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	if !rows.Next() {
		return "", rows.Err()
	}
	var id int64
	var phone, note string
	if err := rows.Scan(&id, &phone, &note); err != nil {
		return "", err
	}
	if id != 1 || phone != phoneForID(1) || note != noteForID(1) {
		return "", fmt.Errorf("unexpected procedure row %d/%q/%q", id, phone, note)
	}
	return "procedure encrypted projection decrypted", rows.Err()
}

func serverCursor(addr, user, password, database string) (string, error) {
	conn, err := client.Connect(addr, user, password, database, func(c *client.Conn) error {
		c.SetTLSConfig(&tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12})
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("raw connect: %w", err)
	}
	defer conn.Close()
	stmt, err := conn.Prepare("SELECT id,phone,note FROM jm_people ORDER BY id LIMIT 3")
	if err != nil {
		return "", fmt.Errorf("raw prepare: %w", err)
	}
	defer stmt.Close()

	payload := make([]byte, 9)
	binary.LittleEndian.PutUint32(payload[0:4], stmt.ID)
	payload[4] = m.CURSOR_TYPE_READ_ONLY
	binary.LittleEndian.PutUint32(payload[5:9], 1)
	if err := writeRawCommand(conn, m.COM_STMT_EXECUTE, payload); err != nil {
		return "", err
	}
	first, err := conn.ReadPacket()
	if err != nil {
		return "", err
	}
	if isErrorPacket(first) {
		return "", rawError(first)
	}
	columnCount, isNull, _ := m.LengthEncodedInt(first)
	if isNull || columnCount == 0 {
		return "", fmt.Errorf("cursor execute did not return a result set")
	}
	for i := uint64(0); i < columnCount; i++ {
		if _, err := conn.ReadPacket(); err != nil {
			return "", err
		}
	}
	end, err := conn.ReadPacket()
	if err != nil {
		return "", err
	}
	if isErrorPacket(end) {
		return "", rawError(end)
	}
	if !isEOFPacket(end) {
		return "", fmt.Errorf("cursor execute missing EOF")
	}
	status := binary.LittleEndian.Uint16(end[3:5])
	if status&m.SERVER_STATUS_CURSOR_EXISTS == 0 {
		return "", fmt.Errorf("server did not set SERVER_STATUS_CURSOR_EXISTS (status=0x%x)", status)
	}

	const fetchRows = 2
	fetch := make([]byte, 8)
	binary.LittleEndian.PutUint32(fetch[0:4], stmt.ID)
	binary.LittleEndian.PutUint32(fetch[4:8], fetchRows)
	if err := writeRawCommand(conn, m.COM_STMT_FETCH, fetch); err != nil {
		return "", err
	}
	var rows [][]byte
	for {
		packet, err := conn.ReadPacket()
		if err != nil {
			return "", err
		}
		if isErrorPacket(packet) {
			return "", rawError(packet)
		}
		if isEOFPacket(packet) {
			break
		}
		rows = append(rows, packet)
	}
	if len(rows) != fetchRows {
		return "", fmt.Errorf("cursor fetched %d rows, want %d", len(rows), fetchRows)
	}
	allRows := bytes.Join(rows, nil)
	if !bytes.Contains(allRows, []byte(phoneForID(1))) || !bytes.Contains(allRows, []byte(noteForID(1))) {
		return "", fmt.Errorf("cursor rows were not decrypted")
	}
	remaining := make([]byte, 8)
	binary.LittleEndian.PutUint32(remaining[0:4], stmt.ID)
	binary.LittleEndian.PutUint32(remaining[4:8], fetchRows)
	if err := writeRawCommand(conn, m.COM_STMT_FETCH, remaining); err != nil {
		return "", err
	}
	secondCount := 0
	for {
		packet, err := conn.ReadPacket()
		if err != nil {
			return "", err
		}
		if isErrorPacket(packet) {
			return "", rawError(packet)
		}
		if isEOFPacket(packet) {
			break
		}
		secondCount++
	}
	if secondCount != 1 {
		return "", fmt.Errorf("second cursor fetch returned %d rows, want 1", secondCount)
	}
	resetPayload := make([]byte, 4)
	binary.LittleEndian.PutUint32(resetPayload, stmt.ID)
	if err := writeRawCommand(conn, m.COM_STMT_RESET, resetPayload); err != nil {
		return "", err
	}
	resetResponse, err := conn.ReadPacket()
	if err != nil {
		return "", err
	}
	if isErrorPacket(resetResponse) {
		return "", rawError(resetResponse)
	}
	if resetResponse[0] != m.OK_HEADER {
		return "", fmt.Errorf("COM_STMT_RESET returned unexpected packet 0x%x", resetResponse[0])
	}
	return fmt.Sprintf("cursor fetched %d+%d decrypted rows and reset", len(rows), secondCount), nil
}

func writeRawCommand(conn *client.Conn, cmd byte, payload []byte) error {
	buf := make([]byte, 4+1+len(payload))
	buf[4] = cmd
	copy(buf[5:], payload)
	conn.ResetSequence()
	return conn.WritePacket(buf)
}

func isErrorPacket(data []byte) bool { return len(data) > 0 && data[0] == m.ERR_HEADER }
func isEOFPacket(data []byte) bool {
	return len(data) >= 5 && len(data) < 9 && data[0] == m.EOF_HEADER
}

func rawError(data []byte) error {
	if len(data) < 3 {
		return fmt.Errorf("malformed server error packet")
	}
	code := int(binary.LittleEndian.Uint16(data[1:3]))
	message := string(data[3:])
	if len(message) >= 6 && message[0] == '#' {
		message = message[6:]
	}
	return fmt.Errorf("ERROR %d: %s", code, strings.TrimSpace(message))
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "compat matrix:", err)
	os.Exit(1)
}
