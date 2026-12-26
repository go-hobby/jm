// Command sqlbench measures individual SQL statement types through a proxy.
// Setup, warmup and cleanup are excluded from the reported latency.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

const (
	insertBaseID = 1_000_000
	batchBaseID  = 2_000_000
)

type options struct {
	dsn        string
	label      string
	workloads  string
	workers    int
	operations int
	rounds     int
	batch      int
	warmup     int
	timeout    time.Duration
}

func main() {
	var opts options
	flag.StringVar(&opts.dsn, "dsn", "", "proxy DSN for the demo schema")
	flag.StringVar(&opts.label, "label", "jm", "target label in CSV output")
	flag.StringVar(&opts.workloads, "workloads", "select_pk,select_eq,select_mask,select_count,select_like,select_like_legacy,insert,insert_batch,update,delete,tx_rollback", "comma-separated workloads")
	flag.IntVar(&opts.workers, "workers", 4, "concurrent workers")
	flag.IntVar(&opts.operations, "operations", 2000, "measured operations per workload and round")
	flag.IntVar(&opts.rounds, "rounds", 3, "measured rounds per workload")
	flag.IntVar(&opts.batch, "batch", 10, "rows per batch insert")
	flag.IntVar(&opts.warmup, "warmup", 20, "warmup operations per worker")
	flag.DurationVar(&opts.timeout, "timeout", 2*time.Minute, "timeout per workload round")
	flag.Parse()
	if opts.dsn == "" || opts.workers < 1 || opts.operations < opts.workers ||
		opts.rounds < 1 || opts.batch < 1 || opts.warmup < 0 || opts.timeout <= 0 {
		flag.Usage()
		os.Exit(2)
	}

	db, err := sql.Open("mysql", opts.dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(opts.workers + 4)
	db.SetMaxIdleConns(opts.workers + 4)
	if err := db.Ping(); err != nil {
		log.Fatal(err)
	}

	known := map[string]bool{
		"select_pk": true, "select_eq": true, "select_mask": true, "select_count": true,
		"select_like": true, "select_like_legacy": true,
		"insert": true, "insert_batch": true, "update": true, "delete": true, "tx_rollback": true,
	}
	for _, workload := range splitList(opts.workloads) {
		if !known[workload] {
			log.Fatalf("unknown workload %q", workload)
		}
	}

	failures := uint64(0)
	for round := 1; round <= opts.rounds; round++ {
		for _, workload := range splitList(opts.workloads) {
			result, err := runRound(db, opts, workload, round)
			if err != nil {
				log.Fatalf("%s %s round %d: %v", opts.label, workload, round, err)
			}
			failures += result.failures
			fmt.Printf("%s,%s,%d,%d,%d,%d,%.1f,%.1f,%d,%d,%d,%d\n",
				opts.label, workload, round, result.statements, result.rows, opts.workers,
				result.qps, result.rowsPerSecond, result.p50, result.p95, result.p99, result.failures)
		}
	}
	if failures != 0 {
		os.Exit(1)
	}
}

type result struct {
	statements    int
	rows          int
	qps           float64
	rowsPerSecond float64
	p50           int64
	p95           int64
	p99           int64
	failures      uint64
}

func runRound(db *sql.DB, opts options, workload string, round int) (result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), opts.timeout)
	defer cancel()
	if err := cleanup(ctx, db); err != nil {
		return result{}, fmt.Errorf("cleanup before round: %w", err)
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if err := cleanup(cleanupCtx, db); err != nil {
			fmt.Fprintf(os.Stderr, "warning: cleanup after %s round %d: %v\n", workload, round, err)
		}
	}()
	switch workload {
	case "select_pk":
		return runSelectPK(ctx, db, opts)
	case "select_eq":
		return runSelectEquality(ctx, db, opts)
	case "select_mask":
		return runSelectMask(ctx, db, opts)
	case "select_count":
		return runSelectCount(ctx, db, opts)
	case "select_like":
		return runSelectLike(ctx, db, opts, "phone")
	case "select_like_legacy":
		return runSelectLike(ctx, db, opts, "phone@@@")
	case "insert":
		return runInsert(ctx, db, opts)
	case "insert_batch":
		return runBatchInsert(ctx, db, opts)
	case "update":
		return runUpdate(ctx, db, opts)
	case "delete":
		return runDelete(ctx, db, opts)
	case "tx_rollback":
		return runTransactionRollback(ctx, db, opts)
	default:
		return result{}, fmt.Errorf("unsupported workload %q", workload)
	}
}

func runSelectPK(ctx context.Context, db *sql.DB, opts options) (result, error) {
	if err := seedRows(ctx, db, 1, int64(opts.workers)); err != nil {
		return result{}, err
	}
	return measure(ctx, db, opts, opts.operations, opts.operations, opts.warmup,
		func(ctx context.Context, conn *sql.Conn, worker int) (func(int) error, func(), error) {
			stmt, err := conn.PrepareContext(ctx, "SELECT phone,note FROM jm_people WHERE id=?")
			if err != nil {
				return nil, nil, err
			}
			id := int64(worker + 1)
			phone := phoneForID(id)
			note := noteForID(id)
			return func(int) error {
				var gotPhone, gotNote string
				if err := stmt.QueryRowContext(ctx, id).Scan(&gotPhone, &gotNote); err != nil {
					return err
				}
				if gotPhone != phone || gotNote != note {
					return fmt.Errorf("unexpected decrypted value for id %d", id)
				}
				return nil
			}, func() { _ = stmt.Close() }, nil
		})
}

func runSelectEquality(ctx context.Context, db *sql.DB, opts options) (result, error) {
	if err := seedRows(ctx, db, 1, int64(opts.workers)); err != nil {
		return result{}, err
	}
	return measure(ctx, db, opts, opts.operations, opts.operations, opts.warmup,
		func(ctx context.Context, conn *sql.Conn, worker int) (func(int) error, func(), error) {
			stmt, err := conn.PrepareContext(ctx, "SELECT id,phone,note FROM jm_people WHERE phone=?")
			if err != nil {
				return nil, nil, err
			}
			id := int64(worker + 1)
			phone := phoneForID(id)
			note := noteForID(id)
			return func(int) error {
				var gotID int64
				var gotPhone, gotNote string
				if err := stmt.QueryRowContext(ctx, phone).Scan(&gotID, &gotPhone, &gotNote); err != nil {
					return err
				}
				if gotID != id || gotPhone != phone || gotNote != note {
					return fmt.Errorf("unexpected encrypted equality result for id %d", id)
				}
				return nil
			}, func() { _ = stmt.Close() }, nil
		})
}

func runSelectMask(ctx context.Context, db *sql.DB, opts options) (result, error) {
	if err := seedRows(ctx, db, 1, int64(opts.workers)); err != nil {
		return result{}, err
	}
	return measure(ctx, db, opts, opts.operations, opts.operations, opts.warmup,
		func(ctx context.Context, conn *sql.Conn, worker int) (func(int) error, func(), error) {
			stmt, err := conn.PrepareContext(ctx, "SELECT email FROM jm_people WHERE id=?")
			if err != nil {
				return nil, nil, err
			}
			id := int64(worker + 1)
			expected := maskedEmailForID(id)
			return func(int) error {
				var got string
				if err := stmt.QueryRowContext(ctx, id).Scan(&got); err != nil {
					return err
				}
				if got != expected {
					return fmt.Errorf("unexpected masked value %q, want %q", got, expected)
				}
				return nil
			}, func() { _ = stmt.Close() }, nil
		})
}

func runSelectCount(ctx context.Context, db *sql.DB, opts options) (result, error) {
	if err := seedRows(ctx, db, 1, int64(opts.workers)); err != nil {
		return result{}, err
	}
	return measure(ctx, db, opts, opts.operations, opts.operations, opts.warmup,
		func(ctx context.Context, conn *sql.Conn, _ int) (func(int) error, func(), error) {
			stmt, err := conn.PrepareContext(ctx, "SELECT COUNT(*) FROM jm_people WHERE id BETWEEN ? AND ?")
			if err != nil {
				return nil, nil, err
			}
			return func(int) error {
				var count int64
				if err := stmt.QueryRowContext(ctx, 1, opts.workers).Scan(&count); err != nil {
					return err
				}
				if count != int64(opts.workers) {
					return fmt.Errorf("unexpected count %d", count)
				}
				return nil
			}, func() { _ = stmt.Close() }, nil
		})
}

func runSelectLike(ctx context.Context, db *sql.DB, opts options, column string) (result, error) {
	if err := seedRows(ctx, db, 1, int64(opts.workers)); err != nil {
		return result{}, err
	}
	return measure(ctx, db, opts, opts.operations, opts.operations, opts.warmup,
		func(ctx context.Context, conn *sql.Conn, worker int) (func(int) error, func(), error) {
			stmt, err := conn.PrepareContext(ctx, "SELECT id,phone,note FROM jm_people WHERE `"+column+"` LIKE ?")
			if err != nil {
				return nil, nil, err
			}
			id := int64(worker + 1)
			phone := phoneForID(id)
			note := noteForID(id)
			pattern := phone + "%"
			return func(int) error {
				var gotID int64
				var gotPhone, gotNote string
				if err := stmt.QueryRowContext(ctx, pattern).Scan(&gotID, &gotPhone, &gotNote); err != nil {
					return err
				}
				if gotID != id || gotPhone != phone || gotNote != note {
					return fmt.Errorf("unexpected LIKE result for id %d", id)
				}
				return nil
			}, func() { _ = stmt.Close() }, nil
		})
}

func runInsert(ctx context.Context, db *sql.DB, opts options) (result, error) {
	totalRows := opts.operations + opts.workers*opts.warmup
	measured, err := measure(ctx, db, opts, opts.operations, opts.operations, opts.warmup,
		func(ctx context.Context, conn *sql.Conn, worker int) (func(int) error, func(), error) {
			stmt, err := conn.PrepareContext(ctx, "INSERT INTO jm_people(id,phone,note,email) VALUES(?,?,?,?)")
			if err != nil {
				return nil, nil, err
			}
			return func(index int) error {
				id := insertBaseID + int64(index)
				if index < 0 {
					warmup := -index - 1
					id = insertBaseID + int64(opts.operations+worker*opts.warmup+warmup)
				}
				rows, err := stmt.ExecContext(ctx, id, phoneForID(id), noteForID(id), emailForID(id))
				if err != nil {
					return err
				}
				if affected, err := rows.RowsAffected(); err != nil || affected != 1 {
					return fmt.Errorf("insert affected %d rows, error %v", affected, err)
				}
				return nil
			}, func() { _ = stmt.Close() }, nil
		})
	if err != nil {
		return result{}, err
	}
	if measured.failures == 0 {
		count, err := countRange(ctx, db, insertBaseID, insertBaseID+int64(totalRows)-1)
		if err != nil {
			return result{}, err
		}
		if count != int64(totalRows) {
			return result{}, fmt.Errorf("insert rows at rest = %d, want %d", count, totalRows)
		}
		if err := verifyRow(ctx, db, insertBaseID); err != nil {
			return result{}, err
		}
	}
	return measured, nil
}

func runBatchInsert(ctx context.Context, db *sql.DB, opts options) (result, error) {
	statements := (opts.operations + opts.batch - 1) / opts.batch
	warmupStatements := opts.warmup / opts.batch
	if warmupStatements < 1 {
		warmupStatements = 1
	}
	rows := statements * opts.batch
	totalRows := rows + opts.workers*warmupStatements*opts.batch
	measured, err := measure(ctx, db, opts, statements, rows, warmupStatements,
		func(ctx context.Context, conn *sql.Conn, worker int) (func(int) error, func(), error) {
			placeholders := make([]string, opts.batch)
			for index := range placeholders {
				placeholders[index] = "(?,?,?,?)"
			}
			query := "INSERT INTO jm_people(id,phone,note,email) VALUES " + strings.Join(placeholders, ",")
			stmt, err := conn.PrepareContext(ctx, query)
			if err != nil {
				return nil, nil, err
			}
			return func(index int) error {
				batchIndex := index
				if index < 0 {
					warmup := -index - 1
					batchIndex = statements + worker*warmupStatements + warmup
				}
				args := make([]any, 0, opts.batch*4)
				for row := 0; row < opts.batch; row++ {
					id := batchBaseID + int64(batchIndex*opts.batch+row)
					args = append(args, id, phoneForID(id), noteForID(id), emailForID(id))
				}
				result, err := stmt.ExecContext(ctx, args...)
				if err != nil {
					return err
				}
				if affected, err := result.RowsAffected(); err != nil || affected != int64(opts.batch) {
					return fmt.Errorf("batch insert affected %d rows, error %v", affected, err)
				}
				return nil
			}, func() { _ = stmt.Close() }, nil
		})
	if err != nil {
		return result{}, err
	}
	if measured.failures == 0 {
		count, err := countRange(ctx, db, batchBaseID, batchBaseID+int64(totalRows)-1)
		if err != nil {
			return result{}, err
		}
		if count != int64(totalRows) {
			return result{}, fmt.Errorf("batch rows at rest = %d, want %d", count, totalRows)
		}
		if err := verifyRow(ctx, db, batchBaseID); err != nil {
			return result{}, err
		}
	}
	return measured, nil
}

func runUpdate(ctx context.Context, db *sql.DB, opts options) (result, error) {
	if err := seedRows(ctx, db, 1, int64(opts.workers)); err != nil {
		return result{}, err
	}
	measured, err := measure(ctx, db, opts, opts.operations, opts.operations, opts.warmup,
		func(ctx context.Context, conn *sql.Conn, worker int) (func(int) error, func(), error) {
			stmt, err := conn.PrepareContext(ctx, "UPDATE jm_people SET phone=?,note=? WHERE id=?")
			if err != nil {
				return nil, nil, err
			}
			id := int64(worker + 1)
			phone := phoneForID(id)
			sequence := 0
			return func(index int) error {
				note := "更新A"
				if sequence%2 != 0 {
					note = "更新B"
				}
				sequence++
				result, err := stmt.ExecContext(ctx, phone, note, id)
				if err != nil {
					return err
				}
				if affected, err := result.RowsAffected(); err != nil || affected != 1 {
					return fmt.Errorf("update affected %d rows, error %v", affected, err)
				}
				return nil
			}, func() { _ = stmt.Close() }, nil
		})
	if err != nil {
		return result{}, err
	}
	if measured.failures == 0 {
		for worker := 0; worker < opts.workers; worker++ {
			id := int64(worker + 1)
			var phone, note string
			if err := db.QueryRowContext(ctx, "SELECT phone,note FROM jm_people WHERE id=?", id).Scan(&phone, &note); err != nil {
				return result{}, err
			}
			if phone != phoneForID(id) || (note != "更新A" && note != "更新B") {
				return result{}, fmt.Errorf("unexpected updated row for id %d", id)
			}
		}
	}
	return measured, nil
}

func runDelete(ctx context.Context, db *sql.DB, opts options) (result, error) {
	totalRows := opts.operations + opts.workers*opts.warmup
	if err := seedRows(ctx, db, 1, int64(totalRows)); err != nil {
		return result{}, err
	}
	measured, err := measure(ctx, db, opts, opts.operations, opts.operations, opts.warmup,
		func(ctx context.Context, conn *sql.Conn, worker int) (func(int) error, func(), error) {
			stmt, err := conn.PrepareContext(ctx, "DELETE FROM jm_people WHERE id=?")
			if err != nil {
				return nil, nil, err
			}
			return func(index int) error {
				id := int64(index + 1)
				if index < 0 {
					warmup := -index - 1
					id = int64(opts.operations + worker*opts.warmup + warmup + 1)
				}
				result, err := stmt.ExecContext(ctx, id)
				if err != nil {
					return err
				}
				if affected, err := result.RowsAffected(); err != nil || affected != 1 {
					return fmt.Errorf("delete affected %d rows, error %v", affected, err)
				}
				return nil
			}, func() { _ = stmt.Close() }, nil
		})
	if err != nil {
		return result{}, err
	}
	if measured.failures == 0 {
		count, err := countRange(ctx, db, 1, int64(totalRows))
		if err != nil {
			return result{}, err
		}
		if count != 0 {
			return result{}, fmt.Errorf("deleted rows remaining = %d", count)
		}
	}
	return measured, nil
}

func runTransactionRollback(ctx context.Context, db *sql.DB, opts options) (result, error) {
	if err := seedRows(ctx, db, 1, int64(opts.workers)); err != nil {
		return result{}, err
	}
	measured, err := measure(ctx, db, opts, opts.operations, opts.operations, opts.warmup,
		func(ctx context.Context, conn *sql.Conn, worker int) (func(int) error, func(), error) {
			id := int64(worker + 1)
			phone := phoneForID(id)
			return func(index int) error {
				step := index
				if step < 0 {
					step = -step - 1
				}
				tempNote := fmt.Sprintf("回滚%d", step)
				tx, err := conn.BeginTx(ctx, nil)
				if err != nil {
					return err
				}
				defer func() { _ = tx.Rollback() }()
				if _, err := tx.ExecContext(ctx, "UPDATE jm_people SET note=? WHERE id=?", tempNote, id); err != nil {
					return err
				}
				var gotPhone, gotNote string
				if err := tx.QueryRowContext(ctx, "SELECT phone,note FROM jm_people WHERE id=?", id).Scan(&gotPhone, &gotNote); err != nil {
					return err
				}
				if gotPhone != phone || gotNote != tempNote {
					return fmt.Errorf("transaction visibility mismatch")
				}
				return tx.Rollback()
			}, func() {}, nil
		})
	if err != nil {
		return result{}, err
	}
	if measured.failures == 0 {
		for worker := 0; worker < opts.workers; worker++ {
			id := int64(worker + 1)
			var phone, note string
			if err := db.QueryRowContext(ctx, "SELECT phone,note FROM jm_people WHERE id=?", id).Scan(&phone, &note); err != nil {
				return result{}, err
			}
			if phone != phoneForID(id) || note != noteForID(id) {
				return result{}, fmt.Errorf("rollback did not restore id %d", id)
			}
		}
	}
	return measured, nil
}

func measure(
	ctx context.Context,
	db *sql.DB,
	opts options,
	statements int,
	rows int,
	warmupPerWorker int,
	prepare func(context.Context, *sql.Conn, int) (func(int) error, func(), error),
) (result, error) {
	times := make([]time.Duration, statements)
	var failures atomic.Uint64
	var firstErr sync.Once
	var errText string
	var setupFailed atomic.Bool
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	ready.Add(opts.workers)
	done.Add(opts.workers)
	fail := func(err error) {
		failures.Add(1)
		firstErr.Do(func() { errText = err.Error() })
	}
	for worker := 0; worker < opts.workers; worker++ {
		go func(worker int) {
			defer done.Done()
			conn, err := db.Conn(ctx)
			if err != nil {
				setupFailed.Store(true)
				fail(err)
				ready.Done()
				return
			}
			defer conn.Close()
			run, closeFn, err := prepare(ctx, conn, worker)
			if err != nil {
				setupFailed.Store(true)
				fail(err)
				ready.Done()
				return
			}
			defer closeFn()
			for warmup := 0; warmup < warmupPerWorker; warmup++ {
				if err := run(-1 - warmup); err != nil {
					setupFailed.Store(true)
					fail(fmt.Errorf("warmup: %w", err))
					ready.Done()
					return
				}
			}
			ready.Done()
			<-start
			if setupFailed.Load() {
				return
			}
			for index := worker; index < statements; index += opts.workers {
				if ctx.Err() != nil {
					fail(ctx.Err())
					return
				}
				then := time.Now()
				err := run(index)
				times[index] = time.Since(then)
				if err != nil {
					fail(err)
				}
			}
		}(worker)
	}
	ready.Wait()
	then := time.Now()
	close(start)
	done.Wait()
	elapsed := time.Since(then)
	if setupFailed.Load() {
		return result{}, fmt.Errorf("setup failed: %s", errText)
	}
	slices.Sort(times)
	percentile := func(value int) int64 {
		index := len(times) * value / 100
		if index >= len(times) {
			index = len(times) - 1
		}
		return times[index].Microseconds()
	}
	return result{
		statements:    statements,
		rows:          rows,
		qps:           float64(statements) / elapsed.Seconds(),
		rowsPerSecond: float64(rows) / elapsed.Seconds(),
		p50:           percentile(50),
		p95:           percentile(95),
		p99:           percentile(99),
		failures:      failures.Load(),
	}, nil
}

func phoneForID(id int64) string { return fmt.Sprintf("138%08d", id%100000000) }
func noteForID(id int64) string  { return fmt.Sprintf("测试%d", id) }
func emailForID(id int64) string { return fmt.Sprintf("user%d@example.org", id) }
func maskedEmailForID(id int64) string {
	return strings.Repeat("*", len(fmt.Sprintf("user%d", id))) + "@example.org"
}

func seedRows(ctx context.Context, db *sql.DB, first, last int64) error {
	stmt, err := db.PrepareContext(ctx, "INSERT INTO jm_people(id,phone,note,email) VALUES(?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id := first; id <= last; id++ {
		if _, err := stmt.ExecContext(ctx, id, phoneForID(id), noteForID(id), emailForID(id)); err != nil {
			return err
		}
	}
	return nil
}

func countRange(ctx context.Context, db *sql.DB, first, last int64) (int64, error) {
	var count int64
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM jm_people WHERE id BETWEEN ? AND ?", first, last).Scan(&count)
	return count, err
}

func verifyRow(ctx context.Context, db *sql.DB, id int64) error {
	var phone, note, email string
	if err := db.QueryRowContext(ctx, "SELECT phone,note,email FROM jm_people WHERE id=?", id).Scan(&phone, &note, &email); err != nil {
		return err
	}
	if phone != phoneForID(id) || note != noteForID(id) || email != maskedEmailForID(id) {
		return fmt.Errorf("unexpected decrypted row for id %d", id)
	}
	return nil
}

func cleanup(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, "DELETE FROM jm_people WHERE id >= 0")
	return err
}

func splitList(value string) []string {
	var result []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			result = append(result, item)
		}
	}
	return result
}
