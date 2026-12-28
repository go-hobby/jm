package main

import (
	"context"
	"crypto/tls"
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

	"data-safe/pkg/clickhouse"
	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/httpsecurity"

	dshost "data-safe/host"
)

func startDataSafe(opts options) (*http.Server, error) {
	router := dshost.NewRouter()
	allowed, err := httpsecurity.ParseAllowedSources(os.Getenv("JM_DATASAFE_ALLOWED_CIDRS"))
	if err != nil {
		return nil, fmt.Errorf("invalid JM_DATASAFE_ALLOWED_CIDRS: %w", err)
	}
	var handler http.Handler = router
	if len(allowed) != 0 {
		handler = httpsecurity.RestrictSource(handler, allowed)
	}
	dshost.StartBackground()
	server := &http.Server{
		Addr:              opts.dataSafeListen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	tlsEnabled := opts.dataSafeCert != "" || opts.dataSafeKey != ""
	if tlsEnabled && (opts.dataSafeCert == "" || opts.dataSafeKey == "") {
		return nil, errors.New("both DataSafe TLS certificate and key are required")
	}
	if tlsEnabled {
		pair, err := tls.LoadX509KeyPair(opts.dataSafeCert, opts.dataSafeKey)
		if err != nil {
			return nil, fmt.Errorf("load DataSafe TLS certificate: %w", err)
		}
		server.TLSConfig = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
		go func() {
			if err := server.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("DataSafe management TLS server: %v", err)
			}
		}()
	} else {
		go func() {
			if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("DataSafe management server: %v", err)
			}
		}()
	}
	return server, nil
}

func initializeAudit(ctx context.Context, runner *cluster.Runtime) error {
	dsn := strings.TrimSpace(os.Getenv("JM_SQL_AUDIT_DSN"))
	if dsn == "" && strings.EqualFold(runner.LocalConfigSource(), "datasafe-db") {
		dsn = strings.TrimSpace(os.Getenv("JM_DATASAFE_DSN"))
	}
	storage, err := dshost.LoadSQLAuditStorageSettings()
	if err != nil {
		return errors.New("load SQL audit storage settings: " + err.Error())
	}
	clickHouseConfig := clickhouse.Config{
		Database: storage.Database, Username: storage.Username, Password: storage.Password,
		Timeout: 10 * time.Second,
	}
	if storage.Backend == "clickhouse" {
		clickHouseConfig.URL = storage.URL
	}
	clickhouse.SetRuntimeConfig(clickHouseConfig)
	_ = os.Setenv("JM_AUDIT_RECORD_TECHNICAL_SQL", strconv.FormatBool(storage.RecordTechnicalSQL))
	sqlAuditDSN := ""
	if storage.Backend == "postgresql" {
		sqlAuditDSN = storage.PostgreSQLDSN
		if sqlAuditDSN == "" {
			return errors.New("PostgreSQL SQL audit DSN is empty")
		}
		if dsn == "" {
			dsn = sqlAuditDSN
		}
	}
	if dsn == "" {
		return nil
	}
	var writer *audit.DatabaseWriter
	if sqlAuditDSN != "" {
		writer, err = audit.NewDatabaseWriterWithPostgreSQLAudit(ctx, dsn, sqlAuditDSN)
	} else {
		writer, err = audit.NewDatabaseWriter(ctx, dsn)
	}
	if err != nil {
		return errors.New("initialize SQL audit writer: " + err.Error())
	}
	runner.DBAudit = writer
	return nil
}

type cachedLicenseResult struct {
	err error
}

// cachedLicenseCheck decouples the per-command proxy license guard from the
// actual validation work. Validation runs once at startup and then every
// interval in the background; Check only performs one atomic load.
type cachedLicenseCheck struct {
	check     func() error
	interval  time.Duration
	refreshMu sync.Mutex
	state     atomic.Pointer[cachedLicenseResult]
}

func newCachedLicenseCheck(check func() error, interval time.Duration) *cachedLicenseCheck {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	return &cachedLicenseCheck{check: check, interval: interval}
}

func (c *cachedLicenseCheck) Refresh() error {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	var err error
	if c.check != nil {
		err = c.check()
	}
	c.state.Store(&cachedLicenseResult{err: err})
	return err
}

func (c *cachedLicenseCheck) Check() error {
	if result := c.state.Load(); result != nil {
		return result.err
	}
	return c.Refresh()
}

func (c *cachedLicenseCheck) Run(ctx context.Context) {
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = c.Refresh()
		}
	}
}

func clusterDefaults(confDirectory string) config.Cluster {
	if confDirectory != "" {
		if snapshot, err := config.Load(confDirectory); err == nil {
			return snapshot.Global.Cluster
		}
	}
	enabled := envBool("JM_CLUSTER_ENABLED", false)
	return config.Cluster{
		Enabled: enabled, NodeID: envDefault("JM_NODE_ID", hostname()),
		Redis: os.Getenv("JM_REDIS_ADDR"), ConfigSource: "datasafe-db",
	}
}

func applyDataSafeDSN() error {
	return dshost.ApplyDataSafeDSN()
}

func loadConfiguration(confDirectory string) (*config.Snapshot, error) {
	if err := applyDataSafeDSN(); err != nil {
		return nil, err
	}
	if bootstrap, err := config.LoadBootstrap(confDirectory); err == nil && bootstrap.Cluster.ConfigSource == "datasafe" {
		token := os.Getenv("JM_DATASAFE_TOKEN")
		if token == "" {
			return nil, errors.New("JM_DATASAFE_TOKEN is required for datasafe source")
		}
		files, _, _, err := config.FetchSnapshot(context.Background(), bootstrap.Cluster.DataSafeURL, token, "")
		if err != nil {
			return nil, err
		}
		return config.DecodeFiles(files, &bootstrap.Cluster)
	}
	if dsn := os.Getenv("JM_DATASAFE_DSN"); dsn != "" {
		return config.LoadDataSafeDatabase(context.Background(), dsn, &config.Cluster{ConfigSource: "datasafe-db"})
	}
	return config.Load(confDirectory)
}
