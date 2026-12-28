package mysql

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/cluster"
	gmclient "github.com/go-mysql-org/go-mysql/client"
	m "github.com/go-mysql-org/go-mysql/mysql"
	"github.com/jackc/pgx/v5"
)

// TestPostgresProxyIntegration is opt-in and uses a disposable PostgreSQL
// database. Set JM_TEST_POSTGRES_ADDR, JM_TEST_POSTGRES_USER,
// JM_TEST_POSTGRES_PASSWORD and JM_TEST_POSTGRES_DATABASE to run it.
func TestPostgresProxyIntegration(t *testing.T) {
	address := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_ADDR"))
	if address == "" {
		t.Skip("requires JM_TEST_POSTGRES_ADDR")
	}
	user := envDefaultForTest("JM_TEST_POSTGRES_USER", "jm")
	password := envDefaultForTest("JM_TEST_POSTGRES_PASSWORD", "jm_test")
	database := envDefaultForTest("JM_TEST_POSTGRES_DATABASE", "jm_test")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	direct, err := pgx.Connect(ctx, "postgres://"+user+":"+password+"@"+address+"/"+database+"?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Close(context.Background())
	for _, statement := range []string{
		"DROP TABLE IF EXISTS jm_people",
		"DROP TABLE IF EXISTS jm_departments",
		"DROP TABLE IF EXISTS jm_types",
		`CREATE TABLE jm_people (
			id BIGINT PRIMARY KEY,
			phone_cipher VARCHAR(4000),
			note TEXT,
			email TEXT,
			active BOOLEAN DEFAULT TRUE
		)`,
		`CREATE TABLE jm_departments(id BIGINT PRIMARY KEY, name TEXT)`,
		`CREATE TABLE jm_types(
			id BIGINT PRIMARY KEY,
			payload BYTEA,
			created_at TIMESTAMP,
			amount NUMERIC(10,2),
			metadata JSONB
		)`,
	} {
		if _, err := direct.Exec(ctx, statement); err != nil {
			t.Fatalf("prepare database: %v", err)
		}
	}

	global, err := os.ReadFile("../../../example/global.yaml")
	if err != nil {
		t.Fatal(err)
	}
	databaseConfig, err := os.ReadFile("../../../example/database-encrypt-demo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	configured := strings.Replace(
		string(databaseConfig),
		"jdbc:mysql://127.0.0.1:3306/physical?useSSL=false",
		"jdbc:postgresql://"+address+"/"+database+"?currentSchema=public&sslmode=disable",
		1,
	)
	configured = strings.Replace(configured, "username: jm", "username: "+user, 1)
	configured = strings.Replace(configured, "password: jm_demo", "password: "+password, 1)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "global.yaml"), global, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "database-encrypt-demo.yaml"), []byte(configured), 0o600); err != nil {
		t.Fatal(err)
	}
	runtime := cluster.New(dir)
	if err := runtime.Reload(ctx); err != nil {
		t.Fatalf("load PostgreSQL snapshot: %v", err)
	}
	defer runtime.Close()
	if primary := runtime.Current.Load().DB["demo"].Tables["jm_people"].Primary; len(primary) != 1 || primary[0] != "id" {
		t.Fatalf("primary metadata = %v", primary)
	}
	auditLines := make(chan string, 16)
	auditFixture := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		auditLines <- string(body)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"code":200}`))
	}))
	defer auditFixture.Close()
	runtime.Audit = audit.New(auditFixture.URL, "integration-key")
	defer runtime.Audit.Close()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveCtx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- (Frontend{
			Runtime: runtime, Drain: 20 * time.Millisecond,
			LicenseCheck: func() error { return nil },
		}).Serve(serveCtx, listener)
	}()
	defer func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("frontend drain timeout")
		}
	}()

	client, err := gmclient.Connect(listener.Addr().String(), "demo", "demo_local_only", "demo")
	if err != nil {
		t.Fatalf("connect proxy: %v", err)
	}
	defer client.Close()

	insert := "INSERT INTO jm_people(id,phone,note,email,active) VALUES (1,'13800138000','张三','alice@example.org',true)"
	if _, err := client.Execute(insert); err != nil {
		t.Fatalf("encrypted insert: %v", err)
	}
	select {
	case line := <-auditLines:
		if !strings.Contains(line, "databaseName=demo") || !strings.Contains(line, "tableName=jm_people") {
			t.Fatalf("PostgreSQL encryption audit = %q", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("PostgreSQL encryption audit was not reported")
	}
	var storedPhone, storedNote, storedEmail string
	if err := direct.QueryRow(ctx, "SELECT phone_cipher,note,email FROM jm_people WHERE id=1").
		Scan(&storedPhone, &storedNote, &storedEmail); err != nil {
		t.Fatal(err)
	}
	if storedPhone == "13800138000" || storedNote == "张三" || strings.Contains(storedPhone, "13800138000") {
		t.Fatalf("plaintext reached PostgreSQL: phone=%q note=%q email=%q", storedPhone, storedNote, storedEmail)
	}
	if _, err := direct.Exec(ctx,
		"INSERT INTO jm_types(id,payload,created_at,amount,metadata) VALUES($1,$2,$3,$4,$5)",
		int64(1), []byte{0x00, 0xff, 'a', 'b', 'c'}, time.Date(2026, 12, 28, 10, 20, 30, 0, time.UTC),
		"123.45", `{"enabled":true}`); err != nil {
		t.Fatal(err)
	}

	result, err := client.Execute("SELECT id,phone,note,email,active FROM jm_people WHERE id=1")
	if err != nil {
		t.Fatalf("decrypting select: %v", err)
	}
	if len(result.Values) != 1 || len(result.Values[0]) != 5 {
		t.Fatalf("unexpected select result: %+v", result.Values)
	}
	got := []string{
		mysqlFieldValueString(result.Values[0][0]),
		mysqlFieldValueString(result.Values[0][1]),
		mysqlFieldValueString(result.Values[0][2]),
		mysqlFieldValueString(result.Values[0][3]),
		mysqlFieldValueString(result.Values[0][4]),
	}
	if got[0] != "1" || got[1] != "13800138000" || got[2] != "张三" ||
		got[3] == "alice@example.org" || !strings.HasSuffix(got[3], "@example.org") || got[4] != "1" {
		t.Fatalf("decrypted row = %q", got)
	}

	result, err = client.Execute("SELECT id FROM jm_people WHERE phone LIKE '138%'")
	if err != nil || len(result.Values) != 1 || mysqlFieldValueString(result.Values[0][0]) != "1" {
		t.Fatalf("encrypted LIKE query: %+v, %v", result, err)
	}

	prepared, err := client.Prepare("SELECT phone FROM jm_people WHERE id=?")
	if err != nil {
		t.Fatalf("prepare SELECT: %v", err)
	}
	result, err = prepared.Execute(int64(1))
	if err != nil || len(result.Values) != 1 || mysqlFieldValueString(result.Values[0][0]) != "13800138000" {
		t.Fatalf("prepared SELECT: %+v, %v", result, err)
	}
	if err := prepared.Close(); err != nil {
		t.Fatal(err)
	}
	preparedLimit, err := client.Prepare("SELECT id FROM jm_people ORDER BY id LIMIT ?, ?")
	if err != nil {
		t.Fatalf("prepare LIMIT: %v", err)
	}
	result, err = preparedLimit.Execute(int64(0), int64(1))
	if err != nil || len(result.Values) != 1 || mysqlFieldValueString(result.Values[0][0]) != "1" {
		t.Fatalf("prepared LIMIT offset/count: %+v, %v", result, err)
	}
	if err := preparedLimit.Close(); err != nil {
		t.Fatal(err)
	}

	preparedInsert, err := client.Prepare("INSERT INTO jm_people(id,phone,note,email) VALUES (?,?,?,?)")
	if err != nil {
		t.Fatalf("prepare INSERT: %v", err)
	}
	if _, err := preparedInsert.Execute(int64(2), "13700137000", "李四", "bob@example.org"); err != nil {
		t.Fatalf("prepared encrypted INSERT: %v", err)
	}
	if err := preparedInsert.Close(); err != nil {
		t.Fatal(err)
	}
	if err := direct.QueryRow(ctx, "SELECT phone_cipher FROM jm_people WHERE id=2").Scan(&storedPhone); err != nil {
		t.Fatal(err)
	}
	if storedPhone == "13700137000" {
		t.Fatal("prepared INSERT wrote plaintext")
	}

	if _, err := client.Execute("UPDATE jm_people SET phone='13900139000' WHERE id=1"); err != nil {
		t.Fatalf("encrypted update: %v", err)
	}
	result, err = client.Execute("SELECT phone FROM jm_people WHERE id=1")
	if err != nil || len(result.Values) != 1 || mysqlFieldValueString(result.Values[0][0]) != "13900139000" {
		t.Fatalf("updated phone: %+v, %v", result, err)
	}

	result, err = client.Execute("SHOW TABLES")
	if err != nil {
		t.Fatalf("SHOW TABLES: %v", err)
	}
	shownPeople := false
	for _, row := range result.Values {
		if mysqlFieldValueString(row[0]) == "jm_people" {
			shownPeople = true
		}
	}
	if !shownPeople {
		t.Fatalf("SHOW TABLES omitted jm_people: %+v", result.Values)
	}
	result, err = client.Execute("SHOW COLUMNS FROM jm_people")
	if err != nil || len(result.Values) < 4 {
		t.Fatalf("SHOW COLUMNS: %+v, %v", result, err)
	}
	for _, row := range result.Values {
		if mysqlFieldValueString(row[0]) == "phone_cipher" {
			t.Fatal("SHOW COLUMNS exposed physical encrypted column")
		}
	}
	result, err = client.Execute("SELECT DATABASE(), SCHEMA()")
	if err != nil || len(result.Values) != 1 ||
		mysqlFieldValueString(result.Values[0][0]) != "demo" ||
		mysqlFieldValueString(result.Values[0][1]) != "demo" {
		t.Fatalf("DATABASE()/SCHEMA(): %+v, %v", result, err)
	}
	result, err = client.Execute("SELECT @@version_comment, @@character_set_client")
	if err != nil || len(result.Values) != 1 ||
		mysqlFieldValueString(result.Values[0][0]) != "PostgreSQL" ||
		mysqlFieldValueString(result.Values[0][1]) != "utf8mb4" {
		t.Fatalf("system variables: %+v, %v", result, err)
	}
	result, err = client.Execute("SELECT table_name FROM information_schema.tables WHERE table_schema='demo' ORDER BY table_name")
	if err != nil {
		t.Fatalf("information_schema.tables: %v", err)
	}
	foundInfoTable := false
	for _, row := range result.Values {
		if mysqlFieldValueString(row[0]) == "jm_people" {
			foundInfoTable = true
		}
	}
	if !foundInfoTable {
		t.Fatalf("information_schema.tables omitted jm_people: %+v", result.Values)
	}
	result, err = client.Execute("SELECT column_name FROM information_schema.columns WHERE table_schema='demo' AND table_name='jm_people' ORDER BY ordinal_position")
	if err != nil {
		t.Fatalf("information_schema.columns: %v", err)
	}
	seenPhone := false
	for _, row := range result.Values {
		column := mysqlFieldValueString(row[0])
		if column == "phone_cipher" {
			t.Fatal("information_schema exposed physical encrypted column")
		}
		if column == "phone" {
			seenPhone = true
		}
	}
	if !seenPhone {
		t.Fatalf("information_schema.columns omitted logical phone: %+v", result.Values)
	}
	preparedTypes, err := client.Prepare("SELECT payload,created_at,amount,metadata FROM jm_types WHERE id=?")
	if err != nil {
		t.Fatalf("prepare PostgreSQL types: %v", err)
	}
	result, err = preparedTypes.Execute(int64(1))
	if err != nil || len(result.Values) != 1 {
		t.Fatalf("PostgreSQL types result: %+v, %v", result, err)
	}
	if mysqlFieldValueString(result.Values[0][0]) != string([]byte{0x00, 0xff, 'a', 'b', 'c'}) ||
		mysqlFieldValueString(result.Values[0][1]) != "2026-12-28 10:20:30" ||
		mysqlFieldValueString(result.Values[0][2]) != "123.45" ||
		!strings.Contains(mysqlFieldValueString(result.Values[0][3]), `"enabled"`) ||
		!strings.Contains(mysqlFieldValueString(result.Values[0][3]), `true`) {
		t.Fatalf("PostgreSQL binary values = [%s] [%s] [%s] [%s]",
			mysqlFieldValueString(result.Values[0][0]), mysqlFieldValueString(result.Values[0][1]),
			mysqlFieldValueString(result.Values[0][2]), mysqlFieldValueString(result.Values[0][3]))
	}
	if err := preparedTypes.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Execute("INSERT INTO jm_departments(id,name) VALUES(1,'研发')"); err != nil {
		t.Fatalf("insert department: %v", err)
	}
	result, err = client.Execute(`
		SELECT p.phone, d.name
		FROM jm_people p JOIN jm_departments d ON d.id=p.id
		WHERE p.phone='13900139000'`)
	if err != nil || len(result.Values) != 1 ||
		mysqlFieldValueString(result.Values[0][0]) != "13900139000" ||
		mysqlFieldValueString(result.Values[0][1]) != "研发" {
		t.Fatalf("PostgreSQL JOIN with encrypted predicate: %+v, %v", result.Values, err)
	}
	result, err = client.Execute("SELECT phone FROM jm_people WHERE id IN (SELECT id FROM jm_departments)")
	if err != nil || len(result.Values) != 1 || mysqlFieldValueString(result.Values[0][0]) != "13900139000" {
		t.Fatalf("PostgreSQL subquery: %+v, %v", result, err)
	}

	if _, err := client.Execute("SET autocommit=0"); err != nil {
		t.Fatalf("disable autocommit: %v", err)
	}
	if _, err := client.Execute("INSERT INTO jm_people(id,phone,note,email) VALUES (4,'13500135000','赵六','auto@example.org')"); err != nil {
		t.Fatalf("autocommit=0 INSERT: %v", err)
	}
	if _, err := client.Execute("ROLLBACK"); err != nil {
		t.Fatalf("autocommit=0 ROLLBACK: %v", err)
	}
	if _, err := client.Execute("SET autocommit=1"); err != nil {
		t.Fatalf("enable autocommit: %v", err)
	}
	var count int
	if err := direct.QueryRow(ctx, "SELECT count(*) FROM jm_people WHERE id=4").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("autocommit=0 rollback left %d rows", count)
	}
	if _, err := client.Execute("START TRANSACTION"); err != nil {
		t.Fatalf("savepoint transaction BEGIN: %v", err)
	}
	if _, err := client.Execute("INSERT INTO jm_people(id,phone,note,email) VALUES (5,'13300133000','钱七','sp@example.org')"); err != nil {
		t.Fatalf("savepoint outer INSERT: %v", err)
	}
	if _, err := client.Execute("SAVEPOINT jm_sp"); err != nil {
		t.Fatalf("SAVEPOINT: %v", err)
	}
	if _, err := client.Execute("INSERT INTO jm_people(id,phone,note,email) VALUES (6,'13200132000','孙八','sp2@example.org')"); err != nil {
		t.Fatalf("savepoint inner INSERT: %v", err)
	}
	if _, err := client.Execute("ROLLBACK TO SAVEPOINT jm_sp"); err != nil {
		t.Fatalf("ROLLBACK TO SAVEPOINT: %v", err)
	}
	if _, err := client.Execute("RELEASE SAVEPOINT jm_sp"); err != nil {
		t.Fatalf("RELEASE SAVEPOINT: %v", err)
	}
	if _, err := client.Execute("COMMIT"); err != nil {
		t.Fatalf("savepoint transaction COMMIT: %v", err)
	}
	if err := direct.QueryRow(ctx, "SELECT count(*) FROM jm_people WHERE id IN (5,6)").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("savepoint result rows = %d, want outer row only", count)
	}
	if _, err := client.Execute("DELETE FROM jm_people WHERE id=5"); err != nil {
		t.Fatalf("cleanup savepoint row: %v", err)
	}

	preparedUpdate, err := client.Prepare("UPDATE jm_people SET phone=? WHERE id=?")
	if err != nil {
		t.Fatalf("prepare UPDATE: %v", err)
	}
	if _, err := preparedUpdate.Execute("13400134000", int64(2)); err != nil {
		t.Fatalf("prepared encrypted UPDATE: %v", err)
	}
	if err := preparedUpdate.Close(); err != nil {
		t.Fatal(err)
	}
	result, err = client.Execute("SELECT phone FROM jm_people WHERE id=2")
	if err != nil || len(result.Values) != 1 || mysqlFieldValueString(result.Values[0][0]) != "13400134000" {
		t.Fatalf("prepared UPDATE result: %+v, %v", result, err)
	}

	preparedDelete, err := client.Prepare("DELETE FROM jm_people WHERE id=?")
	if err != nil {
		t.Fatalf("prepare DELETE: %v", err)
	}
	if _, err := preparedDelete.Execute(int64(2)); err != nil {
		t.Fatalf("prepared DELETE: %v", err)
	}
	if err := preparedDelete.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := client.Execute("CREATE TABLE jm_pg_ddl(id BIGINT PRIMARY KEY, name VARCHAR(64))"); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := client.Execute("ALTER TABLE jm_pg_ddl ADD COLUMN email VARCHAR(128)"); err != nil {
		t.Fatalf("ALTER TABLE: %v", err)
	}
	result, err = client.Execute("SELECT count(*) FROM jm_pg_ddl")
	if err != nil || len(result.Values) != 1 || mysqlFieldValueString(result.Values[0][0]) != "0" {
		t.Fatalf("query after DDL: %+v, %v", result, err)
	}
	if _, err := client.Execute("DROP TABLE jm_pg_ddl"); err != nil {
		t.Fatalf("DROP TABLE: %v", err)
	}
	var multiResults []*m.Result
	if _, err := client.ExecuteMultiple("SET SESSION sql_mode='STRICT_TRANS_TABLES'; SELECT 2", func(result *m.Result, err error) {
		if err != nil {
			t.Errorf("multi result: %v", err)
			return
		}
		multiResults = append(multiResults, result)
	}); err != nil {
		t.Fatalf("multi statements: %v", err)
	}
	if len(multiResults) != 2 ||
		mysqlFieldValueString(multiResults[1].Values[0][0]) != "2" {
		t.Fatalf("multi statement results = %+v", multiResults)
	}

	if _, err := client.Execute("INSERT INTO jm_people(id,phone,note,email) VALUES (1,'13800138000','重复','dup@example.org')"); err == nil {
		t.Fatal("duplicate primary key was accepted")
	} else if !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
		t.Fatalf("duplicate key error was not mapped to MySQL semantics: %v", err)
	}

	if _, err := client.Execute("START TRANSACTION"); err != nil {
		t.Fatalf("BEGIN: %v", err)
	}
	if _, err := client.Execute("INSERT INTO jm_people(id,phone,note,email) VALUES (3,'13600136000','王五','test@example.org')"); err != nil {
		t.Fatalf("transactional INSERT: %v", err)
	}
	if _, err := client.Execute("ROLLBACK"); err != nil {
		t.Fatalf("ROLLBACK: %v", err)
	}
	if err := direct.QueryRow(ctx, "SELECT count(*) FROM jm_people").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("rollback left %d rows, want 1", count)
	}
	if classpath := strings.TrimSpace(os.Getenv("JM_POSTGRES_JDBC_CLASSPATH")); classpath != "" {
		sourcePath, pathErr := filepath.Abs("../../../test/conformance/PostgresConnector.java")
		if pathErr != nil {
			t.Fatal(pathErr)
		}
		command := exec.Command("java", "--class-path", classpath,
			sourcePath, listener.Addr().String())
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("JDBC PostgreSQL proxy check: %v\n%s", err, output)
		}
		t.Log(strings.TrimSpace(string(output)))
	}

	const workers = 32
	const iterations = 100
	latencies := make(chan time.Duration, workers*iterations)
	errs := make(chan error, workers)
	var wait sync.WaitGroup
	started := time.Now()
	for worker := 0; worker < workers; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			conn, err := gmclient.Connect(listener.Addr().String(), "demo", "demo_local_only", "demo")
			if err != nil {
				errs <- err
				return
			}
			defer conn.Close()
			for iteration := 0; iteration < iterations; iteration++ {
				start := time.Now()
				result, err := conn.Execute("SELECT phone FROM jm_people WHERE id=1")
				latencies <- time.Since(start)
				if err != nil {
					errs <- err
					return
				}
				if len(result.Values) != 1 || mysqlFieldValueString(result.Values[0][0]) != "13900139000" {
					errs <- fmt.Errorf("unexpected concurrent row: %+v", result.Values)
					return
				}
			}
		}()
	}
	wait.Wait()
	close(errs)
	close(latencies)
	for err := range errs {
		t.Fatalf("concurrent PostgreSQL proxy query: %v", err)
	}
	var samples []time.Duration
	for latency := range latencies {
		samples = append(samples, latency)
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	if len(samples) != workers*iterations {
		t.Fatalf("latency samples = %d", len(samples))
	}
	p50 := samples[len(samples)*50/100]
	p95 := samples[len(samples)*95/100]
	p99 := samples[len(samples)*99/100]
	elapsed := time.Since(started)
	t.Logf("PostgreSQL proxy concurrent encrypted point reads: queries=%d qps=%.1f p50=%s p95=%s p99=%s",
		len(samples), float64(len(samples))/elapsed.Seconds(), p50, p95, p99)
}

func mysqlFieldValueString(value m.FieldValue) string {
	switch typed := value.Value().(type) {
	case nil:
		return "NULL"
	case []byte:
		return string(typed)
	case string:
		return typed
	default:
		return fmt.Sprint(typed)
	}
}

func envDefaultForTest(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}
