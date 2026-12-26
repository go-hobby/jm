package model

import (
	"testing"
	"time"
)

func TestShardingSphereApplicationSupportsMultipleDataSources(t *testing.T) {
	db := openReportTestDB(t)
	now := time.Now().Unix()
	first := CnfDataSourceModel{
		Name: "srun4k", Type: "mysql", Ip: "127.0.0.1", Port: 3506, Dbname: "srun4k",
		Username: "icc", Password: "secret", CreatedAt: now, UpdatedAt: now,
	}
	second := CnfDataSourceModel{
		Name: "ssconfig", Type: "mysql", Ip: "127.0.0.1", Port: 3506, Dbname: "ssconfig",
		Username: "icc", Password: "secret", CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(&first).Error; err != nil {
		t.Fatalf("create first data source: %v", err)
	}
	if err := db.Create(&second).Error; err != nil {
		t.Fatalf("create second data source: %v", err)
	}
	application := CnfShardingSphereModel{Name: "multi", Username: "multi_user", Password: "secret", CreatedAt: now, UpdatedAt: now}
	if err := application.SetDataSourceIds([]int64{second.ID, first.ID, second.ID, 0}); err != nil {
		t.Fatalf("SetDataSourceIds: %v", err)
	}
	if err := application.Add(application); err != nil {
		t.Fatalf("Add: %v", err)
	}

	rows, count := application.GetList(1, 20, "")
	if count != 1 || len(rows) != 1 {
		t.Fatalf("GetList returned count=%d rows=%d, want 1", count, len(rows))
	}
	row := rows[0]
	if len(row.DataSourceIds) != 2 || row.DataSourceIds[0] != second.ID || row.DataSourceIds[1] != first.ID {
		t.Fatalf("data source ids = %#v, want [%d %d]", row.DataSourceIds, second.ID, first.ID)
	}
	if len(row.DataSourceNames) != 2 || row.DataSourceNames[0] != "ssconfig" || row.DataSourceNames[1] != "srun4k" {
		t.Fatalf("data source names = %#v", row.DataSourceNames)
	}
	if row.DataSourceName != "ssconfig、srun4k" || !row.DataSourceExist {
		t.Fatalf("unexpected data source summary: %#v", row)
	}
}

func TestShardingSphereApplicationFallsBackToLegacyDataSourceId(t *testing.T) {
	db := openReportTestDB(t)
	application := CnfShardingSphereModel{
		Name: "legacy", Username: "legacy_user", Password: "secret", DataSourceId: 9, CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix(),
	}
	if err := db.Create(&application).Error; err != nil {
		t.Fatalf("create legacy application: %v", err)
	}
	var stored CnfShardingSphereModel
	if err := db.First(&stored, application.ID).Error; err != nil {
		t.Fatalf("load legacy application: %v", err)
	}
	actual := stored.ResolveDataSourceIds()
	if len(actual) != 1 || actual[0] != 9 {
		t.Fatalf("resolved data source ids = %#v, want [9]", actual)
	}
}
