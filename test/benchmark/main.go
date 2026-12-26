// Command benchmark compares one prepared point read on the disposable
// conformance fixture. Warmup, connection opens and prepares are not timed.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func main() {
	raw := flag.String("backend", "", "test backend host:port")
	goAddr := flag.String("proxy", "", "Go proxy host:port")
	java := flag.String("java", "", "optional Java proxy host:port")
	list := flag.String("c", "1,10,50", "concurrency levels")
	runs := flag.Int("n", 3000, "requests per target per level")
	login := flag.String("login", "demo:demo_local_only", "proxy login")
	schema := flag.String("schema", "demo", "logical schema")
	column := flag.String("column", "phone", "encrypted column")
	backendLogin := flag.String("backend-login", "jm:jm_demo", "backend login")
	backendSchema := flag.String("backend-schema", "physical", "physical schema")
	backendColumn := flag.String("backend-column", "phone_cipher", "physical cipher column")
	seed := flag.Bool("seed", false, "insert the encrypted point-read fixture through the Go proxy")
	fixtureID := flag.Int64("id", 1, "fixture row id")
	fixturePhone := flag.String("fixture-phone", "13800138000", "fixture plaintext phone")
	fixtureNote := flag.String("fixture-note", "张三", "fixture plaintext note")
	flag.Parse()
	if *seed {
		if err := seedFixture(*goAddr, *login, *schema, *raw, *backendLogin, *backendSchema, *backendColumn,
			*fixtureID, *fixturePhone, *fixtureNote); err != nil {
			log.Fatal(err)
		}
	}
	fmt.Println("target,clients,queries,qps,p50_us,p95_us,p99_us")
	for _, level := range strings.Split(*list, ",") {
		c, err := strconv.Atoi(level)
		if err != nil || c < 1 || *runs < c {
			log.Fatal("invalid concurrency or sample count")
		}
		for _, target := range []struct{ label, addr string }{{"backend", *raw}, {"java", *java}, {"go", *goAddr}} {
			if target.addr != "" {
				connectLogin, connectSchema, connectColumn := *login, *schema, *column
				if target.label == "backend" {
					connectLogin, connectSchema, connectColumn = *backendLogin, *backendSchema, *backendColumn
				}
				run(target.label, target.addr, connectLogin, connectSchema, connectColumn,
					*fixtureID, *fixturePhone, *fixtureNote, c, *runs)
			}
		}
	}
}

func seedFixture(proxyAddr, login, schema, backendAddr, backendLogin, backendSchema, backendColumn string,
	id int64, phone, note string) error {
	proxy, err := sql.Open("mysql", login+"@tcp("+proxyAddr+")/"+schema+"?timeout=5s&readTimeout=10s&writeTimeout=10s")
	if err != nil {
		return err
	}
	defer proxy.Close()
	ctx := context.Background()
	if _, err := proxy.ExecContext(ctx, "DELETE FROM jm_people WHERE id=?", id); err != nil {
		return fmt.Errorf("delete fixture: %w", err)
	}
	if _, err := proxy.ExecContext(ctx,
		"INSERT INTO jm_people(id,phone,note,email) VALUES(?,?,?,?)",
		id, phone, note, "fixture@example.org"); err != nil {
		return fmt.Errorf("insert fixture through proxy: %w", err)
	}
	backend, err := sql.Open("mysql", backendLogin+"@tcp("+backendAddr+")/"+backendSchema+"?timeout=5s")
	if err != nil {
		return err
	}
	defer backend.Close()
	var cipher string
	if err := backend.QueryRowContext(ctx, "SELECT "+backendColumn+" FROM jm_people WHERE id=?", id).Scan(&cipher); err != nil {
		return fmt.Errorf("read fixture ciphertext: %w", err)
	}
	if cipher == "" || cipher == phone {
		return fmt.Errorf("fixture was not encrypted at rest")
	}
	return nil
}

func run(name, addr, login, schema, col string, id int64, fixturePhone, fixtureNote string, c, n int) {
	db, err := sql.Open("mysql", login+"@tcp("+addr+")/"+schema+"?timeout=5s&readTimeout=10s")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	var ready, done sync.WaitGroup
	ready.Add(c)
	done.Add(c)
	start := make(chan struct{})
	times := make([]time.Duration, n)
	for worker := range c {
		go func() {
			defer done.Done()
			conn, e := db.Conn(ctx)
			if e != nil {
				log.Fatal(e)
			}
			defer conn.Close()
			st, e := conn.PrepareContext(ctx, "select "+col+", note from jm_people where id=?")
			if e != nil {
				log.Fatal(e)
			}
			defer st.Close()
			var phone, note string
			query := func() {
				if err := st.QueryRow(id).Scan(&phone, &note); err != nil {
					log.Fatal(err)
				}
				if name != "backend" && (phone != fixturePhone || note != fixtureNote) {
					log.Fatal(name, " unexpected result")
				}
			}
			for range 20 {
				query()
			}
			ready.Done()
			<-start
			for i := worker; i < n; i += c {
				then := time.Now()
				query()
				times[i] = time.Since(then)
			}
		}()
	}
	ready.Wait()
	t := time.Now()
	close(start)
	done.Wait()
	elapsed := time.Since(t)
	slices.Sort(times)
	fmt.Printf("%s,%d,%d,%.1f,%d,%d,%d\n", name, c, n, float64(n)/elapsed.Seconds(), times[n/2].Microseconds(), times[n*95/100].Microseconds(), times[n*99/100].Microseconds())
}
