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
	"time"

	jmassets "github.com/go-hobby/jm"
	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/httpsecurity"
	mysqldriver "github.com/go-sql-driver/mysql"

	dsbackup "data-safe/app/backup"
	dscommon "data-safe/app/common"
	"data-safe/app/global/variable"
	dsmodel "data-safe/app/model"
	"data-safe/route"
	dsgorm "data-safe/utils/gorm"
)

func startDataSafe(opts options) (*http.Server, error) {
	router := route.InitApiRouterWithPrefix(jmassets.DataSafeSPA, "datasafe-spa")
	allowed, err := httpsecurity.ParseAllowedSources(os.Getenv("JM_DATASAFE_ALLOWED_CIDRS"))
	if err != nil {
		return nil, fmt.Errorf("invalid JM_DATASAFE_ALLOWED_CIDRS: %w", err)
	}
	var handler http.Handler = router
	if len(allowed) != 0 {
		handler = httpsecurity.RestrictSource(handler, allowed)
	}
	dsbackup.StartScheduler()
	dsmodel.RecoverInterruptedTasks()
	dscommon.StartLicenseOnlineValidation(dscommon.LicenseOnlineValidationInterval)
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
	if dsn == "" {
		return nil
	}
	writer, err := audit.NewDatabaseWriter(ctx, dsn)
	if err != nil {
		return errors.New("initialize SQL audit writer: " + err.Error())
	}
	runner.DBAudit = writer
	return nil
}

func clusterDefaults(confDirectory string) config.Cluster {
	if confDirectory != "" {
		if snapshot, err := config.Load(confDirectory); err == nil {
			return snapshot.Global.Cluster
		}
	}
	enabled, _ := strconv.ParseBool(os.Getenv("JM_CLUSTER_ENABLED"))
	return config.Cluster{
		Enabled: enabled, NodeID: envDefault("JM_NODE_ID", hostname()),
		Redis: os.Getenv("JM_REDIS_ADDR"), ConfigSource: "datasafe-db",
	}
}

func applyDataSafeDSN() error {
	_ = os.Setenv("JM_NATIVE_CONFIG_SOURCE", "1")
	if os.Getenv("JM_DATASAFE_DSN") != "" {
		return nil
	}
	conf := variable.Conf
	if conf["username"] == "" || conf["hostname"] == "" || conf["dbname"] == "" {
		return nil
	}
	port := conf["port"]
	if port == "" {
		port = "3306"
	}
	dsn := dsgorm.BuildMysqlDSN(
		conf["username"], conf["password"], conf["hostname"], port, conf["dbname"], "5s",
		conf["mysql_tls_ca_file"], conf["mysql_tls_version"],
	)
	mysqlConfig, err := mysqldriver.ParseDSN(dsn)
	if err != nil {
		return fmt.Errorf("build DataSafe DSN: %w", err)
	}
	mysqlConfig.Timeout = 5 * time.Second
	mysqlConfig.ReadTimeout = 5 * time.Second
	mysqlConfig.WriteTimeout = 5 * time.Second
	if mysqlConfig.Params == nil {
		mysqlConfig.Params = make(map[string]string)
	}
	mysqlConfig.Params["charset"] = "utf8mb4"
	dsn, err = dsgorm.EnsureMysqlTLS(mysqlConfig.FormatDSN())
	if err != nil {
		return err
	}
	if err := os.Setenv("JM_DATASAFE_DSN", dsn); err != nil {
		return err
	}
	_ = os.Setenv("JM_AUDIT_SPOOL_DIR", envDefault("JM_AUDIT_SPOOL_DIR", "/tmp/jm-audit-spool"))
	if os.Getenv("SRUN_PROXY_RELOAD_MODE") == "" {
		_ = os.Setenv("SRUN_PROXY_RELOAD_MODE", "container")
	}
	reloadFile := envDefault("JM_PROXY_RELOAD_FILE", "/tmp/jm-proxy-reload")
	_ = os.Setenv("JM_PROXY_RELOAD_FILE", reloadFile)
	_ = os.Setenv("SRUN_PROXY_RELOAD_FILE", reloadFile)
	return nil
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
