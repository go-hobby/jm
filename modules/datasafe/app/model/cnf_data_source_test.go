package model

import (
	"path/filepath"
	"testing"

	"data-safe/app/global/variable"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestEditDataSourcePersistsTLSDisabledZeroValues(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "sources.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&CnfDataSourceModel{}); err != nil {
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
	source := CnfDataSourceModel{
		Name: "pg", Type: "postgresql", Ip: "127.0.0.1", Port: 5432,
		Dbname: "app", Username: "user", Password: "secret",
		CreatedAt: 100, CaPath: "/old/ca.crt", PostgresSSLMode: "verify-full",
		TLSCertificateID: 9,
	}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	update := struct {
		Name             string `gorm:"name"`
		CaPath           string `gorm:"ca_path"`
		PostgresSSLMode  string `gorm:"postgres_ssl_mode"`
		TLSCertificateID int64  `gorm:"tls_certificate_id"`
		CreatedAt        int64  `gorm:"created_at"`
		UpdatedAt        int64  `gorm:"updated_at"`
	}{
		Name: source.Name, CaPath: "", PostgresSSLMode: "disable",
		TLSCertificateID: 0, CreatedAt: 0, UpdatedAt: 123,
	}
	if err := source.Edit(source.ID, update); err != nil {
		t.Fatal(err)
	}
	var stored CnfDataSourceModel
	if err := db.First(&stored, source.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.CaPath != "" || stored.PostgresSSLMode != "disable" ||
		stored.TLSCertificateID != 0 || stored.CreatedAt != 100 || stored.UpdatedAt != 123 {
		t.Fatalf("TLS disabled values were not persisted: %+v", stored)
	}
}
