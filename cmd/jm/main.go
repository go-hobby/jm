package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	jmassets "github.com/go-hobby/jm"
	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/backupcrypto"
	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/frontend/mysql"
	"github.com/go-hobby/jm/internal/httpsecurity"
	"github.com/go-hobby/jm/internal/migration"
	mysqldriver "github.com/go-sql-driver/mysql"

	dsbackup "data-safe/app/backup"
	dscommon "data-safe/app/common"
	dsapi "data-safe/app/controllers/api"
	"data-safe/app/global/variable"
	dsmodel "data-safe/app/model"
	dsbootstrap "data-safe/bootstrap"
	"data-safe/route"
	dsgorm "data-safe/utils/gorm"
)

type options struct {
	mode           string
	conf           string
	listen         string
	health         string
	dataSafeListen string
	dataSafeCert   string
	dataSafeKey    string
	drain          time.Duration
	check          bool
	cert           string
	key            string
	tlsAllowPlain  bool
	database       string
	table          string
	backup         string
	backupKeyFile  string
	backupOldKeys  string
	input          string
	output         string
	batch          int
	force          bool
}

func main() {
	var opts options
	flag.StringVar(&opts.mode, "mode", "server", "server, plan, migrate, verify, restore, rotate-audit-key, decrypt-audit-value, backup-encrypt, or backup-decrypt")
	flag.StringVar(&opts.conf, "conf", "", "optional proxy bootstrap directory")
	flag.StringVar(&opts.listen, "listen", "127.0.0.1:3307", "MySQL proxy address")
	flag.StringVar(&opts.health, "health", "127.0.0.1:9307", "proxy health and metrics address")
	flag.StringVar(&opts.dataSafeListen, "datasafe-listen", envDefault("JM_DATASAFE_LISTEN", ":8089"), "DataSafe management address")
	flag.StringVar(&opts.dataSafeCert, "datasafe-tls-cert", envDefault("JM_DATASAFE_TLS_CERT", ""), "DataSafe management TLS certificate chain")
	flag.StringVar(&opts.dataSafeKey, "datasafe-tls-key", envDefault("JM_DATASAFE_TLS_KEY", ""), "DataSafe management TLS private key")
	flag.DurationVar(&opts.drain, "drain", 30*time.Second, "connection drain timeout")
	flag.BoolVar(&opts.check, "check", false, "validate configuration and exit")
	flag.StringVar(&opts.cert, "tls-cert", envDefault("JM_FRONTEND_TLS_CERT", ""), "frontend TLS certificate chain")
	flag.StringVar(&opts.key, "tls-key", envDefault("JM_FRONTEND_TLS_KEY", ""), "frontend TLS private key")
	flag.BoolVar(&opts.tlsAllowPlain, "tls-allow-plaintext", envBool("JM_FRONTEND_TLS_ALLOW_PLAINTEXT", false), "allow plaintext clients during frontend TLS rollout")
	flag.StringVar(&opts.database, "database", "", "migration logical database filter")
	flag.StringVar(&opts.table, "table", "", "migration table filter")
	flag.StringVar(&opts.backup, "backup", "", "migration backup JSONL path")
	flag.StringVar(&opts.backupKeyFile, "backup-key-file", envDefault("JM_BACKUP_KEY_FILE", "/etc/jm/backup.key"), "backup master key file")
	flag.StringVar(&opts.backupOldKeys, "backup-old-key-files", envDefault("JM_BACKUP_OLD_KEY_FILES", ""), "comma-separated previous backup master key files")
	flag.StringVar(&opts.input, "input", "-", "backup encryption input file, or - for stdin")
	flag.StringVar(&opts.output, "output", "-", "backup encryption output file, or - for stdout")
	flag.IntVar(&opts.batch, "batch", 200, "migration rows per transaction")
	flag.BoolVar(&opts.force, "force", false, "force restore despite concurrent changes")
	flag.Parse()
	mode := strings.ToLower(opts.mode)
	if mode != "backup-encrypt" && mode != "backup-decrypt" && mode != "decrypt-audit-value" {
		dsbootstrap.Initialize()
	}
	var err error
	switch mode {
	case "plan", "migrate", "verify", "restore":
		err = runMigration(opts)
	case "backup-encrypt":
		err = runBackupEncrypt(opts)
	case "backup-decrypt":
		err = runBackupDecrypt(opts)
	case "rotate-audit-key":
		err = runAuditKeyRotation()
	case "decrypt-audit-value":
		err = runDecryptAuditValue()
	default:
		err = runUnified(opts)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func runDecryptAuditValue() error {
	const maxValueBytes = 4 << 20
	value, err := io.ReadAll(io.LimitReader(os.Stdin, maxValueBytes+1))
	if err != nil {
		return err
	}
	if len(value) > maxValueBytes {
		return fmt.Errorf("encrypted audit value exceeds %d bytes", maxValueBytes)
	}
	keyTexts := []string{strings.TrimSpace(os.Getenv("JM_AUDIT_ENCRYPTION_KEY"))}
	for _, keyText := range strings.Split(os.Getenv("JM_AUDIT_ENCRYPTION_OLD_KEYS"), ",") {
		keyTexts = append(keyTexts, strings.TrimSpace(keyText))
	}
	plain, err := audit.DecryptAuditValueWithKeyRing(keyTexts, strings.TrimSpace(string(value)))
	if err != nil {
		return err
	}
	_, err = io.WriteString(os.Stdout, plain)
	return err
}

func runBackupEncrypt(opts options) error {
	masterKey, err := backupcrypto.LoadMasterKey(opts.backupKeyFile)
	if err != nil {
		return fmt.Errorf("load backup master key: %w", err)
	}
	src, closeSrc, err := openBackupInput(opts.input)
	if err != nil {
		return err
	}
	defer closeSrc()
	dst, closeDst, err := openBackupOutput(opts.output)
	if err != nil {
		return err
	}
	if err := backupcrypto.Encrypt(dst, src, masterKey); err != nil {
		_ = closeDst()
		return err
	}
	return closeDst()
}

func runBackupDecrypt(opts options) error {
	masterKeys := make([][]byte, 0, 4)
	for _, path := range append([]string{opts.backupKeyFile}, strings.Split(opts.backupOldKeys, ",")...) {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		key, err := backupcrypto.LoadMasterKey(path)
		if err != nil {
			return fmt.Errorf("load backup master key %s: %w", path, err)
		}
		masterKeys = append(masterKeys, key)
	}
	if len(masterKeys) == 0 {
		return errors.New("at least one backup master key is required")
	}
	src, closeSrc, err := openBackupInput(opts.input)
	if err != nil {
		return err
	}
	defer closeSrc()
	dst, closeDst, err := openBackupOutput(opts.output)
	if err != nil {
		return err
	}
	if err := backupcrypto.Decrypt(dst, src, masterKeys); err != nil {
		_ = closeDst()
		return err
	}
	return closeDst()
}

func openBackupInput(path string) (io.Reader, func() error, error) {
	if path == "-" {
		return os.Stdin, func() error { return nil }, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	return file, file.Close, nil
}

func openBackupOutput(path string) (io.Writer, func() error, error) {
	if path == "-" {
		return os.Stdout, func() error { return nil }, nil
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	return file, func() error {
		if err := file.Sync(); err != nil {
			_ = file.Close()
			return err
		}
		return file.Close()
	}, nil
}

func runAuditKeyRotation() error {
	if err := applyDataSafeDSN(); err != nil {
		return err
	}
	dsn := strings.TrimSpace(os.Getenv("JM_SQL_AUDIT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("JM_DATASAFE_DSN"))
	}
	if dsn == "" {
		return errors.New("JM_SQL_AUDIT_DSN or JM_DATASAFE_DSN is required for audit key rotation")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	stats, err := audit.RotateAuditEncryption(
		ctx, dsn, envDefault("JM_AUDIT_SPOOL_DIR", "/tmp/jm-audit-spool"),
	)
	if err != nil {
		return fmt.Errorf("rotate audit encryption: %w", err)
	}
	log.Printf("audit key rotation complete: sql_rows=%d encryption_rows=%d spool_files=%d",
		stats.SQLRecords, stats.EncryptionRecords, stats.SpoolFiles)
	return nil
}

func runUnified(opts options) error {
	if err := applyDataSafeDSN(); err != nil {
		return err
	}
	var security *tls.Config
	if opts.cert != "" || opts.key != "" {
		pair, err := tls.LoadX509KeyPair(opts.cert, opts.key)
		if err != nil {
			return err
		}
		security = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	}
	if opts.check {
		snapshot, err := loadConfiguration(opts.conf)
		if err == nil {
			log.Printf("configuration OK %s", snapshot.Version)
		}
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	localCluster := clusterDefaults(opts.conf)
	runner := cluster.NewWithCluster(opts.conf, localCluster)
	if err := runner.Reload(ctx); err != nil {
		return err
	}
	defer runner.Close()
	registerBatchTaskExecutor(runner)
	if err := initializeAudit(ctx, runner); err != nil {
		return err
	}
	if runner.DBAudit != nil {
		defer runner.DBAudit.Close()
	}
	if _, portText, splitErr := net.SplitHostPort(opts.listen); splitErr == nil {
		if port, parseErr := strconv.Atoi(portText); parseErr == nil {
			variable.ProxyPort = port
		}
	}
	management, err := startDataSafe(opts)
	if err != nil {
		return err
	}
	defer management.Close()
	endpoint := strings.TrimSpace(os.Getenv("JM_AUDIT_URL"))
	key := strings.TrimSpace(os.Getenv("JM_AUDIT_SIGN_KEY"))
	if endpoint == "" {
		endpoint = dataSafeReportEndpointTLS(opts.dataSafeListen, opts.dataSafeCert != "" && opts.dataSafeKey != "")
		key = dsapi.ReportSignKey
	}
	if endpoint != "" {
		if key == "" {
			return errors.New("missing JM_AUDIT_SIGN_KEY")
		}
		runner.Audit = audit.New(endpoint, key)
		defer runner.Audit.Close()
	}
	ln, err := net.Listen("tcp", opts.listen)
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
	log.Printf("DataSafe %s://%s, MySQL %s, health %s", managementScheme, opts.dataSafeListen, ln.Addr(), healthListener.Addr())
	err = (mysql.Frontend{Runtime: runner, Drain: opts.drain, TLS: security, AllowPlaintext: opts.tlsAllowPlain}).Serve(ctx, ln)
	stop()
	<-pollDone
	return err
}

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

func runMigration(opts options) error {
	ctx := context.Background()
	if err := applyDataSafeDSN(); err != nil {
		return err
	}
	snapshot, err := loadConfiguration(opts.conf)
	if err != nil {
		return err
	}
	runner := &migration.Migrator{Snapshot: snapshot}
	settings := migration.Options{
		Database: opts.database, Table: opts.table, BackupPath: opts.backup,
		BatchSize: opts.batch, DryRun: opts.mode == "plan", ForceRestore: opts.force,
	}
	switch opts.mode {
	case "plan", "migrate":
		count, err := runner.Migrate(ctx, settings)
		backup := opts.backup
		if _, statErr := os.Stat(opts.backup); statErr == nil {
			if sealed, sealErr := sealMigrationBackup(opts.backup); sealErr != nil {
				if err == nil {
					err = fmt.Errorf("seal migration backup: %w", sealErr)
				}
			} else {
				backup = sealed
			}
		}
		fmt.Printf("mode=%s rows=%d backup=%s\n", opts.mode, count, backup)
		return err
	case "verify":
		backup, cleanup, err := materializeMigrationBackup(opts.backup)
		if err != nil {
			return err
		}
		defer cleanup()
		settings.BackupPath = backup
		count, err := runner.Verify(ctx, settings)
		fmt.Printf("mode=verify rows=%d backup=%s\n", count, opts.backup)
		return err
	default:
		backup, cleanup, err := materializeMigrationBackup(opts.backup)
		if err != nil {
			return err
		}
		defer cleanup()
		settings.BackupPath = backup
		count, err := runner.Restore(ctx, settings)
		fmt.Printf("mode=restore rows=%d backup=%s\n", count, opts.backup)
		return err
	}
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
