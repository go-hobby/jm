package api

import (
	"context"
	"data-safe/app/common"
	"data-safe/app/global/consts"
	"data-safe/app/model"
	"data-safe/pkg/clickhouse"
	"data-safe/utils/response"
	"database/sql"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

type ProxySetting struct{}

type proxySettingPayload struct {
	ProxyPort                  int    `json:"proxy_port"`
	ProxyServerVersion         string `json:"proxy_server_version"`
	ProxyServerVersionSuffix   string `json:"proxy_server_version_suffix"`
	SQLAuditStorage            string `json:"sql_audit_storage"`
	EffectiveSQLAuditStorage   string `json:"effective_sql_audit_storage,omitempty"`
	ClickHouseURL              string `json:"clickhouse_url"`
	ClickHouseDatabase         string `json:"clickhouse_database"`
	ClickHouseUsername         string `json:"clickhouse_username"`
	ClickHousePassword         string `json:"clickhouse_password,omitempty"`
	ClickHousePasswordSet      bool   `json:"clickhouse_password_set"`
	PostgreSQLAuditHost        string `json:"postgres_audit_host"`
	PostgreSQLAuditPort        int    `json:"postgres_audit_port"`
	PostgreSQLAuditDatabase    string `json:"postgres_audit_database"`
	PostgreSQLAuditSchema      string `json:"postgres_audit_schema"`
	PostgreSQLAuditUsername    string `json:"postgres_audit_username"`
	PostgreSQLAuditPassword    string `json:"postgres_audit_password,omitempty"`
	PostgreSQLAuditPasswordSet bool   `json:"postgres_audit_password_set"`
	PostgreSQLAuditSSLMode     string `json:"postgres_audit_ssl_mode"`
	PostgreSQLAuditCAPath      string `json:"postgres_audit_ca_path"`
	RecordTechnicalSQL         *bool  `json:"record_technical_sql,omitempty"`
	DataSourceMaxPoolSize      int    `json:"datasource_max_pool_size"`
}

func (*ProxySetting) Get(c *gin.Context) {
	setting, err := model.LoadProxySetting()
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "查询运行设置失败", "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, proxySettingResponse(setting))
}

func (*ProxySetting) Save(c *gin.Context) {
	params := proxySettingPayload{}
	if err := c.ShouldBindJSON(&params); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "参数格式错误", "")
		return
	}
	if params.ProxyPort != 0 && (params.ProxyPort < 1 || params.ProxyPort > 65535) {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "代理端口必须在 1 到 65535 之间", "")
		return
	}
	if params.DataSourceMaxPoolSize != 0 && (params.DataSourceMaxPoolSize < 1 || params.DataSourceMaxPoolSize > model.MaxDataSourcePoolSize) {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "数据源连接池大小必须在 1 到 4096 之间", "")
		return
	}
	params.ProxyServerVersion = strings.TrimSpace(params.ProxyServerVersion)
	if !isValidProxyServerVersion(params.ProxyServerVersion) {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "服务器版本文案仅支持不超过64个可见 ASCII 字符", "")
		return
	}
	params.ProxyServerVersion = model.NormalizeProxyServerVersion(params.ProxyServerVersion)
	params.ProxyServerVersionSuffix = strings.TrimSpace(params.ProxyServerVersionSuffix)
	if !isValidProxyServerVersionSuffix(params.ProxyServerVersionSuffix) {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "Proxy 版本显示文案仅支持不超过128个可见 ASCII 字符", "")
		return
	}
	params.ProxyServerVersionSuffix = model.NormalizeProxyServerVersionSuffix(params.ProxyServerVersionSuffix)
	params.SQLAuditStorage = model.NormalizeSQLAuditStorage(params.SQLAuditStorage)
	params.ClickHouseURL = strings.TrimSpace(params.ClickHouseURL)
	params.ClickHouseDatabase = model.NormalizeClickHouseDatabase(params.ClickHouseDatabase)
	params.ClickHouseUsername = strings.TrimSpace(params.ClickHouseUsername)
	if len(params.ClickHouseURL) > 512 || len(params.ClickHouseUsername) > 128 || len(params.ClickHousePassword) > 255 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "ClickHouse 连接参数长度超出限制", "")
		return
	}
	params.PostgreSQLAuditHost = strings.TrimSpace(params.PostgreSQLAuditHost)
	params.PostgreSQLAuditPort = model.NormalizePostgresAuditPort(params.PostgreSQLAuditPort)
	params.PostgreSQLAuditDatabase = model.NormalizePostgresAuditIdentifier(params.PostgreSQLAuditDatabase, model.DefaultPostgresAuditDB)
	params.PostgreSQLAuditSchema = model.NormalizePostgresAuditIdentifier(params.PostgreSQLAuditSchema, model.DefaultPostgresAuditSchema)
	params.PostgreSQLAuditUsername = strings.TrimSpace(params.PostgreSQLAuditUsername)
	params.PostgreSQLAuditSSLMode = model.NormalizePostgresAuditSSLMode(params.PostgreSQLAuditSSLMode)
	params.PostgreSQLAuditCAPath = strings.TrimSpace(params.PostgreSQLAuditCAPath)
	if len(params.PostgreSQLAuditHost) > 255 || len(params.PostgreSQLAuditUsername) > 128 ||
		len(params.PostgreSQLAuditPassword) > 255 || len(params.PostgreSQLAuditCAPath) > 512 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "PostgreSQL 审计库连接参数长度超出限制", "")
		return
	}
	setting, err := model.LoadProxySetting()
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "读取运行设置失败", "")
		return
	}
	if params.ProxyPort != 0 {
		setting.ProxyPort = params.ProxyPort
	}
	if params.DataSourceMaxPoolSize != 0 {
		setting.DataSourceMaxPoolSize = params.DataSourceMaxPoolSize
	}
	setting.ProxyServerVersion = params.ProxyServerVersion
	setting.ProxyServerVersionSuffix = params.ProxyServerVersionSuffix
	setting.SQLAuditStorage = params.SQLAuditStorage
	setting.ClickHouseURL = params.ClickHouseURL
	setting.ClickHouseDatabase = params.ClickHouseDatabase
	setting.ClickHouseUsername = params.ClickHouseUsername
	if params.ClickHousePassword != "" {
		setting.ClickHousePassword = params.ClickHousePassword
	}
	setting.PostgreSQLAuditHost = params.PostgreSQLAuditHost
	setting.PostgreSQLAuditPort = params.PostgreSQLAuditPort
	setting.PostgreSQLAuditDatabase = params.PostgreSQLAuditDatabase
	setting.PostgreSQLAuditSchema = params.PostgreSQLAuditSchema
	setting.PostgreSQLAuditUsername = params.PostgreSQLAuditUsername
	setting.PostgreSQLAuditSSLMode = params.PostgreSQLAuditSSLMode
	setting.PostgreSQLAuditCAPath = params.PostgreSQLAuditCAPath
	if params.PostgreSQLAuditPassword != "" {
		setting.PostgreSQLAuditPassword = params.PostgreSQLAuditPassword
	}
	if params.RecordTechnicalSQL != nil {
		setting.RecordTechnicalSQL = *params.RecordTechnicalSQL
	}
	if setting.SQLAuditStorage == model.SQLAuditStorageClickHouse {
		client, err := clickhouse.New(clickhouse.Config{
			URL: setting.ClickHouseURL, Database: setting.ClickHouseDatabase,
			Username: setting.ClickHouseUsername, Password: setting.ClickHousePassword,
			Timeout: 5 * time.Second,
		})
		if err != nil {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, "ClickHouse 配置格式错误："+err.Error(), "")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		err = client.Ping(ctx)
		cancel()
		if err != nil {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, "ClickHouse 连接测试失败："+err.Error(), "")
			return
		}
	}
	if setting.SQLAuditStorage == model.SQLAuditStoragePostgres {
		auditDSN, err := setting.PostgresAuditDSN()
		if err != nil {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, "PostgreSQL 审计库配置错误："+err.Error(), "")
			return
		}
		auditDB, err := sql.Open("pgx", auditDSN)
		if err != nil {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, "PostgreSQL 审计库配置错误："+err.Error(), "")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		err = auditDB.PingContext(ctx)
		cancel()
		_ = auditDB.Close()
		if err != nil {
			response.Fail(c, consts.ValidatorParamsCheckFailCode, "PostgreSQL 审计库连接测试失败："+err.Error(), "")
			return
		}
	}
	if err := model.SaveProxySetting(setting); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "保存运行设置失败", "")
		return
	}
	saved, err := model.LoadProxySetting()
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "重新读取运行设置失败", "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, proxySettingResponse(saved))
}

func (*ProxySetting) RestartProcess(c *gin.Context) {
	if err := common.RequestProcessRestart(); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "请求重启进程失败："+err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, map[string]any{
		"status":      "restarting",
		"drain_time":  "30s",
		"restart_via": "systemd",
	})
}

func proxySettingResponse(setting model.CnfProxySettingModel) proxySettingPayload {
	return proxySettingPayload{
		ProxyPort:                  setting.ProxyPort,
		ProxyServerVersion:         setting.ProxyServerVersion,
		ProxyServerVersionSuffix:   setting.ProxyServerVersionSuffix,
		SQLAuditStorage:            setting.SQLAuditStorage,
		EffectiveSQLAuditStorage:   effectiveSQLAuditStorage(),
		ClickHouseURL:              setting.ClickHouseURL,
		ClickHouseDatabase:         setting.ClickHouseDatabase,
		ClickHouseUsername:         setting.ClickHouseUsername,
		ClickHousePasswordSet:      setting.ClickHousePassword != "",
		PostgreSQLAuditHost:        setting.PostgreSQLAuditHost,
		PostgreSQLAuditPort:        setting.PostgreSQLAuditPort,
		PostgreSQLAuditDatabase:    setting.PostgreSQLAuditDatabase,
		PostgreSQLAuditSchema:      setting.PostgreSQLAuditSchema,
		PostgreSQLAuditUsername:    setting.PostgreSQLAuditUsername,
		PostgreSQLAuditPasswordSet: setting.PostgreSQLAuditPassword != "",
		PostgreSQLAuditSSLMode:     setting.PostgreSQLAuditSSLMode,
		PostgreSQLAuditCAPath:      setting.PostgreSQLAuditCAPath,
		RecordTechnicalSQL:         &setting.RecordTechnicalSQL,
		DataSourceMaxPoolSize:      setting.DataSourceMaxPoolSize,
	}
}

func effectiveSQLAuditStorage() string {
	if clickhouse.ActiveConfig().Enabled() {
		return model.SQLAuditStorageClickHouse
	}
	if model.PostgreSQLSQLAuditRuntimeActive() {
		return model.SQLAuditStoragePostgres
	}
	return model.SQLAuditStorageMySQL
}

func isValidProxyServerVersion(value string) bool {
	if utf8.RuneCountInString(value) > model.MaxProxyServerVersionLength {
		return false
	}
	for _, each := range value {
		if each < 0x20 || each > 0x7E {
			return false
		}
	}
	return true
}

func isValidProxyServerVersionSuffix(value string) bool {
	if utf8.RuneCountInString(value) > model.MaxProxyServerVersionSuffixLength {
		return false
	}
	for _, each := range value {
		if each < 0x20 || each > 0x7E {
			return false
		}
	}
	return true
}
