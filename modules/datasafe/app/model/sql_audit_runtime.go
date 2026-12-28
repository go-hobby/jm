package model

import (
	"fmt"
	"strings"
	"sync"

	"data-safe/app/global/variable"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var (
	sqlAuditPostgresMu sync.RWMutex
	sqlAuditPostgresDB *gorm.DB
)

func ConfigurePostgreSQLSQLAuditRuntime(dsn string) error {
	sqlAuditPostgresMu.Lock()
	defer sqlAuditPostgresMu.Unlock()
	if sqlAuditPostgresDB != nil {
		if sqlDB, err := sqlAuditPostgresDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		sqlAuditPostgresDB = nil
	}
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		SkipDefaultTransaction: true,
		Logger:                 logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return fmt.Errorf("open PostgreSQL SQL audit database: %w", err)
	}
	sqlAuditPostgresDB = db
	return nil
}

func sqlAuditReadDB() *gorm.DB {
	sqlAuditPostgresMu.RLock()
	defer sqlAuditPostgresMu.RUnlock()
	if sqlAuditPostgresDB != nil {
		return sqlAuditPostgresDB
	}
	return variable.GormDb
}

func PostgreSQLSQLAuditRuntimeActive() bool {
	sqlAuditPostgresMu.RLock()
	defer sqlAuditPostgresMu.RUnlock()
	return sqlAuditPostgresDB != nil
}
