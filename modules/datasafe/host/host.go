// Package host is the integration boundary used by the unified jm binary.
// DataSafe models, controllers, routes and embedded assets remain internal to
// the data-safe module.
package host

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	dsbackup "data-safe/app/backup"
	dscommon "data-safe/app/common"
	dsapi "data-safe/app/controllers/api"
	"data-safe/app/global/variable"
	dsmodel "data-safe/app/model"
	"data-safe/bootstrap"
	"data-safe/route"
	dsgorm "data-safe/utils/gorm"
	"data-safe/web"
	mysqldriver "github.com/go-sql-driver/mysql"
)

func Initialize() {
	bootstrap.Initialize()
}

func NewRouter() http.Handler {
	return route.InitApiRouterWithPrefix(web.Assets, "dist")
}

func StartBackground() {
	dsbackup.StartScheduler()
	dsmodel.RecoverInterruptedTasks()
	dscommon.StartLicenseOnlineValidation(dscommon.LicenseOnlineValidationInterval)
}

func ReportSignKey() string {
	return dsapi.ReportSignKey
}

func SetProxyPort(listen string) {
	if _, portText, err := net.SplitHostPort(listen); err == nil {
		if port, parseErr := strconv.Atoi(portText); parseErr == nil {
			variable.ProxyPort = port
		}
	}
}

// ApplyDataSafeDSN constructs and exports the control-plane DSN used by the
// proxy runtime and migrations. Existing callers can still provide an explicit
// JM_DATASAFE_DSN, which takes precedence.
func ApplyDataSafeDSN() error {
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

func envDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}
