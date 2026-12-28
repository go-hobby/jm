package model

import (
	"fmt"
	"strings"

	dsgorm "data-safe/utils/gorm"
)

func (setting CnfProxySettingModel) PostgresAuditDSN() (string, error) {
	host := strings.TrimSpace(setting.PostgreSQLAuditHost)
	database := strings.TrimSpace(setting.PostgreSQLAuditDatabase)
	username := strings.TrimSpace(setting.PostgreSQLAuditUsername)
	if host == "" || database == "" || username == "" {
		return "", fmt.Errorf("PostgreSQL 审计库地址、数据库和用户名不能为空")
	}
	schema := strings.TrimSpace(setting.PostgreSQLAuditSchema)
	if schema == "" {
		schema = DefaultPostgresAuditSchema
	}
	return dsgorm.BuildPostgresDSNWithOptions(
		username,
		setting.PostgreSQLAuditPassword,
		host,
		NormalizePostgresAuditPort(setting.PostgreSQLAuditPort),
		database,
		schema,
		"5s",
		NormalizePostgresAuditSSLMode(setting.PostgreSQLAuditSSLMode),
		strings.TrimSpace(setting.PostgreSQLAuditCAPath),
		"",
		"",
	), nil
}
