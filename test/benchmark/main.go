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
	flag.Parse()
	fmt.Println("target,clients,queries,qps,p50_us,p95_us,p99_us")
	for _, level := range strings.Split(*list, ",") {
		c, err := strconv.Atoi(level)
		if err != nil || c < 1 || *runs < c {
			log.Fatal("invalid concurrency or sample count")
		}
		for _, target := range []struct{ label, addr string }{{"backend", *raw}, {"java", *java}, {"go", *goAddr}} {
			if target.addr != "" {
				run(target.label, target.addr, c, *runs)
			}
		}
	}
}
func run(name, addr string, c, n int) {
	login, schema, col := "demo:demo_local_only", "demo", "phone"
	if name == "backend" {
		login, schema, col = "jm:jm_demo", "physical", "phone_cipher"
	}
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
				if err := st.QueryRow(1).Scan(&phone, &note); err != nil {
					log.Fatal(err)
				}
				if name != "backend" && (phone != "13800138000" || note != "张三") {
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
