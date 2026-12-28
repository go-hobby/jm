package model

import (
	"data-safe/app/global/variable"
	"gorm.io/gorm"
)

func sqlAuditReadDB() *gorm.DB {
	return variable.GormDb
}
