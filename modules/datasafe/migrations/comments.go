package migrations

import (
	"database/sql"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

var schemaColumnComments = map[string]map[string]string{
	"cnf_algo": {
		"id": "主键ID", "name": "算法名称", "value": "算法标识", "keys": "算法密钥",
		"created_at": "创建时间戳", "updated_at": "更新时间戳",
		"is_support": "是否支持模糊查询", "type": "算法类型：1加密，2脱敏",
		"desc": "算法说明", "default": "是否为系统默认算法", "achieve": "是否启用",
	},
	"cnf_data_source": {
		"id": "主键ID", "name": "数据源名称", "type": "数据库类型",
		"ip": "数据库地址", "port": "数据库端口", "created_at": "创建时间戳",
		"updated_at": "更新时间戳", "dbname": "物理数据库名", "schema": "逻辑Schema名",
		"username": "数据库连接账号", "password": "数据库连接密码",
		"ca_path": "CA证书路径", "truststore_path": "信任库路径（兼容字段）",
		"mysql_tls_version": "最低TLS版本",
		"postgres_ssl_mode": "PostgreSQL SSL模式", "tls_certificate_id": "关联TLS证书ID",
	},
	"cnf_sharding_sphere": {
		"id": "主键ID", "username": "代理访问账号", "password": "代理访问密码",
		"created_at": "创建时间戳", "updated_at": "更新时间戳", "name": "应用名称",
		"data_source_id": "默认数据源ID", "data_source_ids": "授权数据源ID列表JSON",
		"white_list": "访问白名单", "black_list": "访问黑名单",
	},
	"cnf_strategy": {
		"id": "主键ID", "data_source_id": "数据源ID", "table": "数据表名",
		"columns": "字段名", "algo_id": "算法ID", "created_at": "创建时间戳",
		"updated_at": "更新时间戳", "type": "字段类型", "number": "保留或遮盖位数",
		"status": "策略状态：1启用，0停用", "data_count": "已处理数据量",
		"n": "前N位参数", "m": "后M位参数", "special_char": "特殊字符",
		"replace_char": "替换字符", "algo_type": "算法类别：1加密，2脱敏",
	},
	"cnf_strategy_audit_log": {
		"id": "主键ID", "request_id": "操作请求ID", "operation": "操作类型",
		"phase": "执行阶段", "result": "执行结果", "error_message": "错误信息",
		"actor_user_id": "操作人用户ID", "actor_role_id": "操作人角色ID",
		"actor_ip": "操作来源IP", "strategies_json": "策略快照JSON",
		"algorithms_json": "算法快照JSON", "ddl_json": "DDL执行结果JSON",
		"created_at": "创建时间",
	},
	"cnf_task": {
		"id": "主键ID", "task_id": "任务编号", "type": "任务类型：1加密，2解密，3旧版备份",
		"algo_id": "算法ID（兼容字段）", "created_at": "创建时间戳", "updated_at": "更新时间戳",
		"data_count": "处理数据量", "status": "任务状态", "data_source_id": "数据源ID",
		"strategy_ids": "策略ID列表", "prop": "执行进度百分比", "duration": "执行耗时（秒）",
	},
	"cnf_backup_schedule": {
		"id": "主键ID", "data_source_id": "数据源ID", "enabled": "是否启用",
		"cron_expression": "Cron执行表达式", "retention_days": "备份保留天数",
		"last_run_at": "上次执行时间", "next_run_at": "下次执行时间",
		"last_status": "上次执行状态", "last_message": "上次执行信息",
		"created_at": "创建时间戳", "updated_at": "更新时间戳",
	},
	"cnf_backup_record": {
		"id": "主键ID", "data_source_id": "数据源ID", "file_name": "备份文件名",
		"file_size": "备份文件大小（字节）", "trigger_type": "触发方式", "status": "备份状态",
		"error_message": "错误信息", "tables_json": "备份表清单JSON",
		"restore_status": "恢复状态", "restore_message": "恢复信息",
		"started_at": "开始时间", "completed_at": "完成时间", "restored_at": "恢复时间",
		"duration": "执行耗时（秒）", "created_at": "创建时间戳",
	},
	"cnf_task_error_log": {
		"id": "主键ID", "task_id": "任务编号", "error_key": "错误聚合键",
		"error_code": "数据库错误码", "category": "错误分类", "error_message": "错误信息",
		"operation_name": "执行操作名称", "sample_sql": "示例SQL",
		"occurrences": "出现次数", "first_seen_at": "首次出现时间",
		"last_seen_at": "最后出现时间",
	},
	"cnf_proxy_setting": {
		"id": "主键ID", "proxy_port": "代理监听端口", "sql_show": "SQL日志开关（兼容字段）",
		"system_log_level": "系统日志级别（兼容字段）", "command_executor_size": "命令执行线程数（兼容字段）",
		"proxy_server_version": "MySQL握手版本", "proxy_server_version_suffix": "MySQL握手版本后缀",
		"sql_audit_storage": "SQL审计存储类型", "clickhouse_url": "ClickHouse地址",
		"clickhouse_database": "ClickHouse数据库", "clickhouse_username": "ClickHouse账号",
		"clickhouse_password": "ClickHouse密码", "postgres_audit_host": "PostgreSQL审计库地址",
		"postgres_audit_port": "PostgreSQL审计库端口", "postgres_audit_database": "PostgreSQL审计库名",
		"postgres_audit_schema": "PostgreSQL审计Schema", "postgres_audit_username": "PostgreSQL审计账号",
		"postgres_audit_password": "PostgreSQL审计密码", "postgres_audit_ssl_mode": "PostgreSQL审计SSL模式",
		"postgres_audit_ca_path": "PostgreSQL审计CA证书路径", "record_technical_sql": "是否记录技术控制SQL",
		"datasource_max_pool_size": "后端连接池上限",
		"created_at":               "创建时间戳", "updated_at": "更新时间戳",
	},
	"cnf_tls_certificate": {
		"id": "主键ID", "name": "证书名称", "source": "证书来源",
		"cert_path": "证书文件路径", "key_path": "私钥文件路径", "ca_path": "CA证书路径",
		"subject": "证书主体", "issuer": "签发者", "sans": "SAN列表",
		"fingerprint": "SHA-256指纹", "not_before": "生效时间", "not_after": "过期时间",
		"created_at": "创建时间戳", "updated_at": "更新时间戳",
	},
	"cnf_tls_setting": {
		"id": "主键ID", "frontend_configured": "是否由页面管理3307 TLS（兼容字段）",
		"frontend_certificate_id": "当前3307证书ID", "frontend_allow_plaintext": "是否允许明文连接",
		"frontend_min_version": "最低TLS版本", "updated_at": "更新时间戳",
	},
	"rabc_menu": {
		"id": "主键ID", "name": "权限名称", "parent": "父级权限ID", "path": "前端路由",
		"url": "接口地址", "order": "排序号", "created_at": "创建时间戳",
		"icon": "图标名称", "method": "HTTP方法", "is_menu": "是否为导航菜单",
	},
	"rabc_permission": {
		"id": "主键ID", "role_id": "角色ID", "menu_ids": "权限ID列表",
		"created_at": "创建时间戳", "description": "权限说明",
	},
	"rabc_role": {
		"id": "主键ID", "name": "角色名称", "created_at": "创建时间戳", "description": "角色说明",
	},
	"ss_count": {
		"key": "统计指标键", "value": "统计值", "created_at": "创建时间戳", "updated_at": "更新时间戳",
	},
	"ss_count_time": {
		"id": "主键ID", "key": "统计指标键", "value": "统计值", "created_at": "统计时间戳",
	},
	"ss_user": {
		"id": "主键ID", "username": "登录账号", "real_name": "姓名", "password": "密码摘要",
		"created_at": "创建时间戳", "updated_at": "更新时间戳", "user_role": "角色ID", "status": "账号状态",
	},
	"ss_license": {
		"license_code": "授权码", "id": "主键ID", "created_at": "创建时间戳", "machine_id": "机器码",
	},
	"schema_migrations": {
		"version": "迁移版本", "checksum": "迁移校验和", "applied_at": "执行时间",
	},
}

type mysqlColumnMetadata struct {
	name, columnType, dataType, nullable, extra, comment string
	defaultValue                                         sql.NullString
}

func applyAllSchemaColumnComments(db *gorm.DB) error {
	if db.Dialector.Name() != "mysql" {
		return nil
	}
	models := append(dataSafeSchemaModels(), &schemaMigrationRecord{})
	for _, model := range models {
		if err := applyModelColumnComments(db, model); err != nil {
			return err
		}
	}
	return nil
}

func applyModelColumnComments(db *gorm.DB, model any) error {
	if db.Dialector.Name() != "mysql" || !db.Migrator().HasTable(model) {
		return nil
	}
	statement := &gorm.Statement{DB: db}
	if err := statement.Parse(model); err != nil {
		return err
	}
	table := statement.Schema.Table
	wanted, ok := schemaColumnComments[table]
	if !ok {
		return nil
	}
	rows, err := db.Raw(
		`SELECT COLUMN_NAME, COLUMN_TYPE, DATA_TYPE, IS_NULLABLE, COLUMN_DEFAULT, EXTRA, COLUMN_COMMENT
		 FROM information_schema.COLUMNS
		 WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?
		 ORDER BY ORDINAL_POSITION`, table,
	).Rows()
	if err != nil {
		return fmt.Errorf("load column metadata for %s: %w", table, err)
	}
	var metadata []mysqlColumnMetadata
	for rows.Next() {
		var item mysqlColumnMetadata
		if err := rows.Scan(&item.name, &item.columnType, &item.dataType, &item.nullable, &item.defaultValue, &item.extra, &item.comment); err != nil {
			rows.Close()
			return err
		}
		metadata = append(metadata, item)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	clauses := make([]string, 0, len(metadata))
	for _, item := range metadata {
		comment, exists := wanted[item.name]
		if !exists || comment == "" {
			return fmt.Errorf("missing column comment for %s.%s", table, item.name)
		}
		if item.comment == comment {
			continue
		}
		clause, err := mysqlModifyColumnClause(item, comment)
		if err != nil {
			return fmt.Errorf("build column comment for %s.%s: %w", table, item.name, err)
		}
		clauses = append(clauses, clause)
	}
	if len(clauses) == 0 {
		return nil
	}
	alter := fmt.Sprintf("ALTER TABLE %s %s", quoteMySQLIdentifier(table), strings.Join(clauses, ", "))
	if err := db.Exec(alter).Error; err != nil {
		return fmt.Errorf("apply column comments to %s: %w", table, err)
	}
	return nil
}

func mysqlModifyColumnClause(item mysqlColumnMetadata, comment string) (string, error) {
	extraLower := strings.ToLower(item.extra)
	if strings.Contains(extraLower, "generated") {
		return "", fmt.Errorf("generated columns are not supported by comment migration")
	}
	definition := quoteMySQLIdentifier(item.name) + " " + item.columnType
	if item.nullable == "NO" {
		definition += " NOT NULL"
	} else {
		definition += " NULL"
	}
	if item.defaultValue.Valid {
		value := item.defaultValue.String
		switch strings.ToLower(item.dataType) {
		case "tinyint", "smallint", "mediumint", "int", "integer", "bigint", "decimal", "numeric", "float", "double", "bit":
			definition += " DEFAULT " + value
		case "datetime", "timestamp":
			if strings.HasPrefix(strings.ToLower(value), "current_timestamp") {
				definition += " DEFAULT " + value
			} else {
				definition += " DEFAULT " + quoteSQLString(value)
			}
		default:
			definition += " DEFAULT " + quoteSQLString(value)
		}
	}
	if strings.Contains(extraLower, "auto_increment") {
		definition += " AUTO_INCREMENT"
	}
	if position := strings.Index(extraLower, "on update "); position >= 0 {
		definition += " ON UPDATE " + item.extra[position+len("on update "):]
	}
	definition += " COMMENT " + quoteSQLString(comment)
	return "MODIFY COLUMN " + definition, nil
}

func quoteMySQLIdentifier(value string) string {
	return "`" + strings.ReplaceAll(value, "`", "``") + "`"
}

func quoteSQLString(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
