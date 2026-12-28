package migrations

import (
	"os"
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPostgresMigrations(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_CONTROL_DSN"))
	if dsn == "" {
		t.Skip("requires JM_TEST_POSTGRES_CONTROL_DSN")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if err := Run(db); err != nil {
		t.Fatalf("run PostgreSQL DataSafe migrations: %v", err)
	}
	if err := Run(db); err != nil {
		t.Fatalf("repeat PostgreSQL DataSafe migrations: %v", err)
	}
	for _, model := range append(dataSafeSchemaModels(), &schemaMigrationRecord{}) {
		if !db.Migrator().HasTable(model) {
			t.Fatalf("missing PostgreSQL control table for %T", model)
		}
	}
	var admin ssUser
	if err := db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatalf("default admin: %v", err)
	}
	var migrations int64
	if err := db.Model(&schemaMigrationRecord{}).Count(&migrations).Error; err != nil {
		t.Fatal(err)
	}
	if migrations != int64(len(registeredMigrations)) {
		t.Fatalf("applied migrations = %d, want %d", migrations, len(registeredMigrations))
	}
}
