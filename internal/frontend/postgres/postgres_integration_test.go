package postgres

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-hobby/jm/internal/backend"
	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
	"github.com/jackc/pgx/v5"
)

// TestNativePostgresFrontendIntegration is opt-in and uses a disposable
// PostgreSQL database.
func TestNativePostgresFrontendIntegration(t *testing.T) {
	address := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_ADDR"))
	if address == "" {
		t.Skip("requires JM_TEST_POSTGRES_ADDR")
	}
	user := envOr("JM_TEST_POSTGRES_USER", "jm")
	password := envOr("JM_TEST_POSTGRES_PASSWORD", "jm_test")
	database := envOr("JM_TEST_POSTGRES_DATABASE", "jm_test")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	directConfig, err := pgx.ParseConfig("postgres://" + user + ":" + password + "@" + address + "/" + database + "?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	direct, err := pgx.ConnectConfig(ctx, directConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Close(context.Background())
	for _, statement := range []string{
		"DROP SCHEMA IF EXISTS jm_native CASCADE",
		"CREATE SCHEMA jm_native",
		`CREATE TABLE jm_native.jm_people (
			id BIGINT PRIMARY KEY,
			phone_cipher VARCHAR(4000),
			note TEXT,
			email TEXT
		)`,
	} {
		if _, err := direct.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := config.Load("../../../example")
	if err != nil {
		t.Fatal(err)
	}
	source := snapshot.DB["demo"].Source
	source.Type = "postgres"
	source.Address = address
	source.Database = database
	source.Schema = "jm_native"
	source.Username = user
	source.Password = password
	source.SSLMode = "disable"
	source.TLS = false
	snapshot.DB["demo"].Source = source
	snapshot.DB["demo"].Tables["jm_people"].Primary = []string{"id"}
	state := &cluster.State{
		Snapshot: snapshot,
		Pools:    map[string]*backend.Pool{"demo": backend.New(source)},
	}
	defer func() {
		for _, pool := range state.Pools {
			pool.Close()
		}
	}()
	runtime := cluster.New("")
	runtime.Current.Store(state)
	runtime.Ready.Store(true)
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

	cfg, err := pgx.ParseConfig("postgres://demo:demo_local_only@" + listener.Addr().String() + "/demo?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	client, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("native PostgreSQL connect: %v", err)
	}
	defer client.Close(context.Background())
	if _, err := client.Exec(ctx,
		"INSERT INTO jm_people(id,phone,note,email) VALUES($1,$2,$3,$4)",
		int64(1), "13800138000", "张三", "alice@example.org"); err != nil {
		t.Fatalf("native encrypted INSERT: %v", err)
	}
	var phoneCipher string
	if err := direct.QueryRow(ctx, "SELECT phone_cipher FROM jm_native.jm_people WHERE id=1").Scan(&phoneCipher); err != nil {
		t.Fatal(err)
	}
	if phoneCipher == "13800138000" {
		t.Fatal("native PostgreSQL frontend wrote plaintext")
	}
	var phone, note, email string
	if err := client.QueryRow(ctx,
		"SELECT phone,note,email FROM jm_people WHERE id=$1", int64(1)).
		Scan(&phone, &note, &email); err != nil {
		t.Fatalf("native decrypt SELECT: %v", err)
	}
	if phone != "13800138000" || note != "张三" || email == "alice@example.org" ||
		!strings.HasSuffix(email, "@example.org") {
		t.Fatalf("native row = %q %q %q", phone, note, email)
	}
	var matched int64
	if err := client.QueryRow(ctx,
		"SELECT id FROM jm_people WHERE phone LIKE $1", "138%").Scan(&matched); err != nil || matched != 1 {
		t.Fatalf("native encrypted LIKE = %d, %v", matched, err)
	}
	var version string
	if err := client.QueryRow(ctx, "SELECT version()").Scan(&version); err != nil ||
		!strings.Contains(strings.ToLower(version), "postgresql") {
		t.Fatalf("native pass-through query = %q, %v", version, err)
	}
	var currentDatabase string
	if err := client.QueryRow(ctx, "SELECT current_database()").Scan(&currentDatabase); err != nil ||
		currentDatabase != "demo" {
		t.Fatalf("logical current_database() = %q, %v", currentDatabase, err)
	}
	rows, err := client.Query(ctx,
		"SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate ORDER BY datname")
	if err != nil {
		t.Fatal(err)
	}
	var databases []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		databases = append(databases, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if len(databases) != 1 || databases[0] != "demo" {
		t.Fatalf("logical pg_database list = %v, want [demo]", databases)
	}
	if _, err := client.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Exec(ctx,
		"INSERT INTO jm_people(id,phone,note,email) VALUES($1,$2,$3,$4)",
		int64(2), "13900139000", "李四", "bob@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Exec(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := direct.QueryRow(ctx, "SELECT count(*) FROM jm_native.jm_people").Scan(&count); err != nil || count != 1 {
		t.Fatalf("native rollback count = %d, %v", count, err)
	}
	if _, err := direct.Exec(ctx,
		"UPDATE jm_native.jm_people SET phone_cipher='broken|^|cipher|^|' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	var invalidPhone string
	err = client.QueryRow(ctx, "SELECT phone FROM jm_people WHERE id=1").Scan(&invalidPhone)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "invalid stored ciphertext") {
		t.Fatalf("native invalid ciphertext error = %v, want invalid stored ciphertext", err)
	}
	if _, err := direct.Exec(ctx,
		"UPDATE jm_native.jm_people SET phone_cipher=$1 WHERE id=1", phoneCipher); err != nil {
		t.Fatal(err)
	}
}

func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}
