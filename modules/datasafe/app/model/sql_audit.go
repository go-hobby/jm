package model

import (
	"data-safe/app/global/variable"
	"strings"

	"gorm.io/gorm"
)

type SQLAuditRecord struct {
	ID             int64  `json:"id" gorm:"primaryKey"`
	CreatedAt      string `json:"created_at" gorm:"created_at"`
	Username       string `json:"username" gorm:"username"`
	ClientIP       string `json:"client_ip" gorm:"client_ip"`
	TransactionID  string `json:"transaction_id" gorm:"transaction_id"`
	TransactionSeq int    `json:"transaction_seq" gorm:"transaction_seq"`
	DatabaseName   string `json:"database_name" gorm:"database_name"`
	Command        string `json:"command" gorm:"command"`
	Operation      string `json:"operation" gorm:"operation"`
	Technical      bool   `json:"technical" gorm:"technical"`
	OriginalSQL    string `json:"original_sql" gorm:"original_sql"`
	ExecutedSQL    string `json:"executed_sql" gorm:"executed_sql"`
	Success        bool   `json:"success" gorm:"success"`
	ErrorMessage   string `json:"error_message" gorm:"error_message"`
	DurationUS     int64  `json:"duration_us" gorm:"duration_us"`
	AffectedRows   int64  `json:"affected_rows" gorm:"affected_rows"`
	ResultRows     int64  `json:"result_rows" gorm:"result_rows"`
	CallerPID      int64  `json:"process_pid" gorm:"column:process_pid"`
	ProcessName    string `json:"process_name" gorm:"process_name"`
	ProcessExe     string `json:"process_exe" gorm:"process_exe"`
	ProcessCommand string `json:"process_command" gorm:"process_command"`
}

func (*SQLAuditRecord) TableName() string {
	return "jm_sql_audit"
}

func (SQLAuditRecord) List(page, size int, status, search, operation string, includeTechnical ...bool) ([]SQLAuditRecord, int64, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	if client, enabled, err := clickHouseAuditClient(); err != nil {
		return nil, 0, err
	} else if enabled {
		return SQLAuditRecord{}.listClickHouse(client, page, size, status, search, operation, len(includeTechnical) > 0 && includeTechnical[0])
	}
	filteredQuery := func() *gorm.DB {
		query := variable.GormDb.Table("jm_sql_audit")
		switch strings.ToUpper(strings.TrimSpace(operation)) {
		case "QUERY", "INSERT", "UPDATE", "DELETE", "DDL", "CONTROL", "OTHER":
			query = query.Where("operation = ?", strings.ToUpper(strings.TrimSpace(operation)))
		}
		switch status {
		case "success":
			query = query.Where("success = ?", true)
		case "failed":
			query = query.Where("success = ?", false)
		}
		if search != "" {
			pattern := "%" + search + "%"
			if SQLAuditEncryptionEnabled() {
				query = query.Where("(username LIKE ? OR client_ip LIKE ? OR process_name LIKE ? OR process_exe LIKE ? OR process_command LIKE ? OR transaction_id LIKE ? OR database_name LIKE ? OR operation LIKE ?)",
					pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern)
			} else {
				query = query.Where("(username LIKE ? OR client_ip LIKE ? OR process_name LIKE ? OR process_exe LIKE ? OR process_command LIKE ? OR transaction_id LIKE ? OR database_name LIKE ? OR original_sql LIKE ? OR executed_sql LIKE ?)",
					pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern)
			}
		}
		return query
	}
	var total int64
	include := len(includeTechnical) > 0 && includeTechnical[0]
	countQuery := func() *gorm.DB {
		query := filteredQuery()
		if variable.GormDb.Dialector.Name() == "mysql" && search == "" {
			index := "idx_jm_sql_audit_technical_operation_status"
			if strings.TrimSpace(operation) == "" && strings.TrimSpace(status) != "" {
				index = "idx_jm_sql_audit_technical_status_operation"
			}
			query = query.Table("jm_sql_audit FORCE INDEX (" + index + ")")
		}
		return query
	}
	if include {
		for _, technical := range []bool{false, true} {
			var part int64
			if err := countQuery().Where("technical = ?", technical).Count(&part).Error; err != nil {
				return nil, 0, err
			}
			total += part
		}
	} else {
		if err := countQuery().Where("technical = ?", false).Count(&total).Error; err != nil {
			return nil, 0, err
		}
	}
	rows := make([]SQLAuditRecord, 0)
	query := filteredQuery()
	if !include {
		query = query.Where("technical = ?", false)
	}
	if err := query.Order("id DESC").Limit(size).Offset((page - 1) * size).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	if err := decryptSQLAuditRows(rows); err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ListTransaction returns the complete captured SQL sequence for one
// transaction batch, in execution order.
func (SQLAuditRecord) ListTransaction(transactionID string, limit int) ([]SQLAuditRecord, error) {
	if limit < 1 || limit > 500 {
		limit = 500
	}
	if client, enabled, err := clickHouseAuditClient(); err != nil {
		return nil, err
	} else if enabled {
		return SQLAuditRecord{}.listTransactionClickHouse(client, transactionID, limit)
	}
	rows := make([]SQLAuditRecord, 0)
	err := variable.GormDb.Table("jm_sql_audit").
		Where("transaction_id = ?", transactionID).
		Order("transaction_seq ASC, id ASC").
		Limit(limit).
		Scan(&rows).Error
	if err == nil {
		err = decryptSQLAuditRows(rows)
	}
	return rows, err
}
