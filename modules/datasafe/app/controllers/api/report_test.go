package api

import (
	"data-safe/app/global/consts"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/migrations"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestReportAcceptsBatchNDJSON(t *testing.T) {
	db := openReportControllerTestDB(t)
	now := time.Now().Unix()
	dataSource := model.CnfDataSourceModel{
		Name: "srun4k", Type: "mysql", Ip: "127.0.0.1", Port: 3506, Dbname: "srun4k",
		Username: "icc", Password: "secret", CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(&dataSource).Error; err != nil {
		t.Fatalf("create data source: %v", err)
	}
	strategy := model.CnfStrategyModel{
		DataSourceId: dataSource.ID, Table: "users", Columns: "phone", AlgoId: 1,
		CreatedAt: now, UpdatedAt: now, Type: "varchar", Status: 1,
	}
	if err := db.Create(&strategy).Error; err != nil {
		t.Fatalf("create strategy: %v", err)
	}
	line1 := url.Values{
		"signKey": {signKey}, "type": {"AES"}, "databaseName": {"srun4k"},
		"tableName": {"users"}, "logicColumnName": {"phone"}, "id": {"1"}, "count": {"3"},
	}.Encode()
	line2 := url.Values{
		"signKey": {signKey}, "type": {"AES"}, "databaseName": {"srun4k"},
		"tableName": {"users"}, "logicColumnName": {"phone"}, "id": {"1"}, "count": {"2"},
	}.Encode()
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPost, "/admin/report", strings.NewReader(line1+"\n"+line2+"\n"))
	context.Request.Header.Set("Content-Type", "application/x-ndjson; charset=UTF-8")
	(&Report{}).Report(context)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var responsePayload struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &responsePayload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if responsePayload.Code != consts.CurdStatusOkCode {
		t.Fatalf("response = %s", recorder.Body.String())
	}
	var total model.SsCountModel
	if err := db.Where("`key` = ?", model.PROTECT_KEY).First(&total).Error; err != nil {
		t.Fatalf("load total count: %v", err)
	}
	if total.Value != 5 {
		t.Fatalf("total count = %d, want 5", total.Value)
	}
	var stored model.CnfStrategyModel
	if err := db.First(&stored, strategy.ID).Error; err != nil {
		t.Fatalf("load strategy: %v", err)
	}
	if stored.DataCount != 5 {
		t.Fatalf("strategy data count = %d, want 5", stored.DataCount)
	}
}

func openReportControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "report-api.db")), &gorm.Config{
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
	return db
}
