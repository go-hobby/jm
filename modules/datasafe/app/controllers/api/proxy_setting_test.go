package api

import (
	"bytes"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/migrations"
	"data-safe/pkg/clickhouse"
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

func TestProxySettingClickHouseStorage(t *testing.T) {
	t.Cleanup(clickhouse.ResetRuntimeConfigForTest)
	clickhouse.ResetRuntimeConfigForTest()
	clickhouseServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Query().Get("query") == "SELECT 1 FORMAT TabSeparated" {
			_, _ = writer.Write([]byte("1\n"))
			return
		}
		http.Error(writer, "unexpected query", http.StatusBadRequest)
	}))
	defer clickhouseServer.Close()
	tempDir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(tempDir, "config.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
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
	defaultSetting, err := model.LoadProxySetting()
	if err != nil || defaultSetting.SQLAuditStorage != model.SQLAuditStorageMySQL || defaultSetting.RecordTechnicalSQL {
		t.Fatalf("default audit storage = %+v err=%v", defaultSetting, err)
	}
	payload := `{"proxy_port":3307,"proxy_server_version":"8.0.33","proxy_server_version_suffix":"DataSafe 2.0.0","sql_audit_storage":"clickhouse","clickhouse_url":"` + clickhouseServer.URL + `","clickhouse_database":"jm_audit","clickhouse_username":"writer","clickhouse_password":"ch-secret-value","record_technical_sql":true}`
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPut, "/admin/proxy-settings", bytes.NewBufferString(payload))
	context.Request.Header.Set("Content-Type", "application/json")
	(&ProxySetting{}).Save(context)
	if recorder.Code != http.StatusOK || !bytes.Contains(recorder.Body.Bytes(), []byte(`"code":200`)) {
		t.Fatalf("save response = %d %s", recorder.Code, recorder.Body.String())
	}
	setting, err := model.LoadProxySetting()
	if err != nil || setting.SQLAuditStorage != model.SQLAuditStorageClickHouse || setting.ClickHouseURL != clickhouseServer.URL || setting.ClickHousePassword != "ch-secret-value" || !setting.RecordTechnicalSQL {
		t.Fatalf("saved setting = %+v err=%v", setting, err)
	}
	getRecorder := httptest.NewRecorder()
	getContext, _ := gin.CreateTestContext(getRecorder)
	getContext.Request = httptest.NewRequest(http.MethodGet, "/admin/proxy-settings", nil)
	(&ProxySetting{}).Get(getContext)
	if !bytes.Contains(getRecorder.Body.Bytes(), []byte(`"clickhouse_password_set":true`)) ||
		!bytes.Contains(getRecorder.Body.Bytes(), []byte(`"record_technical_sql":true`)) ||
		bytes.Contains(getRecorder.Body.Bytes(), []byte("ch-secret-value")) {
		t.Fatalf("get response leaked or missed password state: %s", getRecorder.Body.String())
	}

	// Older frontends may omit the new field. Preserve the persisted value.
	legacyRecorder := httptest.NewRecorder()
	legacyContext, _ := gin.CreateTestContext(legacyRecorder)
	legacyContext.Request = httptest.NewRequest(http.MethodPut, "/admin/proxy-settings", bytes.NewBufferString(payload[:len(payload)-len(`,"record_technical_sql":true`)]+"}"))
	legacyContext.Request.Header.Set("Content-Type", "application/json")
	(&ProxySetting{}).Save(legacyContext)
	setting, err = model.LoadProxySetting()
	if err != nil || !setting.RecordTechnicalSQL {
		t.Fatalf("legacy save cleared record_technical_sql: %+v err=%v", setting, err)
	}
}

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
		bytes.NewBufferString(`{"proxy_port":3308,"sql_show":true,"system_log_level":"INFO","command_executor_size":260,"proxy_server_version":"8.0.33","proxy_server_version_suffix":"-jm 2.0.0"}`))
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
	for _, retired := range []string{"sql_show", "system_log_level", "command_executor_size"} {
		if bytes.Contains(getRecorder.Body.Bytes(), []byte(retired)) {
			t.Fatalf("retired setting %q returned by API: %s", retired, getRecorder.Body.String())
		}
	}

	setting, err := model.LoadProxySetting()
	if err != nil {
		t.Fatal(err)
	}
	if setting.ProxyPort != 3308 || setting.SQLShow != 0 || setting.SystemLogLevel != model.ProxyLogLevelError || setting.CommandExecutorSize != 0 ||
		setting.ProxyServerVersion != "8.0.33" ||
		setting.ProxyServerVersionSuffix != "jm 2.0.0" {
		t.Fatalf("unexpected saved proxy setting: %#v", setting)
	}
}

func TestProxySettingRejectsInvalidPort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPut, "/admin/proxy-settings",
		bytes.NewBufferString(`{"proxy_port":70000}`))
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

func TestProxySettingRejectsInvalidVersion(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPut, "/admin/proxy-settings",
		bytes.NewBufferString(`{"proxy_server_version":"8.0.33-非法字符"}`))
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
