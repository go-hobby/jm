// Package host is the integration boundary used by the unified jm binary.
// DataSafe models, controllers, routes and embedded assets remain internal to
// the data-safe module.
package host

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	dsbackup "data-safe/app/backup"
	dscommon "data-safe/app/common"
	dsapi "data-safe/app/controllers/api"
	"data-safe/app/global/variable"
	dsmodel "data-safe/app/model"
	"data-safe/app/taskrunner"
	"data-safe/bootstrap"
	"data-safe/route"
	dsgorm "data-safe/utils/gorm"
	"data-safe/web"
	mysqldriver "github.com/go-sql-driver/mysql"
)

func Initialize() {
	bootstrap.Initialize()
}

func Version() string {
	return variable.Version
}

func NewRouter() http.Handler {
	return route.InitApiRouterWithPrefix(web.Assets, "dist")
}

func StartBackground() {
	dsbackup.StartScheduler()
	dsmodel.RecoverInterruptedTasks()
}

func ReportSignKey() string {
	return dsapi.ReportSignKey
}

// ValidateLicense verifies the persisted license against the current machine
// and wall clock. The underlying check is cached briefly and invalidated when
// an administrator saves a new license code.
func ValidateLicense() error {
	return dscommon.ValidateCurrentLicense(dscommon.GetMachineid())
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

type TaskSpec = taskrunner.Spec
type TaskProgress = taskrunner.Progress

func RegisterTaskExecutor(executor func(context.Context, TaskSpec, func(TaskProgress)) (int64, error)) {
	taskrunner.Register(executor)
}

type BatchStrategy struct {
	ID            int64
	DataSourceID  int64
	AlgorithmID   int64
	AlgorithmType int8
	Status        int8
	Table         string
	Columns       string
}

func LoadBatchStrategies(ids []int64) ([]BatchStrategy, error) {
	var models []dsmodel.CnfStrategyModel
	if err := variable.GormDb.Where("id IN ?", ids).Order("id").Find(&models).Error; err != nil {
		return nil, err
	}
	strategies := make([]BatchStrategy, 0, len(models))
	for _, model := range models {
		strategies = append(strategies, BatchStrategy{
			ID: model.ID, DataSourceID: model.DataSourceId, AlgorithmID: model.AlgoId,
			AlgorithmType: model.AlgoType, Status: model.Status,
			Table: model.Table, Columns: model.Columns,
		})
	}
	return strategies, nil
}

func ResetStrategyDataCount(ids []int64) error {
	return variable.GormDb.Model(new(dsmodel.CnfStrategyModel)).Where("id IN ?", ids).Update("data_count", 0).Error
}

type SQLAuditStorageSettings struct {
	Backend            string
	URL                string
	Database           string
	Username           string
	Password           string
	RecordTechnicalSQL bool
}

func LoadSQLAuditStorageSettings() (SQLAuditStorageSettings, error) {
	if variable.GormDb == nil {
		return SQLAuditStorageSettings{
			Backend: dsmodel.SQLAuditStorageMySQL, Database: dsmodel.DefaultClickHouseDatabase,
		}, nil
	}
	setting, err := dsmodel.LoadProxySetting()
	if err != nil {
		return SQLAuditStorageSettings{}, err
	}
	return SQLAuditStorageSettings{
		Backend: setting.SQLAuditStorage, URL: setting.ClickHouseURL,
		Database: setting.ClickHouseDatabase, Username: setting.ClickHouseUsername,
		Password: setting.ClickHousePassword, RecordTechnicalSQL: setting.RecordTechnicalSQL,
	}, nil
}

type BatchReport struct {
	Table       string
	LogicColumn string
	AlgorithmID string
	Count       int64
}

func AddEncryptReports(databaseName, schemaName string, entries []BatchReport) error {
	reports := make([]dsmodel.Report, 0, len(entries))
	for _, entry := range entries {
		reports = append(reports, dsmodel.Report{
			Typ: "ENCRYPT", DatabaseName: databaseName, SchemaName: schemaName,
			TableName: entry.Table, LogicColumnName: entry.LogicColumn,
			ID: entry.AlgorithmID, Count: entry.Count,
		})
	}
	return dsmodel.AddReports(reports)
}

func DefaultMigrationDir() string {
	return filepath.Join(variable.Dir, "data", "jm-migrations")
}

func envDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}
