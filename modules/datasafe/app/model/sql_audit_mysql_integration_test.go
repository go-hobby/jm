package model

import (
	"os"
	"testing"
	"time"

	"data-safe/app/global/variable"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSQLAuditMySQLSearchAndPagination(t *testing.T) {
	dsn := os.Getenv("JM_TEST_AUDIT_DSN")
	if dsn == "" {
		t.Skip("requires disposable MySQL audit database")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	previous := variable.GormDb
	variable.GormDb = db
	t.Cleanup(func() {
		variable.GormDb = previous
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	tests := []struct {
		name, search, status, operation string
	}{
		{"default", "", "", ""},
		{"search", "192", "", ""},
		{"search-rare", "zzzznotexist", "", ""},
		{"status", "", "success", ""},
		{"operation", "", "", "QUERY"},
	}
	for _, test := range tests {
		start := time.Now()
		rows, total, err := SQLAuditRecord{}.List(1, 10, test.status, test.search, test.operation, false)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if total < int64(len(rows)) {
			t.Fatalf("%s: total=%d rows=%d", test.name, total, len(rows))
		}
		t.Logf("%s: total=%d rows=%d elapsed=%s", test.name, total, len(rows), elapsed.Round(time.Millisecond))
	}
}
