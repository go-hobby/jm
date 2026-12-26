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
		ID:                  1,
		ProxyPort:           DefaultProxyPort,
		SQLShow:             0,
		SystemLogLevel:      ProxyLogLevelError,
		CommandExecutorSize: 0,
	}
}

func LoadProxySetting() (CnfProxySettingModel, error) {
	result := DefaultProxySetting()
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
	return stored, nil
}

func SaveProxySetting(setting CnfProxySettingModel) error {
	setting.ID = 1
	setting.ProxyPort = NormalizeProxyPort(setting.ProxyPort)
	setting.SystemLogLevel = NormalizeProxyLogLevel(setting.SystemLogLevel)
	setting.ProxyServerVersion = NormalizeProxyServerVersion(setting.ProxyServerVersion)
	setting.ProxyServerVersionSuffix = NormalizeProxyServerVersionSuffix(setting.ProxyServerVersionSuffix)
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
