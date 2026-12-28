package model

import (
	"fmt"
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

type SQLAuditContentRecord struct {
	AuditID     int64  `json:"audit_id" gorm:"column:audit_id;primaryKey;autoIncrement:false"`
	OriginalSQL string `json:"original_sql" gorm:"column:original_sql"`
	ExecutedSQL string `json:"executed_sql" gorm:"column:executed_sql"`
}

func (*SQLAuditContentRecord) TableName() string {
	return "jm_sql_audit_content"
}

func (*SQLAuditRecord) TableName() string {
	return "jm_sql_audit"
}

const sqlAuditMetadataColumns = "a.id,a.created_at,a.username,a.client_ip,a.transaction_id,a.transaction_seq,a.database_name,a.command,a.operation,a.technical,a.success,a.error_message,a.duration_us,a.affected_rows,a.result_rows,a.process_pid,a.process_name,a.process_exe,a.process_command"

func sqlAuditIndexHint(db *gorm.DB, encrypted bool, status, search, operation string, count bool) string {
	if db == nil || db.Dialector.Name() != "mysql" {
		return ""
	}
	if search != "" {
		if !encrypted {
			return ""
		}
		return " FORCE INDEX (idx_jm_sql_audit_search)"
	}
	if !count {
		return ""
	}
	if strings.TrimSpace(operation) != "" {
		return " FORCE INDEX (idx_jm_sql_audit_technical_operation_status)"
	}
	if strings.TrimSpace(status) != "" {
		return " FORCE INDEX (idx_jm_sql_audit_search)"
	}
	// The search index is much wider than needed for an unfiltered count.
	// Both indexes cover technical=false, while this one is significantly
	// narrower and reduces the number of index pages that must be scanned.
	return " FORCE INDEX (idx_jm_sql_audit_technical_operation_status)"
}

func filteredSQLAuditQuery(db *gorm.DB, status, operation, search string, encrypted, joinContent bool, indexHint string) *gorm.DB {
	query := db.Table("jm_sql_audit AS a" + indexHint)
	if joinContent {
		query = query.Joins("JOIN jm_sql_audit_content AS c ON c.audit_id = a.id")
	}
	switch strings.ToUpper(strings.TrimSpace(operation)) {
	case "QUERY", "INSERT", "UPDATE", "DELETE", "DDL", "CONTROL", "OTHER":
		query = query.Where("a.operation = ?", strings.ToUpper(strings.TrimSpace(operation)))
	}
	switch status {
	case "success":
		query = query.Where("a.success = ?", true)
	case "failed":
		query = query.Where("a.success = ?", false)
	}
	if search != "" {
		pattern := "%" + search + "%"
		if encrypted {
			query = query.Where("(a.username LIKE ? OR a.client_ip LIKE ? OR a.process_name LIKE ? OR a.transaction_id LIKE ? OR a.database_name LIKE ? OR a.operation LIKE ?)",
				pattern, pattern, pattern, pattern, pattern, pattern)
		} else {
			query = query.Where("(a.username LIKE ? OR a.client_ip LIKE ? OR a.process_name LIKE ? OR a.process_exe LIKE ? OR a.process_command LIKE ? OR a.transaction_id LIKE ? OR a.database_name LIKE ? OR c.original_sql LIKE ? OR c.executed_sql LIKE ?)",
				pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern, pattern)
		}
	}
	return query
}

func hydrateSQLAuditContent(db *gorm.DB, rows []SQLAuditRecord) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	var contents []SQLAuditContentRecord
	if err := db.Table("jm_sql_audit_content").
		Where("audit_id IN ?", ids).Find(&contents).Error; err != nil {
		return err
	}
	byID := make(map[int64]SQLAuditContentRecord, len(contents))
	for _, content := range contents {
		byID[content.AuditID] = content
	}
	for index := range rows {
		if content, ok := byID[rows[index].ID]; ok {
			rows[index].OriginalSQL = content.OriginalSQL
			rows[index].ExecutedSQL = content.ExecutedSQL
		}
	}
	return nil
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
	encrypted := SQLAuditEncryptionEnabled()
	joinContent := search != "" && !encrypted
	var total int64
	include := len(includeTechnical) > 0 && includeTechnical[0]
	readDB := sqlAuditReadDB()
	if readDB == nil {
		return nil, 0, fmt.Errorf("SQL audit database is unavailable")
	}
	countHint := sqlAuditIndexHint(readDB, encrypted, status, search, operation, true)
	countQuery := func(technical *bool) *gorm.DB {
		query := filteredSQLAuditQuery(readDB, status, operation, search, encrypted, joinContent, countHint)
		if technical != nil {
			query = query.Where("a.technical = ?", *technical)
		}
		return query
	}
	if include {
		// A single count over both technical and business records costs less
		// than scanning the same large table twice and gives the same total.
		if err := countQuery(nil).Count(&total).Error; err != nil {
			return nil, 0, err
		}
	} else {
		value := false
		if err := countQuery(&value).Count(&total).Error; err != nil {
			return nil, 0, err
		}
	}
	rows := make([]SQLAuditRecord, 0)
	listHint := sqlAuditIndexHint(readDB, encrypted, status, search, operation, false)
	query := filteredSQLAuditQuery(readDB, status, operation, search, encrypted, joinContent, listHint)
	if !include {
		query = query.Where("a.technical = ?", false)
	}
	if err := query.Select(sqlAuditMetadataColumns).Order("a.id DESC").Limit(size).Offset((page - 1) * size).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	if err := hydrateSQLAuditContent(readDB, rows); err != nil {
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
	readDB := sqlAuditReadDB()
	if readDB == nil {
		return nil, fmt.Errorf("SQL audit database is unavailable")
	}
	err := readDB.Table("jm_sql_audit AS a").
		Select(sqlAuditMetadataColumns).
		Where("a.transaction_id = ?", transactionID).
		Order("a.transaction_seq ASC, a.id ASC").
		Limit(limit).
		Scan(&rows).Error
	if err == nil {
		err = hydrateSQLAuditContent(readDB, rows)
	}
	if err == nil {
		err = decryptSQLAuditRows(rows)
	}
	return rows, err
}
