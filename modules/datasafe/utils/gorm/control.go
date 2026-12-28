package gorm

import (
	"fmt"
	"strings"
	"time"

	goMysql "github.com/go-sql-driver/mysql"
)

// BuildDataSafeControlDSN builds the connection string for the DataSafe
// control database (ss_config). Existing encrypt.conf files keep their MySQL
// format. PostgreSQL is selected with dbtype/control_dbtype=postgres.
func BuildDataSafeControlDSN(conf map[string]string) (string, error) {
	dbType := strings.ToLower(strings.TrimSpace(firstNonEmpty(
		conf["control_dbtype"], conf["dbtype"], conf["database_type"],
	)))
	if dbType == "postgres" || dbType == "postgresql" || dbType == "pg" || dbType == "pgx" {
		port := strings.TrimSpace(conf["port"])
		if port == "" {
			port = "5432"
		}
		schema := strings.TrimSpace(firstNonEmpty(conf["schema"], conf["control_schema"]))
		if schema == "" {
			schema = "public"
		}
		return BuildPostgresDSNWithOptions(
			conf["username"],
			conf["password"],
			conf["hostname"],
			port,
			conf["dbname"],
			schema,
			"5s",
			conf["postgres_ssl_mode"],
			firstNonEmpty(conf["mysql_tls_ca_file"], conf["ca_path"]),
			firstNonEmpty(conf["postgres_ssl_cert"], conf["control_ssl_cert"]),
			firstNonEmpty(conf["postgres_ssl_key"], conf["control_ssl_key"]),
		), nil
	}
	if conf["username"] == "" || conf["hostname"] == "" || conf["dbname"] == "" {
		return "", fmt.Errorf("DataSafe control database configuration is incomplete")
	}
	port := conf["port"]
	if port == "" {
		port = "3306"
	}
	dsn := BuildMysqlDSN(
		conf["username"], conf["password"], conf["hostname"], port, conf["dbname"], "5s",
		conf["mysql_tls_ca_file"], conf["mysql_tls_version"],
	)
	mysqlConfig, err := goMysql.ParseDSN(dsn)
	if err != nil {
		return "", fmt.Errorf("build DataSafe DSN: %w", err)
	}
	mysqlConfig.Timeout = 5 * time.Second
	mysqlConfig.ReadTimeout = 5 * time.Second
	mysqlConfig.WriteTimeout = 5 * time.Second
	if mysqlConfig.Params == nil {
		mysqlConfig.Params = make(map[string]string)
	}
	mysqlConfig.Params["charset"] = "utf8mb4"
	return EnsureMysqlTLS(mysqlConfig.FormatDSN())
}
