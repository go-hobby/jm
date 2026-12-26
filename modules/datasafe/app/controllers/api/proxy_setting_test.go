package api

import (
	"bytes"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/migrations"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestProxySettingSaveAndGet(t *testing.T) {
	tempDir := t.TempDir()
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
	variable.GormDb = db
	t.Cleanup(func() {
		variable.GormDb = previousDB
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	gin.SetMode(gin.TestMode)
	saveRecorder := httptest.NewRecorder()
	saveContext, _ := gin.CreateTestContext(saveRecorder)
	saveContext.Request = httptest.NewRequest(http.MethodPut, "/admin/proxy-settings",
		bytes.NewBufferString(`{"sql_show":true,"system_log_level":"INFO","command_executor_size":260,"proxy_server_version":"5.7.22-SrunDataSecurity 1.4.3","proxy_server_version_suffix":"-ShardingSphere-Proxy {proxyVersion}"}`))
	saveContext.Request.Header.Set("Content-Type", "application/json")
	(&ProxySetting{}).Save(saveContext)
	if saveRecorder.Code != http.StatusOK {
		t.Fatalf("save status code = %d, body = %s", saveRecorder.Code, saveRecorder.Body.String())
	}

	getRecorder := httptest.NewRecorder()
	getContext, _ := gin.CreateTestContext(getRecorder)
	getContext.Request = httptest.NewRequest(http.MethodGet, "/admin/proxy-settings", nil)
	(&ProxySetting{}).Get(getContext)
	if getRecorder.Code != http.StatusOK {
		t.Fatalf("get status code = %d, body = %s", getRecorder.Code, getRecorder.Body.String())
	}

	setting, err := model.LoadProxySetting()
	if err != nil {
		t.Fatal(err)
	}
	if setting.SQLShow != 1 || setting.SystemLogLevel != model.ProxyLogLevelInfo || setting.CommandExecutorSize != 260 ||
		setting.ProxyServerVersion != "5.7.22-SrunDataSecurity 1.4.3" ||
		setting.ProxyServerVersionSuffix != "ShardingSphere-Proxy {proxyVersion}" {
		t.Fatalf("unexpected saved proxy setting: %#v", setting)
	}
}

func TestProxySettingRejectsInvalidLogLevel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPut, "/admin/proxy-settings",
		bytes.NewBufferString(`{"sql_show":false,"system_log_level":"INVALID","command_executor_size":0}`))
	context.Request.Header.Set("Content-Type", "application/json")
	(&ProxySetting{}).Save(context)

	var payload struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Code != 400300 {
		t.Fatalf("unexpected validation response: %s", recorder.Body.String())
	}
}
