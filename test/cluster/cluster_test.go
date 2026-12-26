package cluster_test

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/frontend/mysql"
	_ "github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func eventually(t *testing.T, condition func() bool) {
	t.Helper()
	until := time.Now().Add(6 * time.Second)
	for time.Now().Before(until) {
		if condition() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("condition timed out")
}
func TestTwoNodes(t *testing.T) {
	addr, backend := os.Getenv("JM_TEST_REDIS"), os.Getenv("JM_TEST_BACKEND")
	if addr == "" || backend == "" {
		t.Skip("requires disposable Redis and MariaDB/MySQL")
	}
	ctx := context.Background()
	rc := redis.NewClient(&redis.Options{Addr: addr})
	defer rc.Close()
	const dbFile = "database-encrypt-demo.yaml"
	read := func(file string) string {
		data, e := os.ReadFile("../../example/" + file)
		check(t, e)
		return string(data)
	}
	db := strings.ReplaceAll(read(dbFile), "127.0.0.1:3306", backend)
	write := func(dir, file, body string) { check(t, os.WriteFile(filepath.Join(dir, file), []byte(body), 0600)) }
	var nodes []*cluster.Runtime
	var dirs []string
	var clients []*sql.DB
	var keys []string
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("test-%d-%d", os.Getpid(), i)
		keys = append(keys, "encrypt:node:"+id)
		dir := t.TempDir()
		dirs = append(dirs, dir)
		g := strings.NewReplacer("enabled: false", "enabled: true", "local-1", id, "127.0.0.1:6379", addr, "demo@%=demo,", "demo@%=demo,demo@%=other,").Replace(read("global.yaml"))
		write(dir, "global.yaml", g)
		write(dir, dbFile, db)
		write(dir, "database-encrypt-other.yaml", strings.Replace(db, "databaseName: demo", "databaseName: other", 1))
		r := cluster.New(dir)
		check(t, r.Reload(ctx))
		nodes = append(nodes, r)
		ln, e := net.Listen("tcp", "127.0.0.1:0")
		check(t, e)
		run, cancel := context.WithCancel(ctx)
		finished := make(chan struct{})
		stopped := make(chan error, 1)
		go func() { defer close(finished); r.Run(run) }()
		go func() {
			stopped <- (mysql.Frontend{
				Runtime: r, Drain: 100 * time.Millisecond,
				LicenseCheck: func() error { return nil },
			}).Serve(run, ln)
		}()
		t.Cleanup(func() { r.Drain(); cancel(); <-finished; check(t, <-stopped); r.Close() })
		c, e := sql.Open("mysql", "demo:demo_local_only@tcp("+ln.Addr().String()+")/demo?timeout=3s&readTimeout=5s")
		check(t, e)
		c.SetMaxOpenConns(1)
		clients = append(clients, c)
		t.Cleanup(func() { c.Close() })
		check(t, c.Ping())
	}
	a, b := nodes[0], nodes[1]
	if a.Current.Load().Version != b.Current.Load().Version {
		t.Fatal("node-local ID affected hash")
	}
	eventually(t, func() bool { return rc.Exists(ctx, keys...).Val() == 2 })
	exec := func(i int, q string) { t.Helper(); _, e := clients[i].Exec(q); check(t, e) }
	exec(0, "USE other")
	exec(0, "USE demo")
	exec(0, "DROP TABLE IF EXISTS jm_cluster_check")
	exec(0, "CREATE TABLE jm_cluster_check (id INT)")
	defer func() { clients[0].Exec("DROP TABLE IF EXISTS jm_cluster_check") }()
	stmt, e := clients[1].Prepare("SELECT count(*) FROM jm_cluster_check")
	check(t, e)
	defer stmt.Close()
	before := b.Epoch.Load()
	exec(0, "ALTER TABLE jm_cluster_check ADD n INT")
	eventually(t, func() bool { return b.Epoch.Load() > before })
	var count int
	check(t, stmt.QueryRow().Scan(&count))
	prev := a.Current.Load()
	write(dirs[0], dbFile, "bad: [")
	publish := func() { check(t, rc.Publish(ctx, "encrypt:config:changed", "reload").Err()) }
	publish()
	eventually(t, func() bool { return a.Rejected.Load() > 0 })
	if prev != a.Current.Load() || !a.Serving() {
		t.Fatal("invalid reload discarded live config")
	}
	for _, d := range dirs {
		write(d, dbFile, strings.Replace(db, "maxPoolSize: 20", "maxPoolSize: 15", 1))
	}
	publish()
	eventually(t, func() bool { return a.Reloads.Load() > 0 && b.Reloads.Load() > 0 })
	if a.Current.Load().Version != b.Current.Load().Version || prev == a.Current.Load() {
		t.Fatal("reload did not converge")
	}
	exec(1, "SELECT 1")
	b.Drain()
	w := httptest.NewRecorder()
	b.HTTP().ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil))
	if w.Code != 503 || !a.Serving() {
		t.Fatal(w.Code)
	}
}
