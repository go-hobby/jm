package model

import (
	"data-safe/app/global/variable"
	"data-safe/migrations"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestAddReportsAggregatesCounts(t *testing.T) {
	db := openReportTestDB(t)
	now := time.Now().Unix()
	dataSource := CnfDataSourceModel{
		Name: "srun4k", Type: "mysql", Ip: "127.0.0.1", Port: 3506, Dbname: "srun4k",
		Username: "icc", Password: "secret", CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(&dataSource).Error; err != nil {
		t.Fatalf("create data source: %v", err)
	}
	phoneStrategy := CnfStrategyModel{
		DataSourceId: dataSource.ID, Table: "users", Columns: "phone", AlgoId: 1,
		CreatedAt: now, UpdatedAt: now, Type: "varchar", Status: 1,
	}
	nameStrategy := CnfStrategyModel{
		DataSourceId: dataSource.ID, Table: "users", Columns: "user_real_name", AlgoId: 2,
		CreatedAt: now, UpdatedAt: now, Type: "varchar", Status: 1,
	}
	if err := db.Create(&phoneStrategy).Error; err != nil {
		t.Fatalf("create phone strategy: %v", err)
	}
	if err := db.Create(&nameStrategy).Error; err != nil {
		t.Fatalf("create name strategy: %v", err)
	}
	reports := []Report{
		{DatabaseName: "srun4k", TableName: "users", LogicColumnName: "phone", ID: "1", Count: 3},
		{DatabaseName: "srun4k", TableName: "users", LogicColumnName: "phone", ID: "1", Count: 2},
		{DatabaseName: "srun4k", TableName: "users", LogicColumnName: "user_real_name", ID: "2", Count: 4},
		{DatabaseName: "missing", TableName: "users", LogicColumnName: "phone", ID: "1", Count: 10},
	}
	if err := AddReports(reports); err != nil {
		t.Fatalf("AddReports: %v", err)
	}
	var total SsCountModel
	if err := db.Where("`key` = ?", PROTECT_KEY).First(&total).Error; err != nil {
		t.Fatalf("load total count: %v", err)
	}
	if total.Value != 9 {
		t.Fatalf("total count = %d, want 9", total.Value)
	}
	var daily SsCountTimeModel
	if err := db.Where("`key` = ?", PROTECT_KEY).Order("id").First(&daily).Error; err != nil {
		t.Fatalf("load daily count: %v", err)
	}
	if daily.Value != 9 {
		t.Fatalf("daily count = %d, want 9", daily.Value)
	}
	var phone CnfStrategyModel
	if err := db.First(&phone, phoneStrategy.ID).Error; err != nil {
		t.Fatalf("load phone strategy: %v", err)
	}
	if phone.DataCount != 5 {
		t.Fatalf("phone data count = %d, want 5", phone.DataCount)
	}
	var name CnfStrategyModel
	if err := db.First(&name, nameStrategy.ID).Error; err != nil {
		t.Fatalf("load name strategy: %v", err)
	}
	if name.DataCount != 4 {
		t.Fatalf("name data count = %d, want 4", name.DataCount)
	}
}

func TestReportAddDefaultsCountToOne(t *testing.T) {
	db := openReportTestDB(t)
	now := time.Now().Unix()
	dataSource := CnfDataSourceModel{
		Name: "srun4k", Type: "mysql", Ip: "127.0.0.1", Port: 3506, Dbname: "srun4k",
		Username: "icc", Password: "secret", CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(&dataSource).Error; err != nil {
		t.Fatalf("create data source: %v", err)
	}
	report := Report{DatabaseName: "srun4k", TableName: "users", LogicColumnName: "phone", ID: "1"}
	if err := report.Add(); err != nil {
		t.Fatalf("Report.Add: %v", err)
	}
	var total SsCountModel
	if err := db.Where("`key` = ?", PROTECT_KEY).First(&total).Error; err != nil {
		t.Fatalf("load total count: %v", err)
	}
	if total.Value != 1 {
		t.Fatalf("total count = %d, want 1", total.Value)
	}
}

func TestLoadReportDataSourceIDsCachesLookup(t *testing.T) {
	db := openReportTestDB(t)
	now := time.Now().Unix()
	dataSource := CnfDataSourceModel{
		Name: "srun4k", Type: "mysql", Ip: "127.0.0.1", Port: 3506, Dbname: "srun4k",
		Username: "icc", Password: "secret", CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(&dataSource).Error; err != nil {
		t.Fatalf("create data source: %v", err)
	}
	first, err := loadReportDataSourceIDs([]Report{{DatabaseName: "srun4k"}})
	if err != nil {
		t.Fatalf("first loadReportDataSourceIDs: %v", err)
	}
	if first["srun4k"] != dataSource.ID {
		t.Fatalf("first data source id = %d, want %d", first["srun4k"], dataSource.ID)
	}
	if err := db.Model(&CnfDataSourceModel{}).Where("id = ?", dataSource.ID).Update("name", "renamed").Error; err != nil {
		t.Fatalf("rename data source: %v", err)
	}
	second, err := loadReportDataSourceIDs([]Report{{DatabaseName: "srun4k"}})
	if err != nil {
		t.Fatalf("second loadReportDataSourceIDs: %v", err)
	}
	if second["srun4k"] != dataSource.ID {
		t.Fatalf("cached data source id = %d, want %d", second["srun4k"], dataSource.ID)
	}
}

func TestAddReportsConcurrentCountsAreAtomic(t *testing.T) {
	db := openReportTestDB(t)
	now := time.Now().Unix()
	dataSource := CnfDataSourceModel{
		Name: "srun4k", Type: "mysql", Ip: "127.0.0.1", Port: 3506, Dbname: "srun4k",
		Username: "icc", Password: "secret", CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(&dataSource).Error; err != nil {
		t.Fatalf("create data source: %v", err)
	}
	strategy := CnfStrategyModel{
		DataSourceId: dataSource.ID, Table: "users", Columns: "phone", AlgoId: 1,
		CreatedAt: now, UpdatedAt: now, Type: "varchar", Status: 1,
	}
	if err := db.Create(&strategy).Error; err != nil {
		t.Fatalf("create strategy: %v", err)
	}
	var waitGroup sync.WaitGroup
	errors := make(chan error, 16)
	for i := 0; i < 16; i++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			errors <- AddReports([]Report{{DatabaseName: "srun4k", TableName: "users", LogicColumnName: "phone", ID: "1", Count: 1}})
		}()
	}
	waitGroup.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatalf("concurrent AddReports: %v", err)
		}
	}
	var total SsCountModel
	if err := db.Where("`key` = ?", PROTECT_KEY).First(&total).Error; err != nil {
		t.Fatalf("load total count: %v", err)
	}
	if total.Value != 16 {
		t.Fatalf("total count = %d, want 16", total.Value)
	}
	var stored CnfStrategyModel
	if err := db.First(&stored, strategy.ID).Error; err != nil {
		t.Fatalf("load strategy: %v", err)
	}
	if stored.DataCount != 16 {
		t.Fatalf("strategy data count = %d, want 16", stored.DataCount)
	}
}

func openReportTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "report.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := migrations.Run(db); err != nil {
		t.Fatal(err)
	}
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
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
