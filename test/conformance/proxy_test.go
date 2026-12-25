package conformance

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func open(t *testing.T, user, pass, addr, db string) *sql.DB {
	t.Helper()
	d, err := sql.Open("mysql", fmt.Sprintf("%s:%s@tcp(%s)/%s?timeout=4s&readTimeout=5s&writeTimeout=5s", user, pass, addr, db))
	if err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	t.Cleanup(func() { d.Close() })
	return d
}
func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func TestProxy(t *testing.T) {
	addr, backend := os.Getenv("JM_TEST_PROXY"), os.Getenv("JM_TEST_BACKEND")
	if addr == "" || backend == "" {
		t.Skip("requires dedicated example databases")
	}
	direct := open(t, "jm", "jm_demo", backend, "physical")
	proxy := open(t, "demo", "demo_local_only", addr, "demo")
	must(t, proxy.Ping())
	if open(t, "demo", "wrong", addr, "demo").Ping() == nil {
		t.Fatal("bad password accepted")
	}
	if open(t, "demo", "demo_local_only", addr, "physical").Ping() == nil {
		t.Fatal("physical database accessible")
	}
	exec := func(q string, a ...any) { t.Helper(); _, e := proxy.Exec(q, a...); must(t, e) }
	exec("DROP TABLE IF EXISTS jm_people")
	exec("CREATE TABLE jm_people (id BIGINT UNSIGNED PRIMARY KEY, phone VARCHAR(32), note VARCHAR(64), email VARCHAR(128), stamp DATETIME(6), payload MEDIUMBLOB, `phone@@@` VARCHAR(64))")
	var virtualColumn int
	must(t, direct.QueryRow("SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA='physical' AND TABLE_NAME='jm_people' AND COLUMN_NAME='phone@@@'").Scan(&virtualColumn))
	if virtualColumn != 0 {
		t.Fatal("virtual LIKE column materialized")
	}
	exec("ALTER TABLE jm_people ADD COLUMN `phone@@@` VARCHAR(64)")
	exec("ALTER TABLE jm_people DROP COLUMN `phone@@@`")
	var logical string
	must(t, proxy.QueryRow("select database()").Scan(&logical))
	if logical != "demo" {
		t.Fatal(logical)
	}
	exec("INSERT INTO jm_people VALUES(7,'155','first','ab@foo',NULL,NULL)")
	exec("INSERT INTO jm_people VALUES(7,?,?,NULL,NULL,NULL) ON DUPLICATE KEY UPDATE note=VALUES(note)", "155", "second")
	var checkNote string
	must(t, proxy.QueryRow("select note from jm_people where phone='155'").Scan(&checkNote))
	if checkNote != "second" {
		t.Fatal(checkNote)
	}
	exec("delete from jm_people where id=7")
	exec("INSERT INTO jm_people (id,phone,note,email,stamp) VALUES (1,'13800138000','张三','abc@foo','2026-01-02 03:04:05.123456')")
	var raw, other string
	must(t, direct.QueryRow("select phone_cipher,note from jm_people where id=1").Scan(&raw, &other))
	if strings.Count(raw, "|^|") != 2 || strings.Contains(raw, "138") || !strings.HasSuffix(other, "|^|") {
		t.Fatal("unexpected storage format")
	}
	var ddl, table string
	must(t, proxy.QueryRow("show create table jm_people").Scan(&table, &ddl))
	if strings.Contains(ddl, "phone_cipher") || strings.Contains(ddl, "@@@") || !strings.Contains(ddl, "\n") {
		t.Fatal(ddl)
	}
	var id uint64
	var phone, note, email, stamp string
	var payload []byte
	must(t, proxy.QueryRow("SELECT * FROM jm_people WHERE phone='13800138000'").Scan(&id, &phone, &note, &email, &stamp, &payload))
	if id != 1 || phone != "13800138000" || email != "***@foo" || note != "张三" || stamp != "2026-01-02 03:04:05.123456" || payload != nil {
		t.Fatal(id, phone, note, email, stamp)
	}
	var joinedPhone1, joinedPhone2 string
	must(t, proxy.QueryRow("SELECT a.phone,b.phone FROM jm_people a JOIN jm_people b ON a.phone=b.phone WHERE a.id=1 AND b.id=1").Scan(&joinedPhone1, &joinedPhone2))
	if joinedPhone1 != "13800138000" || joinedPhone2 != "13800138000" {
		t.Fatal("encrypted join output:", joinedPhone1, joinedPhone2)
	}
	stmt, e := proxy.Prepare("SELECT phone AS alias, note, stamp FROM jm_people WHERE id=? AND phone LIKE ?")
	must(t, e)
	defer stmt.Close()
	for _, pattern := range []string{"138%", "%800%", "13800138000"} {
		must(t, stmt.QueryRow(1, pattern).Scan(&phone, &note, &stamp))
		if phone != "13800138000" || note != "张三" || stamp != "2026-01-02 03:04:05.123456" {
			t.Fatal(phone, note, stamp)
		}
	}
	if stmt.QueryRow(1, "%000").Scan(&phone, &note, &stamp) == nil {
		t.Fatal("suffix LIKE accepted")
	}
	must(t, stmt.QueryRow(1, "138%").Scan(&phone, &note, &stamp))
	large := strings.Repeat("abc", 400000)
	exec("INSERT INTO jm_people(id,phone,note,payload) VALUES(?,?,?,?)", ^uint64(0), "139", nil, []byte(large))
	var nullable sql.NullString
	must(t, proxy.QueryRow("SELECT id,phone,note,payload FROM jm_people WHERE phone=?", "139").Scan(&id, &phone, &nullable, &payload))
	if id != ^uint64(0) || nullable.Valid || phone != "139" || string(payload) != large {
		t.Fatal("binary mismatch")
	}
	tx, e := proxy.Begin()
	must(t, e)
	_, e = tx.Exec("SAVEPOINT s1")
	must(t, e)
	_, e = tx.Exec("UPDATE jm_people SET note=? WHERE phone=?", "改", "13800138000")
	must(t, e)
	must(t, tx.QueryRow("select note from jm_people where id=1").Scan(&note))
	if note != "改" {
		t.Fatal(note)
	}
	_, e = tx.Exec("ROLLBACK TO SAVEPOINT s1")
	must(t, e)
	must(t, tx.Commit())
	must(t, proxy.QueryRow("select note from jm_people where id=1").Scan(&note))
	if note != "张三" {
		t.Fatal(note)
	}
	exec("alter table jm_people add column extra int, add column `phone@@@` varchar(64)")
	must(t, stmt.QueryRow(1, "138%").Scan(&phone, &note, &stamp))
	for _, q := range []string{"ALTER TABLE jm_people DROP phone", "RENAME TABLE jm_people TO x", "select length(phone) from jm_people", "USE physical"} {
		if _, e = proxy.Exec(q); e == nil {
			t.Fatal(q)
		}
	}
	exec("delete from jm_people where phone=?", "139")
	must(t, proxy.QueryRow("select count(*) from jm_people").Scan(&id))
	if id != 1 {
		t.Fatal(id)
	}
	must(t, proxy.QueryRow("show databases").Scan(&table))
	if table != "demo" {
		t.Fatal(table)
	}
	must(t, proxy.QueryRow("SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME='demo'").Scan(&table))
	if table != "demo" {
		t.Fatal("physical schema exposed:", table)
	}
	schemas, e := proxy.Query("SELECT SCHEMA_NAME FROM information_schema.SCHEMATA ORDER BY SCHEMA_NAME")
	must(t, e)
	visibleSchemas := map[string]bool{}
	for schemas.Next() {
		must(t, schemas.Scan(&table))
		visibleSchemas[table] = true
	}
	must(t, schemas.Err())
	must(t, schemas.Close())
	if !visibleSchemas["demo"] || visibleSchemas["physical"] || len(visibleSchemas) != 2 || !visibleSchemas["information_schema"] {
		t.Fatal("unexpected visible schemas:", visibleSchemas)
	}
	must(t, proxy.QueryRow("SELECT TABLE_SCHEMA FROM information_schema.TABLES WHERE TABLE_SCHEMA='demo' AND TABLE_NAME='jm_people'").Scan(&table))
	if table != "demo" {
		t.Fatal("logical table metadata missing:", table)
	}
	var boundTableCount int
	must(t, proxy.QueryRow("SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA=? AND TABLE_NAME=?", "demo", "jm_people").Scan(&boundTableCount))
	if boundTableCount != 1 {
		t.Fatalf("parameterized logical schema was not mapped: %d", boundTableCount)
	}
	columns, e := proxy.Query("SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA='demo' AND TABLE_NAME='jm_people' AND COLUMN_NAME='phone'")
	must(t, e)
	seen := map[string]bool{}
	for columns.Next() {
		must(t, columns.Scan(&table))
		seen[table] = true
	}
	must(t, columns.Err())
	must(t, columns.Close())
	if !seen["phone"] || seen["phone_cipher"] {
		t.Fatal("protected column metadata not mapped:", seen)
	}
	visibleTables := func(query string) (string, map[string]bool) {
		t.Helper()
		result, err := proxy.Query(query)
		must(t, err)
		defer result.Close()
		columns, err := result.Columns()
		must(t, err)
		names := map[string]bool{}
		for result.Next() {
			values := make([]sql.NullString, len(columns))
			destinations := make([]any, len(columns))
			for i := range values {
				destinations[i] = &values[i]
			}
			must(t, result.Scan(destinations...))
			names[values[0].String] = true
		}
		must(t, result.Err())
		return columns[0], names
	}
	header, tables := visibleTables("SHOW TABLES")
	if header != "Tables_in_physical" || !tables["jm_people"] || !tables["schema_migrations"] {
		t.Fatalf("SHOW TABLES did not pass through physical catalog: header=%q tables=%v", header, tables)
	}
	_, tables = visibleTables("SHOW TABLE STATUS")
	if !tables["jm_people"] || !tables["schema_migrations"] {
		t.Fatalf("SHOW TABLE STATUS did not pass through physical catalog: %v", tables)
	}
	var physicalTableCount int
	must(t, proxy.QueryRow("SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA='demo' AND TABLE_NAME='schema_migrations'").Scan(&physicalTableCount))
	if physicalTableCount != 1 {
		t.Fatalf("information_schema did not expose physical table: %d", physicalTableCount)
	}
	rows, e := proxy.Query("SHOW FULL TABLES FROM information_schema")
	must(t, e)
	count := 0
	for rows.Next() {
		count++
	}
	must(t, rows.Err())
	must(t, rows.Close())
	if count == 0 {
		t.Fatal("information_schema has no visible tables")
	}
	exec("USE information_schema")
	rows, e = proxy.Query("SHOW FULL TABLES")
	must(t, e)
	count = 0
	for rows.Next() {
		count++
	}
	must(t, rows.Err())
	must(t, rows.Close())
	if count == 0 {
		t.Fatal("USE information_schema returned no system tables")
	}
	exec("USE demo")
	must(t, proxy.QueryRow("SELECT DATABASE()").Scan(&table))
	if table != "demo" {
		t.Fatal("did not restore logical database:", table)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	must(t, proxy.PingContext(ctx))
}
