package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/frontend/mysql"
	postgresfrontend "github.com/go-hobby/jm/internal/frontend/postgres"

	dscommon "data-safe/app/common"
	"data-safe/app/tlsmanager"
	dshost "data-safe/host"
)

type options struct {
	mode           string
	conf           string
	listen         string
	listenHost     string
	health         string
	dataSafeListen string
	dataSafeCert   string
	dataSafeKey    string
	drain          time.Duration
	check          bool
	cert           string
	key            string
	tlsAllowPlain  bool
	frontendMinTLS string
	database       string
	table          string
	backup         string
	backupKeyFile  string
	backupOldKeys  string
	input          string
	output         string
	batch          int
	force          bool
	version        bool
}

func main() {
	var opts options
	flag.StringVar(&opts.mode, "mode", "server", "server, plan, migrate, verify, restore, rotate-audit-key, migrate-audit-schema, decrypt-audit-value, migrate-sql-audit-clickhouse, migrate-control-db, backup-encrypt, or backup-decrypt")
	flag.StringVar(&opts.conf, "conf", "", "optional proxy bootstrap directory")
	flag.StringVar(&opts.listen, "listen", "", "optional MySQL proxy address; overrides the configured proxy port")
	flag.StringVar(&opts.listenHost, "listen-host", envDefault("JM_PROXY_LISTEN_HOST", "127.0.0.1"), "MySQL proxy listen host when -listen is not set")
	flag.StringVar(&opts.health, "health", "127.0.0.1:9307", "proxy health and metrics address")
	flag.StringVar(&opts.dataSafeListen, "datasafe-listen", envDefault("JM_DATASAFE_LISTEN", ":8089"), "DataSafe management address")
	flag.StringVar(&opts.dataSafeCert, "datasafe-tls-cert", envDefault("JM_DATASAFE_TLS_CERT", ""), "DataSafe management TLS certificate chain")
	flag.StringVar(&opts.dataSafeKey, "datasafe-tls-key", envDefault("JM_DATASAFE_TLS_KEY", ""), "DataSafe management TLS private key")
	flag.DurationVar(&opts.drain, "drain", 30*time.Second, "connection drain timeout")
	flag.BoolVar(&opts.check, "check", false, "validate configuration and exit")
	flag.StringVar(&opts.cert, "tls-cert", "", "deprecated; 3307 TLS certificate is configured in DataSafe")
	flag.StringVar(&opts.key, "tls-key", "", "deprecated; 3307 TLS private key is configured in DataSafe")
	flag.BoolVar(&opts.tlsAllowPlain, "tls-allow-plaintext", false, "deprecated; 3307 plaintext policy is configured in DataSafe")
	flag.StringVar(&opts.database, "database", "", "migration logical database filter")
	flag.StringVar(&opts.table, "table", "", "migration table filter")
	flag.StringVar(&opts.backup, "backup", "", "migration backup JSONL path")
	flag.StringVar(&opts.backupKeyFile, "backup-key-file", envDefault("JM_BACKUP_KEY_FILE", "/etc/jm/backup.key"), "backup master key file")
	flag.StringVar(&opts.backupOldKeys, "backup-old-key-files", envDefault("JM_BACKUP_OLD_KEY_FILES", ""), "comma-separated previous backup master key files")
	flag.StringVar(&opts.input, "input", "-", "backup encryption input file, or - for stdin")
	flag.StringVar(&opts.output, "output", "-", "backup encryption output file, or - for stdout")
	flag.IntVar(&opts.batch, "batch", 200, "migration rows per transaction")
	flag.BoolVar(&opts.force, "force", false, "force restore despite concurrent changes")
	flag.BoolVar(&opts.version, "version", false, "print installation package version and exit")
	flag.Parse()
	if opts.version {
		fmt.Printf("jm %s\n", packageVersion())
		return
	}
	mode := strings.ToLower(opts.mode)
	if mode != "backup-encrypt" && mode != "backup-decrypt" && mode != "decrypt-audit-value" && mode != "migrate-control-db" {
		dshost.Initialize()
	}
	var err error
	switch mode {
	case "plan", "migrate", "verify", "restore":
		if licenseErr := dshost.ValidateLicense(); licenseErr != nil {
			err = fmt.Errorf("license validation failed: %w", licenseErr)
		} else {
			err = runMigration(opts)
		}
	case "backup-encrypt":
		err = runBackupEncrypt(opts)
	case "backup-decrypt":
		err = runBackupDecrypt(opts)
	case "rotate-audit-key":
		err = runAuditKeyRotation()
	case "migrate-audit-schema":
		err = runMigrateAuditSchema()
	case "migrate-sql-audit-clickhouse":
		if licenseErr := dshost.ValidateLicense(); licenseErr != nil {
			err = fmt.Errorf("license validation failed: %w", licenseErr)
		} else {
			err = runClickHouseAuditBackfill(opts)
		}
	case "migrate-control-db":
		err = runControlDBMigration(opts.batch)
	case "decrypt-audit-value":
		err = runDecryptAuditValue()
	default:
		err = runUnified(opts)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func packageVersion() string {
	return dshost.Version()
}

func resolveListenAddress(opts options, runner *cluster.Runtime) (string, error) {
	if value := strings.TrimSpace(opts.listen); value != "" {
		if _, _, err := net.SplitHostPort(value); err != nil {
			return "", fmt.Errorf("invalid -listen address %q: %w", value, err)
		}
		return value, nil
	}
	host := strings.TrimSpace(opts.listenHost)
	if host == "" {
		host = "127.0.0.1"
	}
	port := 3307
	if runner != nil {
		if state := runner.Current.Load(); state != nil && state.Snapshot != nil {
			if raw := strings.TrimSpace(state.Global.Props["proxy-port"]); raw != "" {
				parsed, err := strconv.Atoi(raw)
				if err != nil || parsed < 1 || parsed > 65535 {
					return "", fmt.Errorf("invalid proxy-port setting %q", raw)
				}
				port = parsed
			}
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func runUnified(opts options) error {
	if err := applyDataSafeDSN(); err != nil {
		return err
	}
	tlsSettings, err := dshost.LoadTLSRuntimeSettings()
	if err != nil {
		return err
	}
	opts.frontendMinTLS = tlsSettings.FrontendMinVersion
	opts.cert = tlsSettings.FrontendCert
	opts.key = tlsSettings.FrontendKey
	opts.tlsAllowPlain = tlsSettings.FrontendAllowPlaintext
	if opts.cert == "" {
		opts.tlsAllowPlain = true
	}
	var security *tls.Config
	if opts.cert != "" || opts.key != "" {
		pair, loadErr := tls.LoadX509KeyPair(opts.cert, opts.key)
		if loadErr != nil {
			return fmt.Errorf("load frontend TLS certificate: %w", loadErr)
		}
		minVersion, versionErr := tlsmanager.MinTLSVersion(opts.frontendMinTLS)
		if versionErr != nil {
			return versionErr
		}
		security = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: minVersion}
	}
	if opts.check {
		snapshot, err := loadConfiguration(opts.conf)
		if err == nil {
			if licenseErr := dshost.ValidateLicense(); licenseErr != nil {
				return fmt.Errorf("license validation failed: %w", licenseErr)
			}
			log.Printf("configuration and license OK %s", snapshot.Version)
		}
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dscommon.SetProcessRestart(func() {
		log.Printf("graceful process restart requested from DataSafe")
		stop()
	})
	localCluster := clusterDefaults(opts.conf)
	runner := cluster.NewWithCluster(opts.conf, localCluster)
	if err := runner.Reload(ctx); err != nil {
		return err
	}
	licenseGuard := newCachedLicenseCheck(dshost.ValidateLicense, 5*time.Second)
	runner.SetLicenseCheck(licenseGuard.Check)
	go licenseGuard.Run(ctx)
	if err := licenseGuard.Refresh(); err != nil {
		log.Printf("license invalid: %v; MySQL proxy will reject connections until a valid license is configured", err)
	} else {
		log.Printf("license valid")
	}
	defer runner.Close()
	listenAddress, err := resolveListenAddress(opts, runner)
	if err != nil {
		return err
	}
	registerBatchTaskExecutor(runner)
	if err := initializeAudit(ctx, runner); err != nil {
		return err
	}
	if runner.DBAudit != nil {
		defer runner.DBAudit.Close()
	}
	dshost.SetProxyPort(listenAddress)
	management, err := startDataSafe(opts)
	if err != nil {
		return err
	}
	defer management.Close()
	endpoint := strings.TrimSpace(os.Getenv("JM_AUDIT_URL"))
	key := strings.TrimSpace(os.Getenv("JM_AUDIT_SIGN_KEY"))
	if endpoint == "" {
		endpoint = dataSafeReportEndpointTLS(opts.dataSafeListen, opts.dataSafeCert != "" && opts.dataSafeKey != "")
		key = dshost.ReportSignKey()
	}
	if endpoint != "" {
		if key == "" {
			return errors.New("missing JM_AUDIT_SIGN_KEY")
		}
		runner.Audit = audit.New(endpoint, key)
		defer runner.Audit.Close()
	}
	ln, err := net.Listen("tcp", listenAddress)
	if err != nil {
		return err
	}
	defer ln.Close()
	healthListener, err := net.Listen("tcp", opts.health)
	if err != nil {
		return err
	}
	defer healthListener.Close()
	healthServer := http.Server{Handler: runner.HTTP(), ReadHeaderTimeout: 5 * time.Second}
	defer healthServer.Close()
	go func() {
		if serveErr := healthServer.Serve(healthListener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			log.Print(serveErr)
			stop()
		}
	}()
	pollDone := make(chan struct{})
	go func() {
		runner.Run(ctx)
		close(pollDone)
	}()
	go func() {
		<-ctx.Done()
		runner.Drain()
	}()
	managementScheme := "http"
	if opts.dataSafeCert != "" && opts.dataSafeKey != "" {
		managementScheme = "https"
	}
	log.Printf("DataSafe %s://%s, proxy %s (MySQL/PostgreSQL), health %s", managementScheme, opts.dataSafeListen, ln.Addr(), healthListener.Addr())
	mysqlHandler := mysql.Frontend{
		Runtime: runner, Drain: opts.drain, TLS: security,
		AllowPlaintext: opts.tlsAllowPlain, LicenseCheck: licenseGuard.Check,
	}
	postgresHandler := postgresfrontend.Frontend{
		Runtime: runner, Drain: opts.drain, TLS: security,
		AllowPlaintext: opts.tlsAllowPlain, LicenseCheck: licenseGuard.Check,
	}
	err = serveProxyProtocols(ctx, ln, mysqlHandler, postgresHandler)
	stop()
	<-pollDone
	return err
}

func envDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func envBool(name string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func hostname() string {
	name, _ := os.Hostname()
	if name == "" {
		return "jm-node"
	}
	return name
}

func dataSafeReportEndpoint(listen string) string {
	return dataSafeReportEndpointTLS(listen, false)
}

func dataSafeReportEndpointTLS(listen string, secure bool) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil || port == "" {
		return ""
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	scheme := "http"
	if secure {
		scheme = "https"
	}
	return scheme + "://" + net.JoinHostPort(host, port) + "/admin/report"
}
