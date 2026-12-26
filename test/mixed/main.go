// Command mixed drives a production-ratio encrypted read/write workload
// through a disposable jm proxy connection at a configurable target QPS.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

const (
	defaultSeedRows   = 4000
	defaultDeletePool = 1000
	insertBaseID      = int64(100_000_000)
	deleteBaseID      = int64(50_000_000)
)

type options struct {
	dsn          string
	duration     time.Duration
	workers      int
	rate         int
	readWeight   int
	insertWeight int
	updateWeight int
	deleteWeight int
	seedRows     int
	deletePool   int
	seedOnly     bool
}

type operation int

const (
	opRead operation = iota
	opInsert
	opUpdate
	opDelete
)

type workerStats struct {
	operations uint64
	failures   uint64
	reads      uint64
	inserts    uint64
	updates    uint64
	deletes    uint64
	hist       histogram
}

func main() {
	var opts options
	flag.StringVar(&opts.dsn, "dsn", "", "proxy DSN, for example soak:pass@tcp(127.0.0.1:13323)/soak")
	flag.DurationVar(&opts.duration, "duration", 10*time.Minute, "measured load duration")
	flag.IntVar(&opts.workers, "workers", 64, "concurrent workers")
	flag.IntVar(&opts.rate, "rate", 8000, "target total operations per second (0 = unlimited)")
	flag.IntVar(&opts.readWeight, "read-weight", 85, "percentage of encrypted SELECT operations")
	flag.IntVar(&opts.insertWeight, "insert-weight", 10, "percentage of encrypted INSERT operations")
	flag.IntVar(&opts.updateWeight, "update-weight", 3, "percentage of encrypted UPDATE operations")
	flag.IntVar(&opts.deleteWeight, "delete-weight", 2, "percentage of DELETE operations")
	flag.IntVar(&opts.seedRows, "seed-rows", defaultSeedRows, "deterministic rows used by SELECT and UPDATE")
	flag.IntVar(&opts.deletePool, "delete-pool", defaultDeletePool, "deterministic rows used by DELETE")
	flag.BoolVar(&opts.seedOnly, "seed-only", false, "seed deterministic rows and exit")
	flag.Parse()

	weightSum := opts.readWeight + opts.insertWeight + opts.updateWeight + opts.deleteWeight
	if opts.dsn == "" || opts.workers < 1 || opts.duration < time.Second || opts.rate < 0 ||
		opts.readWeight < 0 || opts.insertWeight < 0 || opts.updateWeight < 0 || opts.deleteWeight < 0 ||
		weightSum <= 0 || opts.seedRows < 1 || opts.deletePool < 1 {
		flag.Usage()
		os.Exit(2)
	}

	db, err := sql.Open("mysql", opts.dsn)
	if err != nil {
		fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(opts.workers + 8)
	db.SetMaxIdleConns(opts.workers + 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		fatal(err)
	}
	if opts.seedOnly {
		start := time.Now()
		seeded, err := seed(ctx, db, opts)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("seeded=%d duration=%s\n", seeded, time.Since(start).Round(time.Millisecond))
		return
	}

	pacer := newPacer(opts.rate)
	ready := &sync.WaitGroup{}
	ready.Add(opts.workers)
	startCh := make(chan struct{})
	results := make([]workerStats, opts.workers)
	var wg sync.WaitGroup
	var fatalOnce sync.Once
	var fatalErr error
	fail := func(err error) {
		fatalOnce.Do(func() {
			fatalErr = err
			cancel()
		})
	}
	loadCtx, loadCancel := context.WithCancel(ctx)
	defer loadCancel()
	var insertCounter atomic.Int64
	for worker := 0; worker < opts.workers; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			stats, err := runWorker(loadCtx, db, id, opts, pacer, &insertCounter, ready, startCh)
			if err != nil {
				fail(err)
				return
			}
			results[id] = stats
		}(worker)
	}
	ready.Wait()
	if fatalErr != nil {
		close(startCh)
		wg.Wait()
		fatal(fatalErr)
	}
	started := time.Now()
	if pacer != nil {
		pacer.start = started
	}
	close(startCh)
	timer := time.AfterFunc(opts.duration, loadCancel)
	wg.Wait()
	timer.Stop()
	elapsed := time.Since(started)
	if fatalErr != nil {
		fatal(fatalErr)
	}

	var total workerStats
	for index := range results {
		stats := &results[index]
		total.operations += stats.operations
		total.failures += stats.failures
		total.reads += stats.reads
		total.inserts += stats.inserts
		total.updates += stats.updates
		total.deletes += stats.deletes
		total.hist.merge(&stats.hist)
	}
	fmt.Printf("duration=%s workers=%d target_qps=%d operations=%d failures=%d qps=%.1f p50_us=%d p95_us=%d p99_us=%d reads=%d inserts=%d updates=%d deletes=%d\n",
		elapsed.Round(time.Millisecond), opts.workers, opts.rate, total.operations, total.failures,
		float64(total.operations)/elapsed.Seconds(),
		total.hist.percentile(50), total.hist.percentile(95), total.hist.percentile(99),
		total.reads, total.inserts, total.updates, total.deletes)
	if total.failures != 0 {
		os.Exit(1)
	}
}

func runWorker(ctx context.Context, db *sql.DB, id int, opts options, p *pacer, insertCounter *atomic.Int64, ready *sync.WaitGroup, startCh <-chan struct{}) (workerStats, error) {
	preparedReady := false
	defer func() {
		if !preparedReady {
			ready.Done()
		}
	}()
	conn, err := db.Conn(ctx)
	if err != nil {
		return workerStats{}, err
	}
	defer conn.Close()
	selectStmt, err := conn.PrepareContext(ctx, "SELECT phone,note FROM jm_people WHERE id=?")
	if err != nil {
		return workerStats{}, err
	}
	defer selectStmt.Close()
	insertStmt, err := conn.PrepareContext(ctx, "INSERT INTO jm_people(id,phone,note,email) VALUES(?,?,?,?)")
	if err != nil {
		return workerStats{}, err
	}
	defer insertStmt.Close()
	updateStmt, err := conn.PrepareContext(ctx, "UPDATE jm_people SET phone=?,note=? WHERE id=?")
	if err != nil {
		return workerStats{}, err
	}
	defer updateStmt.Close()
	deleteStmt, err := conn.PrepareContext(ctx, "DELETE FROM jm_people WHERE id=?")
	if err != nil {
		return workerStats{}, err
	}
	defer deleteStmt.Close()
	preparedReady = true
	ready.Done()

	select {
	case <-startCh:
	case <-ctx.Done():
		return workerStats{}, nil
	}
	weightSum := opts.readWeight + opts.insertWeight + opts.updateWeight + opts.deleteWeight
	seed := int64(uint64(time.Now().UnixNano()) ^ uint64(id+1)*0x9e3779b97f4a7c15)
	rng := rand.New(rand.NewSource(seed))
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	var stats workerStats
	for ctx.Err() == nil {
		if !p.wait(ctx, timer) {
			break
		}
		op := pickOperation(rng, opts, weightSum)
		start := time.Now()
		var err error
		switch op {
		case opRead:
			var gotPhone, gotNote string
			rowID := int64(1 + rng.Intn(opts.seedRows))
			err = selectStmt.QueryRowContext(ctx, rowID).Scan(&gotPhone, &gotNote)
			if err == nil && (gotPhone != phoneForID(rowID) || gotNote != noteForID(rowID)) {
				err = fmt.Errorf("unexpected decrypted value for id %d", rowID)
			}
		case opInsert:
			rowID := insertBaseID + insertCounter.Add(1)
			_, err = insertStmt.ExecContext(ctx, rowID, phoneForID(rowID), noteForID(rowID), emailForID(rowID))
		case opUpdate:
			rowID := int64(1 + rng.Intn(opts.seedRows))
			_, err = updateStmt.ExecContext(ctx, phoneForID(rowID), noteForID(rowID), rowID)
		case opDelete:
			rowID := deleteBaseID + int64(rng.Intn(opts.deletePool))
			_, err = deleteStmt.ExecContext(ctx, rowID)
		}
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			stats.failures++
			time.Sleep(5 * time.Millisecond)
			continue
		}
		stats.operations++
		switch op {
		case opRead:
			stats.reads++
		case opInsert:
			stats.inserts++
		case opUpdate:
			stats.updates++
		case opDelete:
			stats.deletes++
		}
		stats.hist.record(time.Since(start))
	}
	return stats, nil
}

func pickOperation(rng *rand.Rand, opts options, total int) operation {
	value := rng.Intn(total)
	switch {
	case value < opts.readWeight:
		return opRead
	case value < opts.readWeight+opts.insertWeight:
		return opInsert
	case value < opts.readWeight+opts.insertWeight+opts.updateWeight:
		return opUpdate
	default:
		return opDelete
	}
}

type pacer struct {
	interval int64
	start    time.Time
	next     atomic.Int64
}

func newPacer(rate int) *pacer {
	if rate <= 0 {
		return nil
	}
	return &pacer{interval: int64(time.Second) / int64(rate)}
}

func (p *pacer) wait(ctx context.Context, timer *time.Timer) bool {
	if p == nil {
		return ctx.Err() == nil
	}
	slot := p.next.Add(p.interval) - p.interval
	wait := time.Until(p.start.Add(time.Duration(slot)))
	if wait <= 0 {
		return ctx.Err() == nil
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(wait)
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func seed(ctx context.Context, db *sql.DB, opts options) (int, error) {
	total := opts.seedRows + opts.deletePool
	workers := 16
	if workers > total {
		workers = total
	}
	type idRange struct{ start, end int }
	ranges := make([]idRange, 0, workers)
	per := (total + workers - 1) / workers
	for start := 0; start < total; start += per {
		end := start + per
		if end > total {
			end = total
		}
		ranges = append(ranges, idRange{start: start, end: end})
	}
	var wg sync.WaitGroup
	var count atomic.Int64
	errCh := make(chan error, len(ranges))
	for _, item := range ranges {
		wg.Add(1)
		go func(item idRange) {
			defer wg.Done()
			conn, err := db.Conn(ctx)
			if err != nil {
				errCh <- err
				return
			}
			defer conn.Close()
			stmt, err := conn.PrepareContext(ctx, "INSERT INTO jm_people(id,phone,note,email) VALUES(?,?,?,?)")
			if err != nil {
				errCh <- err
				return
			}
			defer stmt.Close()
			for index := item.start; index < item.end; index++ {
				id := int64(index + 1)
				if index >= opts.seedRows {
					id = deleteBaseID + int64(index-opts.seedRows)
				}
				if _, err := stmt.ExecContext(ctx, id, phoneForID(id), noteForID(id), emailForID(id)); err != nil {
					errCh <- err
					return
				}
				count.Add(1)
			}
		}(item)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			return 0, err
		}
	}
	return int(count.Load()), nil
}

func phoneForID(id int64) string { return fmt.Sprintf("199%08d", id%100000000) }
func noteForID(id int64) string  { return fmt.Sprintf("note-%d", id) }
func emailForID(id int64) string { return fmt.Sprintf("u%d@example.org", id) }

type histogram struct {
	under      [2000]uint64 // 0..1999 us
	tenUS      [1800]uint64 // 2000..19999 us in 10 us buckets
	hundredUS  [1800]uint64 // 20000..199999 us in 100 us buckets
	millis     [1800]uint64 // 200000..1999999 us in 1 ms buckets
	overflow   uint64
	count      uint64
	totalNanos uint64
	maxNanos   uint64
}

func (h *histogram) record(duration time.Duration) {
	nanos := duration.Nanoseconds()
	if nanos < 0 {
		nanos = 0
	}
	h.count++
	h.totalNanos += uint64(nanos)
	if uint64(nanos) > h.maxNanos {
		h.maxNanos = uint64(nanos)
	}
	us := nanos / 1000
	switch {
	case us < 2000:
		h.under[us]++
	case us < 20000:
		h.tenUS[(us-2000)/10]++
	case us < 200000:
		h.hundredUS[(us-20000)/100]++
	case us < 2000000:
		h.millis[(us-200000)/1000]++
	default:
		h.overflow++
	}
}

func (h *histogram) merge(other *histogram) {
	h.count += other.count
	h.totalNanos += other.totalNanos
	if other.maxNanos > h.maxNanos {
		h.maxNanos = other.maxNanos
	}
	h.overflow += other.overflow
	for i := range h.under {
		h.under[i] += other.under[i]
	}
	for i := range h.tenUS {
		h.tenUS[i] += other.tenUS[i]
	}
	for i := range h.hundredUS {
		h.hundredUS[i] += other.hundredUS[i]
	}
	for i := range h.millis {
		h.millis[i] += other.millis[i]
	}
}

func (h *histogram) percentile(percent int) int64 {
	if h.count == 0 {
		return 0
	}
	target := uint64(float64(h.count) * float64(percent) / 100)
	if target == 0 {
		target = 1
	}
	var cumulative uint64
	for index, value := range h.under {
		cumulative += value
		if cumulative >= target {
			return int64(index)
		}
	}
	for index, value := range h.tenUS {
		cumulative += value
		if cumulative >= target {
			return int64(2000 + index*10 + 5)
		}
	}
	for index, value := range h.hundredUS {
		cumulative += value
		if cumulative >= target {
			return int64(20000 + index*100 + 50)
		}
	}
	for index, value := range h.millis {
		cumulative += value
		if cumulative >= target {
			return int64(200000 + index*1000 + 500)
		}
	}
	return 2_000_000
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "mixed workload:", err)
	os.Exit(1)
}
