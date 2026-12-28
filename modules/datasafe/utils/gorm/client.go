package gorm

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/glebarez/go-sqlite"
	goMysql "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/microsoft/go-mssqldb"
	_ "github.com/sijms/go-ora"
	//"go.uber.org/zap"
	gormMysql "gorm.io/driver/mysql"
	gormPostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormLog "gorm.io/gorm/logger"
)

var mysqlTLSConfigCache sync.Map

const (
	ddlOperationTimeout = 10 * time.Minute
	ddlLockWaitTimeout  = 60 * time.Second
)

type sharedDriver struct {
	dsn string
	db  *gorm.DB
}

var (
	sharedDriversMu sync.Mutex
	sharedDrivers   = make(map[int64]*sharedDriver)
)

func BuildMysqlDSN(username, password, host string, port any, dbname, timeout, caPath string, tlsVersions ...string) string {
	cfg := goMysql.NewConfig()
	cfg.User = username
	cfg.Passwd = password
	cfg.Net = "tcp"
	cfg.Addr = net.JoinHostPort(host, fmt.Sprint(port))
	cfg.DBName = dbname
	cfg.ParseTime = true
	cfg.Loc = time.Local
	cfg.ClientFoundRows = true
	cfg.Timeout = 10 * time.Second
	if parsedTimeout, err := time.ParseDuration(timeout); err == nil && parsedTimeout > 0 {
		cfg.Timeout = parsedTimeout
	}
	cfg.ReadTimeout = 30 * time.Second
	cfg.WriteTimeout = 30 * time.Second
	cfg.Params = map[string]string{"charset": "utf8"}
	if strings.TrimSpace(caPath) != "" {
		cfg.Params["tls_ca"] = strings.TrimSpace(caPath)
	}
	if tlsVersion := firstNonEmpty(tlsVersions...); tlsVersion != "" {
		cfg.Params["tls_version"] = tlsVersion
	}
	return cfg.FormatDSN()
}

// BuildPostgresDSN creates a pgx DSN for a configured PostgreSQL business
// data source. search_path pins unqualified business SQL to the configured
// schema while metadata queries use that schema explicitly.
func BuildPostgresDSN(username, password, host string, port any, dbname, schema, timeout, caPath string) string {
	return BuildPostgresDSNWithOptions(username, password, host, port, dbname, schema, timeout, "", caPath, "", "")
}

// BuildPostgresDSNWithOptions creates a pgx DSN with explicit PostgreSQL TLS
// material. sslMode empty infers verify-full for CA/client certificates and
// disable otherwise.
func BuildPostgresDSNWithOptions(username, password, host string, port any, dbname, schema, timeout, sslMode, caPath, certPath, keyPath string) string {
	dsn := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(username, password),
		Host:   net.JoinHostPort(host, fmt.Sprint(port)),
		Path:   "/" + dbname,
	}
	query := dsn.Query()
	if strings.TrimSpace(schema) == "" {
		schema = "public"
	}
	query.Set("search_path", strings.TrimSpace(schema))
	sslMode = strings.ToLower(strings.TrimSpace(sslMode))
	if sslMode == "" {
		if strings.TrimSpace(caPath) != "" || strings.TrimSpace(certPath) != "" {
			sslMode = "verify-full"
		} else {
			sslMode = "disable"
		}
	}
	query.Set("sslmode", sslMode)
	if strings.TrimSpace(caPath) != "" {
		query.Set("sslrootcert", strings.TrimSpace(caPath))
	}
	if strings.TrimSpace(certPath) != "" {
		query.Set("sslcert", strings.TrimSpace(certPath))
	}
	if strings.TrimSpace(keyPath) != "" {
		query.Set("sslkey", strings.TrimSpace(keyPath))
	}
	if parsed, err := time.ParseDuration(timeout); err == nil && parsed > 0 {
		query.Set("connect_timeout", strconv.Itoa(int(parsed.Seconds())))
	}
	query.Set("application_name", "datasafe")
	dsn.RawQuery = query.Encode()
	return dsn.String()
}

// EnsureMysqlDatabase creates databaseName when it does not exist yet.
// serverDSN must be built without a database name so it can connect to a
// server where the target database is absent. Existing databases are not
// modified, which also allows accounts without global CREATE privileges to
// start normally when their configured database already exists.
func EnsureMysqlDatabase(serverDSN, databaseName string) error {
	databaseName = strings.TrimSpace(databaseName)
	quotedName, err := QuoteIdentifier(databaseName)
	if err != nil {
		return fmt.Errorf("invalid database name: %w", err)
	}

	cfg, err := goMysql.ParseDSN(serverDSN)
	if err != nil {
		return fmt.Errorf("parse mysql server DSN: %w", err)
	}
	if strings.TrimSpace(cfg.DBName) != "" {
		return fmt.Errorf("mysql server DSN must not select a database")
	}

	serverDSN, err = ensureMysqlTLS(serverDSN)
	if err != nil {
		return err
	}
	db, err := sql.Open("mysql", serverDSN)
	if err != nil {
		return fmt.Errorf("open mysql server connection: %w", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var existingName string
	err = db.QueryRowContext(
		ctx,
		"SELECT SCHEMA_NAME FROM INFORMATION_SCHEMA.SCHEMATA WHERE SCHEMA_NAME = ?",
		databaseName,
	).Scan(&existingName)
	switch {
	case err == nil:
		return nil
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("check mysql database %q: %w", databaseName, err)
	}

	if _, err := db.ExecContext(
		ctx,
		"CREATE DATABASE IF NOT EXISTS "+quotedName+" CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci",
	); err != nil {
		return fmt.Errorf("create mysql database %q: %w", databaseName, err)
	}
	return nil
}

func AlterColumnSync(ctx context.Context, db *gorm.DB, sqlText string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if db == nil {
		return fmt.Errorf("database is nil")
	}
	dialector, ok := db.Dialector.(*gormMysql.Dialector)
	if !ok || dialector.Config == nil || strings.TrimSpace(dialector.Config.DSN) == "" {
		return db.WithContext(ctx).Exec(sqlText).Error
	}
	cfg, err := goMysql.ParseDSN(dialector.Config.DSN)
	if err != nil {
		return fmt.Errorf("parse mysql DDL DSN: %w", err)
	}
	cfg.ReadTimeout = ddlOperationTimeout
	cfg.WriteTimeout = ddlOperationTimeout
	sqlDB, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return fmt.Errorf("open mysql DDL connection: %w", err)
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)

	// Keep the DDL alive when the browser request is interrupted, while still
	// bounding how long it can wait for a metadata lock.
	ddlCtx, cancel := context.WithTimeout(context.Background(), ddlOperationTimeout)
	defer cancel()
	conn, err := sqlDB.Conn(ddlCtx)
	if err != nil {
		return fmt.Errorf("connect mysql DDL session: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(
		ddlCtx,
		fmt.Sprintf("SET SESSION lock_wait_timeout = %d", int64(ddlLockWaitTimeout/time.Second)),
	); err != nil {
		return fmt.Errorf("configure mysql DDL lock timeout: %w", err)
	}
	if _, err := conn.ExecContext(ddlCtx, sqlText); err != nil {
		return fmt.Errorf("execute mysql DDL: %w", err)
	}
	return nil
}

// 获取数据库驱动, 可以通过options 动态参数连接任意多个数据库
func GetSqlDriver(dsn string) (*gorm.DB, error) {
	if isPostgresDSN(dsn) {
		return openSqlDriver(dsn)
	}
	dsn, err := ensureMysqlTLS(dsn)
	if err != nil {
		return nil, err
	}
	return openSqlDriver(dsn)
}

// GetDataSourceDB 按数据源缓存连接池；连接参数变化时替换并关闭旧连接池。
func GetDataSourceDB(id int64, dsn string) (*gorm.DB, error) {
	if id <= 0 {
		return nil, fmt.Errorf("invalid data source id: %d", id)
	}
	if !isPostgresDSN(dsn) {
		var err error
		dsn, err = ensureMysqlTLS(dsn)
		if err != nil {
			return nil, err
		}
	}

	sharedDriversMu.Lock()
	defer sharedDriversMu.Unlock()
	if current := sharedDrivers[id]; current != nil && current.dsn == dsn {
		return current.db, nil
	}
	db, err := openSqlDriver(dsn)
	if err != nil {
		return nil, err
	}
	old := sharedDrivers[id]
	sharedDrivers[id] = &sharedDriver{dsn: dsn, db: db}
	if old != nil {
		closeDriver(old.db)
	}
	return db, nil
}

// CloseDataSourceDB 在数据源被修改或删除后释放其连接池。
func CloseDataSourceDB(id int64) {
	sharedDriversMu.Lock()
	current := sharedDrivers[id]
	delete(sharedDrivers, id)
	sharedDriversMu.Unlock()
	if current != nil {
		_ = closeDriver(current.db)
	}
}

// TestSqlDriver 按数据库类型创建临时连接并执行 Ping，成功后立即释放连接。
func TestSqlDriver(databaseType, dsn string) error {
	normalizedType := strings.ToLower(strings.TrimSpace(databaseType))
	if normalizedType == "" {
		normalizedType = "mysql"
	}
	driverName, err := testDriverName(normalizedType)
	if err != nil {
		return err
	}
	if normalizeDatabaseType(normalizedType) == "mysql" {
		dsn, err = ensureMysqlTLS(dsn)
		if err != nil {
			return err
		}
	}

	db, err := sql.Open(driverName, dsn)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pingErr := db.PingContext(ctx)
	closeErr := db.Close()
	if pingErr != nil {
		return pingErr
	}
	return closeErr
}

func testDriverName(databaseType string) (string, error) {
	switch normalizeDatabaseType(databaseType) {
	case "mysql":
		return "mysql", nil
	case "postgresql":
		return "pgx", nil
	case "sqlserver":
		return "sqlserver", nil
	case "sqlite":
		return "sqlite", nil
	case "oracle":
		return "oracle", nil
	default:
		return "", fmt.Errorf("unsupported database type: %s", databaseType)
	}
}

func closeDriver(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

func openSqlDriver(dsn string) (*gorm.DB, error) {
	newLogger := gormLog.New(
		log.New(os.Stdout, "\r\n", log.LstdFlags),
		gormLog.Config{
			SlowThreshold:             time.Second,
			LogLevel:                  dataSafeGormLogLevel(),
			Colorful:                  false,
			ParameterizedQueries:      true,
			IgnoreRecordNotFoundError: true,
		},
	)
	var dialector gorm.Dialector
	if isPostgresDSN(dsn) {
		dialector = gormPostgres.Open(dsn)
	} else {
		dialector = gormMysql.Open(dsn)
	}
	gormDb, err := gorm.Open(dialector, &gorm.Config{
		SkipDefaultTransaction: true,
		PrepareStmt:            true,
		Logger:                 newLogger,
		//	Logger:                 redefineLog("mysql"), //拦截、接管 gorm v2 自带日志
	})

	if err != nil {
		//gorm 数据库驱动初始化失败
		return nil, err
	}

	// 查询没有数据，屏蔽 gorm v2 包中会爆出的错误
	// https://github.com/go-gorm/gorm/issues/3789  此 issue 所反映的问题就是我们本次解决掉的
	//_ = gormDb.Callback().Query().Before("gorm:query").Register("disable_raise_record_not_found", MaskNotDataError)

	// https://github.com/go-gorm/gorm/issues/4838
	//_ = gormDb.Callback().Create().Before("gorm:before_create").Register("CreateBeforeHook", CreateBeforeHook)
	// 为了完美支持gorm的一系列回调函数
	//_ = gormDb.Callback().Update().Before("gorm:before_update").Register("UpdateBeforeHook", UpdateBeforeHook)
	if rawDb, err := gormDb.DB(); err != nil {
		panic("数据库链接失败" + err.Error())
	} else {
		rawDb.SetConnMaxIdleTime(time.Second * 30)
		//	rawDb.SetConnMaxLifetime(60 * time.Second)
		rawDb.SetMaxIdleConns(10)
		rawDb.SetMaxOpenConns(128)
		rawDb.SetConnMaxLifetime(5 * time.Minute)
		return gormDb, nil
	}
}

func isPostgresDSN(dsn string) bool {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	return strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://")
}

func IsPostgresDSN(dsn string) bool {
	return isPostgresDSN(dsn)
}

func dataSafeGormLogLevel() gormLog.LogLevel {
	value := strings.ToLower(strings.TrimSpace(os.Getenv("JM_DATASAFE_GORM_LOG_LEVEL")))
	switch value {
	case "silent":
		return gormLog.Silent
	case "error":
		return gormLog.Error
	case "info":
		return gormLog.Info
	case "debug":
		return gormLog.Info
	default:
		return gormLog.Warn
	}
}

func ensureMysqlTLS(dsn string) (string, error) {
	cfg, err := goMysql.ParseDSN(dsn)
	if err != nil {
		return "", err
	}
	if cfg.Net != "tcp" || hasExplicitTLSParam(cfg) || cfg.Params == nil {
		return dsn, nil
	}

	caPath := strings.TrimSpace(cfg.Params["tls_ca"])
	if caPath == "" {
		return dsn, nil
	}
	tlsVersion := strings.TrimSpace(cfg.Params["tls_version"])
	if tlsVersion == "" {
		tlsVersion = strings.TrimSpace(os.Getenv("DATASAFE_MYSQL_TLS_VERSION"))
	}
	delete(cfg.Params, "tls_ca")
	delete(cfg.Params, "tls_version")

	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return dsn, nil
	}
	tlsName := "srun-mysql-" + normalizeTLSConfigName(host+"-"+tlsVersion)
	if _, ok := mysqlTLSConfigCache.Load(tlsName); !ok {
		tlsConfig, err := buildMysqlTLSConfig(caPath, host, tlsVersion)
		if err != nil {
			return "", err
		}
		if err := goMysql.RegisterTLSConfig(tlsName, tlsConfig); err != nil && !strings.Contains(err.Error(), "already registered") {
			return "", err
		}
		mysqlTLSConfigCache.Store(tlsName, struct{}{})
	}

	cfg.Params["tls"] = tlsName
	return cfg.FormatDSN(), nil
}

// EnsureMysqlTLS registers the CA-backed TLS configuration referenced by a
// MySQL DSN and returns a DSN that can be passed directly to database/sql or
// go-mysql. It is shared by the unified jm configuration and audit writers.
func EnsureMysqlTLS(dsn string) (string, error) {
	return ensureMysqlTLS(dsn)
}

func hasExplicitTLSParam(cfg *goMysql.Config) bool {
	if cfg.TLSConfig != "" {
		return true
	}
	for key := range cfg.Params {
		switch strings.ToLower(key) {
		case "tls", "usessl":
			return true
		}
	}
	return false
}

func buildMysqlTLSConfig(caPath string, serverName string, tlsVersion string) (*tls.Config, error) {
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		return nil, fmt.Errorf("read mysql TLS CA file: %w", err)
	}
	rootCAs := x509.NewCertPool()
	if !rootCAs.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("append mysql TLS CA file: invalid PEM")
	}
	minVersion, maxVersion, err := mysqlTLSVersionBounds(tlsVersion)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   minVersion,
		MaxVersion:   maxVersion,
		CipherSuites: mysqlTLSCipherSuites(minVersion, maxVersion),
		RootCAs:      rootCAs,
		ServerName:   serverName,
	}, nil
}

// BuildMysqlTLSConfig builds the same CA-validated TLS configuration used by
// DataSafe for direct backend proxy connections.
func BuildMysqlTLSConfig(caPath, serverName, tlsVersion string) (*tls.Config, error) {
	return buildMysqlTLSConfig(caPath, serverName, tlsVersion)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return strings.TrimSpace(os.Getenv("DATASAFE_MYSQL_TLS_VERSION"))
}

func normalizeTLSConfigName(name string) string {
	name = strings.TrimSpace(strings.ToLower(name))
	if name == "" {
		name = "default"
	}
	return strings.NewReplacer(".", "-", ":", "-", "[", "", "]", "", "+", "plus", "_", "-").Replace(name)
}

func mysqlTLSVersionBounds(version string) (uint16, uint16, error) {
	switch normalizeTLSVersion(version) {
	case "":
		return tls.VersionTLS12, 0, nil
	case "tlsv1":
		return tls.VersionTLS10, tls.VersionTLS10, nil
	case "tlsv1.1":
		return tls.VersionTLS11, tls.VersionTLS11, nil
	case "tlsv1.2":
		return tls.VersionTLS12, tls.VersionTLS12, nil
	case "tlsv1.3":
		return tls.VersionTLS13, tls.VersionTLS13, nil
	default:
		return 0, 0, fmt.Errorf("unsupported mysql TLS version: %s", version)
	}
}

func normalizeTLSVersion(version string) string {
	version = strings.ToLower(strings.TrimSpace(version))
	version = strings.ReplaceAll(version, "_", "")
	version = strings.ReplaceAll(version, "-", "")
	version = strings.ReplaceAll(version, " ", "")
	switch version {
	case "", "default":
		return ""
	case "tlsv1", "tlsv10", "tls1", "tls10", "1", "10", "1.0":
		return "tlsv1"
	case "tlsv1.1", "tlsv11", "tls11", "1.1", "11":
		return "tlsv1.1"
	case "tlsv1.2", "tlsv12", "tls12", "1.2", "12":
		return "tlsv1.2"
	case "tlsv1.3", "tlsv13", "tls13", "1.3", "13":
		return "tlsv1.3"
	default:
		return version
	}
}

func mysqlTLSCipherSuites(minVersion, maxVersion uint16) []uint16 {
	if minVersion > tls.VersionTLS11 || maxVersion > tls.VersionTLS11 {
		return nil
	}
	return []uint16{
		tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
		tls.TLS_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_RSA_WITH_AES_256_CBC_SHA,
		tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA,
	}
}

// 创建自定义日志模块，对 gorm 日志进行拦截、
func redefineLog(sqlType string) gormLog.Interface {
	return createCustomGormLog(sqlType,
		SetInfoStrFormat("[info] %s\n"), SetWarnStrFormat("[warn] %s\n"), SetErrStrFormat("[error] %s\n"),
		SetTraceStrFormat("[traceStr] %s [%.3fms] [rows:%v] %s\n"), SetTracWarnStrFormat("[traceWarn] %s %s [%.3fms] [rows:%v] %s\n"), SetTracErrStrFormat("[traceErr] %s %s [%.3fms] [rows:%v] %s\n"))
}
