package audit

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

var auditColumnComments = map[string]map[string]string{
	"jm_sql_audit": {
		"id": "主键ID", "created_at": "审计时间", "username": "代理用户",
		"client_ip": "客户端IP", "transaction_id": "事务ID", "transaction_seq": "事务内序号",
		"database_name": "逻辑库名", "command": "MySQL命令", "operation": "SQL操作类型",
		"technical": "是否技术控制SQL", "success": "是否执行成功",
		"error_message": "错误信息", "duration_us": "执行耗时（微秒）",
		"affected_rows": "影响行数", "result_rows": "返回行数", "process_pid": "调用进程PID",
		"process_name": "调用进程名", "process_exe": "调用程序路径", "process_command": "调用命令",
	},
	"jm_sql_audit_content": {
		"audit_id": "SQL审计主键ID", "original_sql": "原始SQL", "executed_sql": "实际执行SQL",
	},
	"jm_encrypt_audit": {
		"id": "主键ID", "created_at": "审计时间", "username": "代理用户",
		"client_ip": "客户端IP", "database_name": "逻辑库名", "schema_name": "物理Schema",
		"table_name": "数据表名", "logical_column": "逻辑字段名", "physical_column": "物理字段名",
		"algorithm": "算法名称", "algorithm_id": "算法ID", "operation": "加解密操作",
		"value_count": "处理值数量", "primary_key": "主键JSON",
		"plain_value": "加密前明文或解密后明文", "cipher_value": "加密后密文或解密前密文",
		"value_hash": "去重摘要",
	},
}

type auditColumnMeta struct {
	name, columnType, dataType, nullable, extra, comment string
	defaultValue                                         sql.NullString
}

func applyAuditColumnComments(ctx context.Context, db *sql.DB) error {
	for table, wanted := range auditColumnComments {
		rows, err := db.QueryContext(ctx,
			`SELECT COLUMN_NAME, COLUMN_TYPE, DATA_TYPE, IS_NULLABLE, COLUMN_DEFAULT, EXTRA, COLUMN_COMMENT
			 FROM information_schema.COLUMNS
			 WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?
			 ORDER BY ORDINAL_POSITION`, table)
		if err != nil {
			return fmt.Errorf("load audit column metadata for %s: %w", table, err)
		}
		var columns []auditColumnMeta
		for rows.Next() {
			var item auditColumnMeta
			if err := rows.Scan(&item.name, &item.columnType, &item.dataType, &item.nullable, &item.defaultValue, &item.extra, &item.comment); err != nil {
				rows.Close()
				return err
			}
			columns = append(columns, item)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		var clauses []string
		for _, item := range columns {
			comment, ok := wanted[item.name]
			if !ok || comment == "" {
				return fmt.Errorf("missing audit column comment for %s.%s", table, item.name)
			}
			if item.comment == comment {
				continue
			}
			clause, err := auditModifyColumnClause(item, comment)
			if err != nil {
				return fmt.Errorf("build audit column comment for %s.%s: %w", table, item.name, err)
			}
			clauses = append(clauses, clause)
		}
		if len(clauses) == 0 {
			continue
		}
		statement := "ALTER TABLE `" + table + "` " + strings.Join(clauses, ", ")
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply audit column comments to %s: %w", table, err)
		}
	}
	return nil
}

func auditModifyColumnClause(item auditColumnMeta, comment string) (string, error) {
	extraLower := strings.ToLower(item.extra)
	if strings.Contains(extraLower, "generated") {
		return "", fmt.Errorf("generated columns are not supported by comment migration")
	}
	definition := "`" + strings.ReplaceAll(item.name, "`", "``") + "` " + item.columnType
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
				definition += " DEFAULT '" + strings.ReplaceAll(value, "'", "''") + "'"
			}
		default:
			definition += " DEFAULT '" + strings.ReplaceAll(value, "'", "''") + "'"
		}
	}
	if strings.Contains(extraLower, "auto_increment") {
		definition += " AUTO_INCREMENT"
	}
	definition += " COMMENT '" + strings.ReplaceAll(comment, "'", "''") + "'"
	return "MODIFY COLUMN " + definition, nil
}
