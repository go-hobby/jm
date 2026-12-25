package model

import "data-safe/app/global/variable"

type SQLAuditRecord struct {
	ID           int64  `json:"id" gorm:"primaryKey"`
	CreatedAt    string `json:"created_at" gorm:"created_at"`
	Username     string `json:"username" gorm:"username"`
	ClientIP     string `json:"client_ip" gorm:"client_ip"`
	DatabaseName string `json:"database_name" gorm:"database_name"`
	Command      string `json:"command" gorm:"command"`
	OriginalSQL  string `json:"original_sql" gorm:"original_sql"`
	ExecutedSQL  string `json:"executed_sql" gorm:"executed_sql"`
	Success      bool   `json:"success" gorm:"success"`
	ErrorMessage string `json:"error_message" gorm:"error_message"`
	DurationUS   int64  `json:"duration_us" gorm:"duration_us"`
	AffectedRows int64  `json:"affected_rows" gorm:"affected_rows"`
	ResultRows   int64  `json:"result_rows" gorm:"result_rows"`
}

func (*SQLAuditRecord) TableName() string {
	return "jm_sql_audit"
}

func (SQLAuditRecord) List(page, size int, status, search string) ([]SQLAuditRecord, int64, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	query := variable.GormDb.Table("jm_sql_audit")
	switch status {
	case "success":
		query = query.Where("success = ?", true)
	case "failed":
		query = query.Where("success = ?", false)
	}
	if search != "" {
		pattern := "%" + search + "%"
		query = query.Where("(username LIKE ? OR client_ip LIKE ? OR database_name LIKE ? OR original_sql LIKE ? OR executed_sql LIKE ?)", pattern, pattern, pattern, pattern, pattern)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]SQLAuditRecord, 0)
	if err := query.Order("id DESC").Limit(size).Offset((page - 1) * size).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}
