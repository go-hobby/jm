package host

import (
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/app/tlsmanager"
	"data-safe/migrations"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupTLSHostTest(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("JM_TLS_MANAGED_DIR", filepath.Join(dir, "managed"))
	t.Setenv("JM_TLS_CA_CERT", filepath.Join(dir, "missing-ca.crt"))
	t.Setenv("JM_TLS_CA_KEY", filepath.Join(dir, "missing-ca.key"))
	t.Setenv("JM_FRONTEND_TLS_CERT", "/etc/jm/tls/frontend.crt")
	t.Setenv("JM_FRONTEND_TLS_KEY", "/etc/jm/tls/frontend.key")
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "config.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := migrations.Run(db); err != nil {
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
}

func TestLoadTLSRuntimeSettingsNeverFallsBackToEnvironment(t *testing.T) {
	setupTLSHostTest(t)
	settings, err := LoadTLSRuntimeSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.FrontendCert != "" || settings.FrontendKey != "" || !settings.FrontendAllowPlaintext {
		t.Fatalf("unexpected environment fallback TLS settings: %+v", settings)
	}
}

func TestLoadTLSRuntimeSettingsUsesPageCertificate(t *testing.T) {
	setupTLSHostTest(t)
	generated, err := tlsmanager.Generate("page-runtime", "jm frontend", []string{"127.0.0.1"}, 30)
	if err != nil {
		t.Fatal(err)
	}
	cert := model.CnfTLSCertificateModel{
		Name: "page-runtime", Source: model.TLSCertificateSourceGenerated,
		CertPath: generated.CertPath, KeyPath: generated.KeyPath, CAPath: generated.CAPath,
		Subject: generated.Info.Subject, Issuer: generated.Info.Issuer,
		SANs: generated.Info.SANs, Fingerprint: generated.Info.Fingerprint,
		NotBefore: generated.Info.NotBefore, NotAfter: generated.Info.NotAfter,
	}
	if err := model.AddTLSCertificate(&cert); err != nil {
		t.Fatal(err)
	}
	if err := model.SaveTLSSetting(model.CnfTLSSettingModel{
		FrontendCertificateID: cert.ID, FrontendMinVersion: "TLSv1.3",
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate a legacy row that still has configured=0. The page remains the
	// only source and must not fall back to process-level certificate paths.
	if err := variable.GormDb.Model(&model.CnfTLSSettingModel{}).
		Where("id = ?", 1).UpdateColumn("frontend_configured", 0).Error; err != nil {
		t.Fatal(err)
	}
	settings, err := LoadTLSRuntimeSettings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.FrontendCert != generated.CertPath || settings.FrontendKey != generated.KeyPath ||
		settings.FrontendMinVersion != "TLSv1.3" {
		t.Fatalf("page TLS settings were not loaded: %+v", settings)
	}
}
