// Command soak runs mixed encrypted reads, writes, transactions and DDL
// through a disposable jm proxy connection.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func main() {
	dsn := flag.String("dsn", "", "proxy DSN, for example demo:demo_local_only@tcp(127.0.0.1:13307)/demo")
	duration := flag.Duration("duration", 20*time.Second, "test duration")
	workers := flag.Int("workers", 16, "concurrent workers")
	pause := flag.Duration("pause", 0, "delay after each completed operation")
	ddl := flag.Bool("ddl", false, "run maintenance-window encrypted-table add/drop column cycles")
	skipMetadata := flag.Bool("skip-metadata", false, "exclude information_schema reads for cross-proxy comparisons")
	flag.Parse()
	if *dsn == "" || *workers < 1 || *duration < time.Second {
		flag.Usage()
		os.Exit(2)
	}
	db, err := sql.Open("mysql", *dsn)
	if err != nil {
		panic(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(*workers + 4)
	db.SetMaxIdleConns(*workers + 4)
	ctx, cancel := context.WithTimeout(context.Background(), *duration)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		panic(err)
	}
	var operations, failures atomic.Uint64
	var ddlPause atomic.Bool
	var active atomic.Int64
	var latenciesMu sync.Mutex
	var latencies []time.Duration
	var workerGroup sync.WaitGroup
	start := time.Now()
	for worker := 0; worker < *workers; worker++ {
		workerGroup.Add(1)
		go func(id int) {
			defer workerGroup.Done()
			runWorker(ctx, db, id, *pause, *skipMetadata, &operations, &failures, &latenciesMu, &latencies, &ddlPause, &active)
		}(worker)
	}
	if *ddl {
		workerGroup.Add(1)
		go func() {
			defer workerGroup.Done()
			runDDL(ctx, db, &failures, &ddlPause, &active)
		}()
	}
	workerGroup.Wait()
	elapsed := time.Since(start)
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	percentile := func(value int) time.Duration {
		if len(latencies) == 0 {
			return 0
		}
		index := len(latencies) * value / 100
		if index >= len(latencies) {
			index = len(latencies) - 1
		}
		return latencies[index]
	}
	fmt.Printf("duration=%s workers=%d operations=%d failures=%d qps=%.1f p50_us=%d p95_us=%d p99_us=%d\n",
		elapsed.Round(time.Millisecond), *workers, operations.Load(), failures.Load(),
		float64(operations.Load())/elapsed.Seconds(),
		percentile(50).Microseconds(), percentile(95).Microseconds(), percentile(99).Microseconds())
	if failures.Load() != 0 {
		os.Exit(1)
	}
}

func runWorker(ctx context.Context, db *sql.DB, worker int, pause time.Duration, skipMetadata bool, operations, failures *atomic.Uint64, mu *sync.Mutex, latencies *[]time.Duration, ddlPause *atomic.Bool, active *atomic.Int64) {
	id := 900000 + worker
	phone := fmt.Sprintf("199%08d", worker)
	statement, err := db.PrepareContext(ctx, "SELECT phone,note FROM jm_people WHERE id=?")
	if err != nil {
		failures.Add(1)
		fmt.Fprintf(os.Stderr, "worker %d prepare failed: %v\n", worker, err)
		return
	}
	defer statement.Close()
	if _, err := db.ExecContext(context.Background(), "DELETE FROM jm_people WHERE id=?", id); err != nil {
		failures.Add(1)
		fmt.Fprintf(os.Stderr, "worker %d delete setup failed: %v\n", worker, err)
		return
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO jm_people(id,phone,note,email) VALUES(?,?,?,?)", id, phone, "混合负载", "soak@test"); err != nil {
		failures.Add(1)
		fmt.Fprintf(os.Stderr, "worker %d insert setup failed: %v\n", worker, err)
		return
	}
	defer db.Exec("DELETE FROM jm_people WHERE id=?", id)
	iteration := 0
	operationCount := 5
	if skipMetadata {
		operationCount = 4
	}
	for ctx.Err() == nil {
		if ddlPause.Load() {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		active.Add(1)
		if ddlPause.Load() {
			active.Add(-1)
			continue
		}
		start := time.Now()
		var err error
		switch iteration % operationCount {
		case 0, 1:
			var gotPhone, gotNote string
			err = statement.QueryRowContext(ctx, id).Scan(&gotPhone, &gotNote)
			if err == nil && (gotPhone != phone || gotNote != "混合负载") {
				err = fmt.Errorf("unexpected decrypted value: %s/%s", gotPhone, gotNote)
			}
		case 2:
			_, err = db.ExecContext(ctx, "UPDATE jm_people SET phone=?, note=? WHERE id=?", phone, "混合负载", id)
		case 3:
			tx, beginErr := db.BeginTx(ctx, nil)
			if beginErr != nil {
				err = beginErr
				break
			}
			_, err = tx.ExecContext(ctx, "UPDATE jm_people SET note=? WHERE id=?", "待回滚", id)
			if err == nil {
				var gotPhone, gotNote string
				err = tx.QueryRowContext(ctx, "SELECT phone,note FROM jm_people WHERE id=?", id).Scan(&gotPhone, &gotNote)
				if err == nil && gotNote != "待回滚" {
					err = fmt.Errorf("transaction visibility mismatch")
				}
			}
			_ = tx.Rollback()
		case 4:
			rows, queryErr := db.QueryContext(ctx, "SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA='demo' AND TABLE_NAME='jm_people'")
			err = queryErr
			if err == nil {
				for rows.Next() {
				}
				if closeErr := rows.Close(); err == nil {
					err = closeErr
				}
			}
		}
		if err != nil {
			if ctx.Err() == nil {
				failures.Add(1)
			}
		} else {
			operations.Add(1)
			mu.Lock()
			*latencies = append(*latencies, time.Since(start))
			mu.Unlock()
		}
		active.Add(-1)
		iteration++
		if pause > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(pause):
			}
		}
	}
}

func runDDL(ctx context.Context, db *sql.DB, failures *atomic.Uint64, ddlPause *atomic.Bool, active *atomic.Int64) {
	for ctx.Err() == nil {
		// Production DDL needs a brief exclusive metadata lock. Stop starting
		// new work, wait for every in-flight operation and transaction to drain,
		// run ADD/DROP, then resume.
		ddlPause.Store(true)
		for active.Load() != 0 && ctx.Err() == nil {
			time.Sleep(time.Millisecond)
		}
		if ctx.Err() != nil {
			ddlPause.Store(false)
			return
		}
		if _, err := db.ExecContext(ctx, "ALTER TABLE jm_people ADD COLUMN soak_tmp INT"); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			if ctx.Err() == nil {
				failures.Add(1)
			}
		}
		select {
		case <-ctx.Done():
			ddlPause.Store(false)
			_, _ = db.Exec("ALTER TABLE jm_people DROP COLUMN soak_tmp")
			return
		case <-time.After(100 * time.Millisecond):
		}
		if _, err := db.ExecContext(ctx, "ALTER TABLE jm_people DROP COLUMN soak_tmp"); err != nil && !strings.Contains(strings.ToLower(err.Error()), "check that column") {
			if ctx.Err() == nil {
				failures.Add(1)
			}
		}
		ddlPause.Store(false)
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}
