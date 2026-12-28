package model

import (
	"errors"
	"strings"
	"time"

	"data-safe/app/global/variable"
	"gorm.io/gorm"
)

const (
	ProxyLogLevelError = "ERROR"
	ProxyLogLevelWarn  = "WARN"
	ProxyLogLevelInfo  = "INFO"
	ProxyLogLevelDebug = "DEBUG"

	MaxProxyCommandExecutorSize       = 2048
	MaxProxyServerVersionLength       = 64
	MaxProxyServerVersionSuffixLength = 128
	DefaultProxyPort                  = 3307
	DefaultDataSourceMaxPoolSize      = 64
	MaxDataSourcePoolSize             = 4096

	SQLAuditStorageMySQL      = "mysql"
	SQLAuditStoragePostgres   = "postgresql"
	SQLAuditStorageClickHouse = "clickhouse"
	DefaultClickHouseDatabase = "jm_audit"
)

// CnfProxySettingModel stores runtime settings generated into global.yaml.
type CnfProxySettingModel struct {
	ID                       int64  `json:"id" gorm:"column:id;primaryKey"`
	ProxyPort                int    `json:"proxy_port" gorm:"column:proxy_port;not null;default:3307"`
	SQLShow                  int8   `json:"sql_show" gorm:"column:sql_show;not null;default:0"`
	SystemLogLevel           string `json:"system_log_level" gorm:"column:system_log_level;size:16;not null;default:'ERROR'"`
	CommandExecutorSize      int    `json:"command_executor_size" gorm:"column:command_executor_size;not null;default:0"`
	ProxyServerVersion       string `json:"proxy_server_version" gorm:"column:proxy_server_version;size:128;not null;default:''"`
	ProxyServerVersionSuffix string `json:"proxy_server_version_suffix" gorm:"column:proxy_server_version_suffix;size:255;not null;default:''"`
	SQLAuditStorage          string `json:"sql_audit_storage" gorm:"column:sql_audit_storage;size:16;not null;default:'mysql'"`
	ClickHouseURL            string `json:"clickhouse_url" gorm:"column:clickhouse_url;size:512;not null;default:''"`
	ClickHouseDatabase       string `json:"clickhouse_database" gorm:"column:clickhouse_database;size:64;not null;default:'jm_audit'"`
	ClickHouseUsername       string `json:"clickhouse_username" gorm:"column:clickhouse_username;size:128;not null;default:''"`
	ClickHousePassword       string `json:"-" gorm:"column:clickhouse_password;size:255;not null;default:''"`
	RecordTechnicalSQL       bool   `json:"record_technical_sql" gorm:"column:record_technical_sql;not null;default:false"`
	DataSourceMaxPoolSize    int    `json:"datasource_max_pool_size" gorm:"column:datasource_max_pool_size;not null;default:64"`
	CreatedAt                int64  `json:"created_at" gorm:"column:created_at;not null"`
	UpdatedAt                int64  `json:"updated_at" gorm:"column:updated_at;not null"`
}

func (*CnfProxySettingModel) TableName() string {
	return "cnf_proxy_setting"
}

// DefaultProxySetting keeps legacy Java-column defaults while the unified
// proxy consumes the listen port and version display fields.
func DefaultProxySetting() CnfProxySettingModel {
	return CnfProxySettingModel{
		ID:                    1,
		ProxyPort:             DefaultProxyPort,
		SQLShow:               0,
		SystemLogLevel:        ProxyLogLevelError,
		CommandExecutorSize:   0,
		SQLAuditStorage:       SQLAuditStorageMySQL,
		ClickHouseDatabase:    DefaultClickHouseDatabase,
		RecordTechnicalSQL:    false,
		DataSourceMaxPoolSize: DefaultDataSourceMaxPoolSize,
	}
}

func LoadProxySetting() (CnfProxySettingModel, error) {
	result := DefaultProxySetting()
	dialect := ""
	if variable.GormDb != nil {
		dialect = variable.GormDb.Dialector.Name()
	}
	result.SQLAuditStorage = NormalizeSQLAuditStorageForDB(result.SQLAuditStorage, dialect)
	var stored CnfProxySettingModel
	err := variable.GormDb.Where("id = ?", 1).First(&stored).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if stored.SQLShow != 0 {
		stored.SQLShow = 1
	}
	stored.SystemLogLevel = NormalizeProxyLogLevel(stored.SystemLogLevel)
	if stored.CommandExecutorSize < 0 {
		stored.CommandExecutorSize = 0
	}
	if stored.CommandExecutorSize > MaxProxyCommandExecutorSize {
		stored.CommandExecutorSize = MaxProxyCommandExecutorSize
	}
	stored.ProxyPort = NormalizeProxyPort(stored.ProxyPort)
	stored.ProxyServerVersion = NormalizeProxyServerVersion(stored.ProxyServerVersion)
	stored.ProxyServerVersionSuffix = NormalizeProxyServerVersionSuffix(stored.ProxyServerVersionSuffix)
	stored.SQLAuditStorage = NormalizeSQLAuditStorageForDB(stored.SQLAuditStorage, dialect)
	stored.ClickHouseURL = strings.TrimSpace(stored.ClickHouseURL)
	stored.ClickHouseDatabase = NormalizeClickHouseDatabase(stored.ClickHouseDatabase)
	stored.ClickHouseUsername = strings.TrimSpace(stored.ClickHouseUsername)
	stored.DataSourceMaxPoolSize = NormalizeDataSourceMaxPoolSize(stored.DataSourceMaxPoolSize)
	return stored, nil
}

func SaveProxySetting(setting CnfProxySettingModel) error {
	setting.ID = 1
	dialect := ""
	if variable.GormDb != nil {
		dialect = variable.GormDb.Dialector.Name()
	}
	setting.ProxyPort = NormalizeProxyPort(setting.ProxyPort)
	setting.SystemLogLevel = NormalizeProxyLogLevel(setting.SystemLogLevel)
	setting.ProxyServerVersion = NormalizeProxyServerVersion(setting.ProxyServerVersion)
	setting.ProxyServerVersionSuffix = NormalizeProxyServerVersionSuffix(setting.ProxyServerVersionSuffix)
	setting.SQLAuditStorage = NormalizeSQLAuditStorageForDB(setting.SQLAuditStorage, dialect)
	setting.ClickHouseURL = strings.TrimSpace(setting.ClickHouseURL)
	setting.ClickHouseDatabase = NormalizeClickHouseDatabase(setting.ClickHouseDatabase)
	setting.ClickHouseUsername = strings.TrimSpace(setting.ClickHouseUsername)
	setting.DataSourceMaxPoolSize = NormalizeDataSourceMaxPoolSize(setting.DataSourceMaxPoolSize)
	now := time.Now().Unix()
	var stored CnfProxySettingModel
	err := variable.GormDb.Where("id = ?", 1).First(&stored).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		setting.CreatedAt = now
		setting.UpdatedAt = now
		return variable.GormDb.Create(&setting).Error
	}
	if err != nil {
		return err
	}
	setting.CreatedAt = stored.CreatedAt
	setting.UpdatedAt = now
	return variable.GormDb.Save(&setting).Error
}

func NormalizeProxyPort(port int) int {
	if port < 1 || port > 65535 {
		return DefaultProxyPort
	}
	return port
}

func NormalizeProxyServerVersion(value string) string {
	result := strings.TrimSpace(value)
	runes := []rune(result)
	if len(runes) > MaxProxyServerVersionLength {
		return string(runes[:MaxProxyServerVersionLength])
	}
	return result
}

func NormalizeProxyServerVersionSuffix(value string) string {
	result := strings.TrimSpace(value)
	result = strings.TrimSpace(strings.TrimLeft(result, "-"))
	runes := []rune(result)
	if len(runes) > MaxProxyServerVersionSuffixLength {
		return string(runes[:MaxProxyServerVersionSuffixLength])
	}
	return result
}

func NormalizeProxyLogLevel(value string) string {
	result := strings.ToUpper(strings.TrimSpace(value))
	switch result {
	case ProxyLogLevelError, ProxyLogLevelWarn, ProxyLogLevelInfo, ProxyLogLevelDebug:
		return result
	default:
		return ProxyLogLevelError
	}
}

func NormalizeSQLAuditStorage(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case SQLAuditStorageClickHouse:
		return SQLAuditStorageClickHouse
	case "postgres", "postgresql", "pgsql", "pg":
		return SQLAuditStoragePostgres
	default:
		return SQLAuditStorageMySQL
	}
}

func ControlSQLAuditStorage(dialect string) string {
	if strings.EqualFold(strings.TrimSpace(dialect), "postgres") {
		return SQLAuditStoragePostgres
	}
	return SQLAuditStorageMySQL
}

func NormalizeSQLAuditStorageForDB(value, dialect string) string {
	if strings.EqualFold(strings.TrimSpace(value), SQLAuditStorageClickHouse) {
		return SQLAuditStorageClickHouse
	}
	return ControlSQLAuditStorage(dialect)
}

func NormalizeClickHouseDatabase(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return DefaultClickHouseDatabase
	}
	runes := []rune(value)
	if len(runes) > 64 {
		return string(runes[:64])
	}
	return value
}

func NormalizeDataSourceMaxPoolSize(value int) int {
	if value < 1 || value > MaxDataSourcePoolSize {
		return DefaultDataSourceMaxPoolSize
	}
	return value
}
