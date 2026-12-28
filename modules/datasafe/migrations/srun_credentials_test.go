package migrations

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func openCredentialMigrationTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&cnfProxySetting{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestSeedClickHouseCredentialsFromSrunConf(t *testing.T) {
	path := filepath.Join(t.TempDir(), "srun.conf")
	content := "statistics_username=\"default\"\nstatistics_password=\"Srun=4000 #test\"\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JM_SRUN_CONF", path)
	db := openCredentialMigrationTestDB(t)
	if err := db.Create(&cnfProxySetting{ID: 1, SQLAuditStorage: "mysql", ClickHouseDatabase: "jm_audit"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := seedClickHouseCredentialsFromSrunConf(db); err != nil {
		t.Fatal(err)
	}
	var setting cnfProxySetting
	if err := db.First(&setting, 1).Error; err != nil {
		t.Fatal(err)
	}
	if setting.ClickHouseUsername != "default" || setting.ClickHousePassword != "Srun=4000 #test" {
		t.Fatalf("credentials = %q/%q", setting.ClickHouseUsername, setting.ClickHousePassword)
	}
	if setting.SQLAuditStorage != "mysql" {
		t.Fatalf("storage type = %q, want mysql", setting.SQLAuditStorage)
	}
}

func TestSeedClickHouseCredentialsDoesNotOverwritePageConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "srun.conf")
	if err := os.WriteFile(path, []byte("statistics_username=\"default\"\nstatistics_password=\"from-file\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JM_SRUN_CONF", path)
	db := openCredentialMigrationTestDB(t)
	if err := db.Create(&cnfProxySetting{
		ID: 1, SQLAuditStorage: "mysql", ClickHouseDatabase: "jm_audit",
		ClickHouseUsername: "configured-user", ClickHousePassword: "configured-password",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := seedClickHouseCredentialsFromSrunConf(db); err != nil {
		t.Fatal(err)
	}
	var setting cnfProxySetting
	if err := db.First(&setting, 1).Error; err != nil {
		t.Fatal(err)
	}
	if setting.ClickHouseUsername != "configured-user" || setting.ClickHousePassword != "configured-password" {
		t.Fatalf("existing credentials changed: %q/%q", setting.ClickHouseUsername, setting.ClickHousePassword)
	}
}

func TestSeedClickHouseCredentialsSkipsMissingFile(t *testing.T) {
	t.Setenv("JM_SRUN_CONF", filepath.Join(t.TempDir(), "missing.conf"))
	db := openCredentialMigrationTestDB(t)
	if err := db.Create(&cnfProxySetting{ID: 1, SQLAuditStorage: "mysql", ClickHouseDatabase: "jm_audit"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := seedClickHouseCredentialsFromSrunConf(db); err != nil {
		t.Fatal(err)
	}
}
