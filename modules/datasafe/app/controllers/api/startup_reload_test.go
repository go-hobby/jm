package api

import (
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/migrations"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestReloadProxyOnStartupGeneratesConfigAndRestartsLocalProxy(t *testing.T) {
	tempDir := t.TempDir()
	confDir := filepath.Join(tempDir, "conf")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatal(err)
	}

	db, err := gorm.Open(sqlite.Open(filepath.Join(tempDir, "config.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := migrations.Run(db); err != nil {
		t.Fatal(err)
	}
	previousDB := variable.GormDb
	previousConf := variable.Conf
	previousEncryptDir := variable.EncryptDir
	previousRestartVersion := restartVersion
	variable.GormDb = db
	variable.Conf = map[string]string{"serverip": ""}
	variable.EncryptDir = tempDir + string(os.PathSeparator)
	if err := model.SaveProxySetting(model.CnfProxySettingModel{
		SQLShow:                  1,
		SystemLogLevel:           model.ProxyLogLevelInfo,
		CommandExecutorSize:      300,
		ProxyServerVersion:       "5.7.22-SrunDataSecurity 1.4.3",
		ProxyServerVersionSuffix: "ShardingSphere-Proxy {proxyVersion}",
	}); err != nil {
		t.Fatalf("SaveProxySetting: %v", err)
	}
	restartVersion = -1
	t.Cleanup(func() {
		variable.GormDb = previousDB
		variable.Conf = previousConf
		variable.EncryptDir = previousEncryptDir
		restartVersion = previousRestartVersion
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	reloadMarker := filepath.Join(tempDir, "reload-proxy")
	t.Setenv("SRUN_PROXY_RELOAD_MODE", "container")
	t.Setenv("SRUN_PROXY_RELOAD_FILE", reloadMarker)

	if err := ReloadProxyOnStartup(); err != nil {
		t.Fatalf("ReloadProxyOnStartup: %v", err)
	}
	if _, err := os.Stat(reloadMarker); err != nil {
		t.Fatalf("local Proxy reload signal was not created: %v", err)
	}
	globalConfig := filepath.Join(confDir, "global.yaml")
	if _, err := os.Stat(globalConfig); err != nil {
		t.Fatalf("global.yaml was not generated: %v", err)
	}
	content, err := os.ReadFile(globalConfig)
	if err != nil {
		t.Fatalf("read global.yaml: %v", err)
	}
	for _, expected := range []string{
		"proxy-server-version: 5.7.22-SrunDataSecurity 1.4.3",
		"proxy-server-version-suffix: ShardingSphere-Proxy {proxyVersion}",
	} {
		if !strings.Contains(string(content), expected) {
			t.Fatalf("global.yaml does not contain %q:\n%s", expected, content)
		}
	}
	for _, retired := range []string{"sql-show:", "system-log-level:", "proxy-command-executor-size:"} {
		if strings.Contains(string(content), retired) {
			t.Fatalf("global.yaml still contains retired setting %q:\n%s", retired, content)
		}
	}
}
