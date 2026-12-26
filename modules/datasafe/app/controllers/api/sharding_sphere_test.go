package api

import (
	"bytes"
	"data-safe/app/global/consts"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/migrations"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestShardingSphereAddSupportsMultipleDataSources(t *testing.T) {
	db := openShardingSphereTestDB(t)
	first, second := seedShardingSphereDataSources(t, db)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	body := fmt.Sprintf(`{"name":"multi","username":"icc_multi","password":"secret","data_source_ids":[%d,%d,%d]}`, first.ID, second.ID, first.ID)
	context.Request = httptest.NewRequest(http.MethodPost, "/admin/sphere", bytes.NewBufferString(body))
	context.Request.Header.Set("Content-Type", "application/json")
	(&ShardingSphere{}).Add(context)

	var responsePayload struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &responsePayload); err != nil {
		t.Fatalf("decode add response: %v", err)
	}
	if responsePayload.Code != consts.CurdStatusOkCode {
		t.Fatalf("add response = %s", recorder.Body.String())
	}
	rows, count := (&model.CnfShardingSphereModel{}).GetList(1, 20, "")
	if count != 1 || len(rows) != 1 {
		t.Fatalf("GetList returned count=%d rows=%d, want 1", count, len(rows))
	}
	actualIds := rows[0].DataSourceIds
	if len(actualIds) != 2 || actualIds[0] != first.ID || actualIds[1] != second.ID {
		t.Fatalf("data source ids = %#v, want [%d %d]", actualIds, first.ID, second.ID)
	}
}

func TestShardingSphereEditKeepsPasswordAndUpdatesMultipleDataSources(t *testing.T) {
	db := openShardingSphereTestDB(t)
	first, second := seedShardingSphereDataSources(t, db)
	now := time.Now().Unix()
	application := model.CnfShardingSphereModel{Name: "edit", Username: "icc_edit", Password: "keep_secret", CreatedAt: now, UpdatedAt: now}
	if err := application.SetDataSourceIds([]int64{first.ID, second.ID}); err != nil {
		t.Fatalf("SetDataSourceIds: %v", err)
	}
	if err := db.Create(&application).Error; err != nil {
		t.Fatalf("create application: %v", err)
	}
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	body := fmt.Sprintf(`{"id":%d,"name":"edit_updated","username":"icc_edit","data_source_ids":[%d],"white_list":"192.168.0.0/24, 192.168.0.34","black_list":"192.168.0.34"}`, application.ID, second.ID)
	context.Request = httptest.NewRequest(http.MethodPut, "/admin/sphere", bytes.NewBufferString(body))
	context.Request.Header.Set("Content-Type", "application/json")
	(&ShardingSphere{}).Edit(context)

	var responsePayload struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &responsePayload); err != nil {
		t.Fatalf("decode edit response: %v", err)
	}
	if responsePayload.Code != consts.CurdStatusOkCode {
		t.Fatalf("edit response = %s", recorder.Body.String())
	}
	var stored model.CnfShardingSphereModel
	if err := db.First(&stored, application.ID).Error; err != nil {
		t.Fatalf("load application: %v", err)
	}
	if stored.Password != "keep_secret" || stored.Name != "edit_updated" {
		t.Fatalf("unexpected stored application: %#v", stored)
	}
	if stored.WhiteList != "192.168.0.0/24\n192.168.0.34" || stored.BlackList != "192.168.0.34" {
		t.Fatalf("stored IP access lists = white %q black %q", stored.WhiteList, stored.BlackList)
	}
	actualIds := stored.ResolveDataSourceIds()
	if len(actualIds) != 1 || actualIds[0] != second.ID {
		t.Fatalf("stored data source ids = %#v, want [%d]", actualIds, second.ID)
	}
}

func TestShardingSphereAddValidatesAndNormalizesIPAccessLists(t *testing.T) {
	db := openShardingSphereTestDB(t)
	t.Setenv("JM_NATIVE_CONFIG_SOURCE", "")
	first, _ := seedShardingSphereDataSources(t, db)
	body := fmt.Sprintf(`{"name":"acl-app","username":"icc_acl","password":"secret","data_source_ids":[%d],"white_list":"192.168.0.34, 10.0.0.8/24;::ffff:127.0.0.1","black_list":"192.168.0.99"}`, first.ID)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPost, "/admin/sphere", bytes.NewBufferString(body))
	context.Request.Header.Set("Content-Type", "application/json")
	(&ShardingSphere{}).Add(context)
	var responsePayload struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &responsePayload); err != nil {
		t.Fatal(err)
	}
	if responsePayload.Code != consts.CurdStatusOkCode {
		t.Fatalf("add response = %s", recorder.Body.String())
	}
	var stored model.CnfShardingSphereModel
	if err := db.Where("username = ?", "icc_acl").First(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if stored.WhiteList != "192.168.0.34\n10.0.0.0/24\n127.0.0.1" || stored.BlackList != "192.168.0.99" {
		t.Fatalf("normalized lists: white=%q black=%q", stored.WhiteList, stored.BlackList)
	}

	invalidBody := fmt.Sprintf(`{"name":"bad-acl","username":"icc_bad_acl","password":"secret","data_source_ids":[%d],"white_list":"not-an-ip"}`, first.ID)
	recorder = httptest.NewRecorder()
	context, _ = gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPost, "/admin/sphere", bytes.NewBufferString(invalidBody))
	context.Request.Header.Set("Content-Type", "application/json")
	(&ShardingSphere{}).Add(context)
	if err := json.Unmarshal(recorder.Body.Bytes(), &responsePayload); err != nil {
		t.Fatal(err)
	}
	if responsePayload.Code != consts.ValidatorParamsCheckFailCode {
		t.Fatalf("invalid ACL response = %s", recorder.Body.String())
	}
}

func TestShardingSphereAddRejectsMissingDataSource(t *testing.T) {
	openShardingSphereTestDB(t)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPost, "/admin/sphere",
		bytes.NewBufferString(`{"name":"invalid","username":"icc_invalid","password":"secret","data_source_ids":[999999]}`))
	context.Request.Header.Set("Content-Type", "application/json")
	(&ShardingSphere{}).Add(context)

	var responsePayload struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &responsePayload); err != nil {
		t.Fatalf("decode add response: %v", err)
	}
	if responsePayload.Code != consts.ServerOccurredErrorCode {
		t.Fatalf("unexpected response: %s", recorder.Body.String())
	}
}

func openShardingSphereTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "sphere.db")), &gorm.Config{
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
	return db
}

func seedShardingSphereDataSources(t *testing.T, db *gorm.DB) (model.CnfDataSourceModel, model.CnfDataSourceModel) {
	t.Helper()
	now := time.Now().Unix()
	first := model.CnfDataSourceModel{
		Name: "srun4k", Type: "mysql", Ip: "127.0.0.1", Port: 3506, Dbname: "srun4k",
		Username: "icc", Password: "secret", CreatedAt: now, UpdatedAt: now,
	}
	second := model.CnfDataSourceModel{
		Name: "ssconfig", Type: "mysql", Ip: "127.0.0.1", Port: 3506, Dbname: "ssconfig",
		Username: "icc", Password: "secret", CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(&first).Error; err != nil {
		t.Fatalf("create first data source: %v", err)
	}
	if err := db.Create(&second).Error; err != nil {
		t.Fatalf("create second data source: %v", err)
	}
	return first, second
}
