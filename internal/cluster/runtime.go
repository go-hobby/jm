// Package cluster publishes validated file snapshots and coordinates optional
// Redis-backed node leases and statement invalidation.
package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/backend"
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/engine"
	"github.com/redis/go-redis/v9"
)

const ddlTopic = "encrypt:ddl:invalidate"
const configTopic = "encrypt:config:changed"

type State struct {
	*config.Snapshot
	Pools map[string]*backend.Pool
}
type Runtime struct {
	totalNanos                                        atomic.Uint64
	required                                          string
	Current                                           atomic.Pointer[State]
	Ready, draining                                   atomic.Bool
	Epoch, Queries, Failures, Reloads, Rejected, Hits atomic.Uint64
	Active                                            atomic.Int64
	Latency                                           [6]atomic.Uint64
	LicenseRejected                                   atomic.Uint64
	Audit                                             *audit.Reporter
	DBAudit                                           *audit.DatabaseWriter
	dir                                               string
	redis                                             *redis.Client
	localCluster                                      config.Cluster
	remoteETag                                        string
	reloadMu                                          sync.Mutex
	licenseCheck                                      func() error
}

func New(dir string) *Runtime {
	r := &Runtime{dir: dir}
	if global, err := config.LoadBootstrap(dir); err == nil {
		r.localCluster = global.Cluster
	}
	return r
}
func NewWithCluster(dir string, local config.Cluster) *Runtime {
	return &Runtime{dir: dir, localCluster: local}
}
func (r *Runtime) Drain()        { r.draining.Store(true) }
func (r *Runtime) Serving() bool { return r.Ready.Load() && !r.draining.Load() }
func (r *Runtime) LocalConfigSource() string {
	return r.localCluster.ConfigSource
}

func (r *Runtime) SetLicenseCheck(check func() error) {
	r.licenseCheck = check
}

func (r *Runtime) licenseError() error {
	if r.licenseCheck == nil {
		return nil
	}
	return r.licenseCheck()
}

func (r *Runtime) RecordSQL(record audit.SQLRecord) {
	if r.DBAudit != nil {
		r.DBAudit.RecordSQL(record)
	}
}

func (r *Runtime) SQLAuditEnabled() bool {
	return r != nil && r.DBAudit != nil
}

func (r *Runtime) EncryptionAuditEnabled() bool {
	return r != nil && (r.Audit != nil || r.DBAudit != nil)
}

func (r *Runtime) RecordEncryption(username, clientIP string, db *config.Database, plan *engine.Plan, pairs []engine.ValuePair) {
	if plan == nil || plan.Operation == "DECRYPT" {
		// Recovery records capture the write-time plaintext/ciphertext pair.
		// Decrypting a value for SELECT must not create a second record.
		return
	}
	if r.Audit != nil {
		writeCounts := make(map[*config.Column]int, len(pairs))
		for _, pair := range pairs {
			if pair.Column != nil && pair.Column.Codec != nil {
				writeCounts[pair.Column]++
			}
		}
		if len(writeCounts) != 0 {
			r.Audit.Record(db, plan, writeCounts)
		}
	}
	if r.DBAudit == nil {
		return
	}
	operation := "ENCRYPT"
	now := time.Now().UTC()
	seen := make(map[string]bool, len(pairs))
	for _, pair := range pairs {
		column := pair.Column
		if column == nil || column.Codec == nil || pair.Cipher == "" {
			continue
		}
		digest := sha256.Sum256([]byte(pair.Cipher))
		valueHash := hex.EncodeToString(digest[:])
		dedup := column.Physical + "\x00" + pair.PrimaryKey + "\x00" + valueHash
		if seen[dedup] {
			continue
		}
		seen[dedup] = true
		r.DBAudit.RecordEncryption(audit.EncryptionRecord{
			Timestamp: now, Username: username, ClientIP: clientIP, DatabaseName: db.Name, SchemaName: db.Source.Schema,
			TableName: plan.Table, LogicalColumn: column.Name, PhysicalColumn: column.Physical,
			Algorithm: column.Codec.Type, AlgorithmID: column.Codec.ID,
			Operation: operation, ValueCount: 1,
			PrimaryKey: pair.PrimaryKey, PlainValue: pair.Plain, CipherValue: pair.Cipher, ValueHash: valueHash,
		})
	}
}
func (s *State) check(ctx context.Context) error {
	for name, p := range s.Pools {
		if s.DB[name].Source.Type == "postgres" {
			if err := s.checkPostgres(ctx, name, p); err != nil {
				return err
			}
			continue
		}
		c, err := p.Acquire(ctx)
		if err != nil {
			return fmt.Errorf("backend unavailable for %s", name)
		}
		s.DB[name].MariaDB = strings.Contains(strings.ToLower(c.GetServerVersion()), "mariadb")
		step := uint64(1)
		if increment, incrementErr := c.Execute("SELECT @@auto_increment_increment"); incrementErr == nil {
			if len(increment.Values) != 0 && len(increment.Values[0]) != 0 {
				if parsed, parseErr := strconv.ParseUint(string(increment.Values[0][0].AsString()), 10, 64); parseErr == nil && parsed > 0 {
					step = parsed
				}
			}
			increment.Close()
		}
		s.DB[name].AutoIncrement = step
		listed, listErr := c.Execute("SHOW TABLES")
		if listErr == nil {
			listed.Close()
		}
		err = listErr
		if err == nil {
			for tableName, table := range s.DB[name].Tables {
				schema := strings.ReplaceAll(s.DB[name].Source.Schema, "'", "''")
				object := strings.ReplaceAll(tableName, "'", "''")
				query := fmt.Sprintf("SELECT COLUMN_NAME FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA='%s' AND TABLE_NAME='%s' AND CONSTRAINT_NAME='PRIMARY' ORDER BY ORDINAL_POSITION", schema, object)
				primary, queryErr := c.Execute(query)
				if queryErr != nil {
					err = fmt.Errorf("primary metadata for %s.%s: %w", name, tableName, queryErr)
					break
				}
				table.Primary = table.Primary[:0]
				for row := range primary.Values {
					if column, valueErr := primary.GetString(row, 0); valueErr == nil {
						// Result strings can reference the client's reusable packet
						// buffer. A following metadata query must not overwrite an
						// earlier table's primary-key definition.
						table.Primary = append(table.Primary, strings.Clone(column))
					}
				}
				primary.Close()
			}
		}
		p.Release(c, err == nil)
		if err != nil {
			return fmt.Errorf("metadata unavailable for %s: %w", name, err)
		}
	}
	return nil
}

func (s *State) checkPostgres(ctx context.Context, name string, p *backend.Pool) error {
	c, err := p.AcquirePostgres(ctx)
	if err != nil {
		return fmt.Errorf("backend unavailable for %s: %w", name, err)
	}
	db := s.DB[name]
	db.MariaDB = false
	db.AutoIncrement = 1
	rows, err := c.QueryRows(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema = $1", db.Source.Schema)
	if err != nil {
		p.ReleasePostgres(c, false)
		return fmt.Errorf("metadata unavailable for %s: %w", name, err)
	}
	for rows.Next() {
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		rows.Close()
		p.ReleasePostgres(c, false)
		return fmt.Errorf("metadata unavailable for %s: %w", name, rowsErr)
	}
	rows.Close()
	for tableName, table := range db.Tables {
		primaryRows, queryErr := c.QueryRows(ctx, `
			SELECT a.attname
			FROM pg_catalog.pg_index i
			JOIN pg_catalog.pg_class c ON c.oid = i.indrelid
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord) ON TRUE
			JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.attnum
			WHERE i.indisprimary AND n.nspname = $1 AND c.relname = $2
			ORDER BY k.ord`, db.Source.Schema, tableName)
		if queryErr != nil {
			p.ReleasePostgres(c, false)
			return fmt.Errorf("primary metadata for %s.%s: %w", name, tableName, queryErr)
		}
		table.Primary = table.Primary[:0]
		for primaryRows.Next() {
			var column string
			if scanErr := primaryRows.Scan(&column); scanErr != nil {
				primaryRows.Close()
				p.ReleasePostgres(c, false)
				return fmt.Errorf("primary metadata for %s.%s: %w", name, tableName, scanErr)
			}
			table.Primary = append(table.Primary, column)
		}
		if queryErr = primaryRows.Err(); queryErr != nil {
			primaryRows.Close()
			p.ReleasePostgres(c, false)
			return fmt.Errorf("primary metadata for %s.%s: %w", name, tableName, queryErr)
		}
		primaryRows.Close()
	}
	p.ReleasePostgres(c, true)
	return nil
}
func (s *State) close() {
	for _, p := range s.Pools {
		p.Close()
	}
}

func (r *Runtime) readSnapshot(ctx context.Context) (*config.Snapshot, string, error) {
	source := strings.ToLower(strings.TrimSpace(r.localCluster.ConfigSource))
	if source == "datasafe-db" {
		snapshot, err := config.LoadDataSafeDatabase(ctx, os.Getenv("JM_DATASAFE_DSN"), &r.localCluster)
		return snapshot, "", err
	}
	if source == "datasafe" {
		token := os.Getenv("JM_DATASAFE_TOKEN")
		if token == "" {
			return nil, "", errors.New("JM_DATASAFE_TOKEN is required for datasafe source")
		}
		files, etag, notModified, err := config.FetchSnapshot(ctx, r.localCluster.DataSafeURL, token, r.remoteETag)
		if err != nil {
			return nil, "", err
		}
		if notModified {
			return nil, "", nil
		}
		snapshot, err := config.DecodeFiles(files, &r.localCluster)
		return snapshot, etag, err
	}
	snapshot, err := config.Load(r.dir)
	return snapshot, "", err
}

func (r *Runtime) Reload(ctx context.Context) error {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	cfg, etag, err := r.readSnapshot(ctx)
	if err != nil {
		return err
	}
	if cfg == nil {
		return nil
	}
	prev := r.Current.Load()
	if prev != nil {
		if prev.Global.Cluster != cfg.Global.Cluster {
			return errors.New("cluster settings require restart")
		}
		if prev.Version == cfg.Version {
			if etag != "" {
				r.remoteETag = etag
			}
			return nil
		}
	}
	next := &State{cfg, map[string]*backend.Pool{}}
	for name, db := range cfg.DB {
		next.Pools[name] = backend.New(db.Source)
	}
	if err = next.check(ctx); err != nil {
		next.close()
		return err
	}
	if prev == nil && cfg.Global.Cluster.Enabled {
		r.redis = redis.NewClient(&redis.Options{Addr: cfg.Global.Cluster.Redis, Password: os.Getenv("JM_REDIS_PASSWORD"), DialTimeout: 2 * time.Second, MaxRetries: -1})
	}
	r.Current.Store(next)
	if prev != nil {
		prev.close()
		r.Reloads.Add(1)
	}
	if etag != "" {
		r.remoteETag = etag
	}
	r.Ready.Store(r.compatible(ctx, next.Version))
	log.Printf("loaded configuration %s", cfg.Version[:12])
	return nil
}

// Operators may pin a published revision during file distribution.
// Keep the last known decision when Redis is temporarily unreachable.
func (r *Runtime) compatible(ctx context.Context, version string) bool {
	if r.redis == nil {
		return true
	}
	required, err := r.redis.Get(ctx, "encrypt:config:version").Result()
	if errors.Is(err, redis.Nil) {
		r.required = ""
	} else if err == nil {
		r.required = required
	}
	return r.required == "" || r.required == version
}

func (r *Runtime) Invalidate(db string) {
	r.Epoch.Add(1)
	if r.redis != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if r.redis.Publish(ctx, ddlTopic, db).Err() != nil {
			log.Print("DDL notification failed")
		}
	}
}
func (r *Runtime) Run(ctx context.Context) {
	var events <-chan *redis.Message
	var key string
	if r.redis != nil {
		key = "encrypt:node:" + r.Current.Load().Global.Cluster.NodeID
		sub := r.redis.Subscribe(ctx, ddlTopic, configTopic)
		events = sub.Channel()
		defer sub.Close()
		defer func() {
			c, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			r.redis.Del(c, key)
		}()
	}
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	reloadFile := strings.TrimSpace(os.Getenv("JM_PROXY_RELOAD_FILE"))
	var markerTicker *time.Ticker
	var marker <-chan time.Time
	var lastMarker string
	if reloadFile != "" {
		markerTicker = time.NewTicker(200 * time.Millisecond)
		marker = markerTicker.C
		defer markerTicker.Stop()
		if data, err := os.ReadFile(reloadFile); err == nil {
			lastMarker = string(data)
		}
	}
	for {
		if r.redis != nil {
			status := fmt.Sprintf("%s:%t", r.Current.Load().Version, r.Serving())
			if r.redis.Set(ctx, key, status, 12*time.Second).Err() != nil && ctx.Err() == nil {
				log.Print("node heartbeat failed")
			}
		}
		reloadNow := false
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if msg.Channel == ddlTopic {
				r.Epoch.Add(1)
				continue
			}
			reloadNow = true
		case <-tick.C:
			reloadNow = true
		case <-marker:
			data, err := os.ReadFile(reloadFile)
			if err != nil || len(data) == 0 || string(data) == lastMarker {
				continue
			}
			lastMarker = string(data)
			reloadNow = true
		}
		if !reloadNow {
			continue
		}
		if err := r.Reload(ctx); err != nil {
			r.Rejected.Add(1)
			log.Printf("retaining current snapshot: %v", err)
		}
		s := r.Current.Load()
		// When every slot is busy avoid starving active sessions for a probe.
		ok := true
		for name, p := range s.Pools {
			if p.Used() >= s.DB[name].Source.Max {
				continue
			}
			if s.DB[name].Source.Type == "postgres" {
				c, err := p.AcquirePostgres(ctx)
				if err != nil {
					ok = false
					break
				}
				p.ReleasePostgres(c, true)
				continue
			}
			c, err := p.Acquire(ctx)
			if err != nil {
				ok = false
				break
			}
			p.Release(c, true)
		}
		r.Ready.Store(ok && r.compatible(ctx, s.Version))
	}
}
func (r *Runtime) Close() {
	if s := r.Current.Load(); s != nil {
		s.close()
	}
	if r.redis != nil {
		r.redis.Close()
	}
}

var limits = []time.Duration{time.Millisecond, 5 * time.Millisecond, 10 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond, time.Second}

func (r *Runtime) Observe(d time.Duration) {
	r.Queries.Add(1)
	r.totalNanos.Add(uint64(d))
	for i, b := range limits {
		if d <= b {
			r.Latency[i].Add(1)
		}
	}
}
func (r *Runtime) HTTP() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/livez", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !r.Serving() {
			http.Error(w, "unavailable", 503)
			return
		}
		if err := r.licenseError(); err != nil {
			http.Error(w, "license invalid: "+err.Error(), 503)
			return
		}
		fmt.Fprintln(w, "ready")
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		fmt.Fprintf(w, "jm_ddl_epoch %d\n", r.Epoch.Load())
		licenseValid := 1
		if err := r.licenseError(); err != nil {
			licenseValid = 0
		}
		fmt.Fprintf(w, "jm_license_valid %d\njm_license_rejections_total %d\n", licenseValid, r.LicenseRejected.Load())
		fmt.Fprintf(w, "jm_queries_total %d\njm_errors_total %d\njm_connections %d\njm_reloads_total %d\njm_reload_errors_total %d\njm_statement_hits_total %d\n", r.Queries.Load(), r.Failures.Load(), r.Active.Load(), r.Reloads.Load(), r.Rejected.Load(), r.Hits.Load())
		if r.Audit != nil {
			fmt.Fprintf(w, "jm_audit_dropped_total %d\n", r.Audit.Dropped.Load())
		}
		if r.DBAudit != nil {
			fmt.Fprintf(w, "jm_database_audit_dropped_total %d\n", r.DBAudit.Dropped.Load())
			fmt.Fprintf(w, "jm_database_audit_spooled_total %d\n", r.DBAudit.Spooled.Load())
			fmt.Fprintf(w, "jm_database_audit_suppressed_technical_total %d\n", r.DBAudit.SuppressedTechnical.Load())
			fmt.Fprintf(w, "jm_database_audit_spool_queue_depth %d\n", r.DBAudit.SpoolQueueDepth())
			fmt.Fprintf(w, "jm_database_audit_queue_depth %d\n", r.DBAudit.QueueDepth())
		}
		fmt.Fprintf(w, "# TYPE jm_query_seconds histogram\njm_query_seconds_sum %g\n", float64(r.totalNanos.Load())/1e9)
		for i, b := range limits {
			fmt.Fprintf(w, "jm_query_seconds_bucket{le=\"%g\"} %d\n", b.Seconds(), r.Latency[i].Load())
		}
		fmt.Fprintf(w, "jm_query_seconds_bucket{le=\"+Inf\"} %d\njm_query_seconds_count %d\n", r.Queries.Load(), r.Queries.Load())
		if s := r.Current.Load(); s != nil {
			for name, p := range s.Pools {
				fmt.Fprintf(w, "jm_pool_used{database=%q} %d\n", name, p.Used())
				fmt.Fprintf(w, "jm_pool_max{database=%q} %d\n", name, p.Max())
			}
		}
	})
	return mux
}
