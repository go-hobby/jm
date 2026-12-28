package model

import (
	"data-safe/app/global/variable"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"sort"
	"strconv"
	"sync"
	"time"
)

const reportDataSourceCacheTTL = 30 * time.Second

type Report struct {
	ID              string
	Typ             string
	DatabaseName    string
	SchemaName      string
	TableName       string
	LogicColumnName string
	Count           int64
}

type reportStrategyCountKey struct {
	DataSourceID int64
	TableName    string
	ColumnName   string
	AlgoID       int64
}

var reportDataSourceIDCache = struct {
	sync.RWMutex
	db        *gorm.DB
	expiresAt time.Time
	values    map[string]int64
}{}

// Add records one encryption report. The count defaults to one for older
// clients that do not send the count field.
func (c *Report) Add() error {
	return AddReports([]Report{*c})
}

// AddReports aggregates a batch of encryption reports and updates counters
// atomically without serializing all callers through a process-level mutex.
func AddReports(reports []Report) error {
	if len(reports) == 0 {
		return nil
	}
	sourceIDs, err := loadReportDataSourceIDs(reports)
	if err != nil {
		return err
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	var totalCount int64
	strategyCounts := make(map[reportStrategyCountKey]int64, len(reports))
	for _, report := range reports {
		sourceID, exists := sourceIDs[report.DatabaseName]
		if !exists {
			continue
		}
		count := report.Count
		if count < 1 {
			count = 1
		}
		totalCount += count
		algoID := int64(0)
		if report.ID != "" {
			if parsed, parseErr := strconv.ParseInt(report.ID, 10, 64); parseErr == nil {
				algoID = parsed
			}
		}
		key := reportStrategyCountKey{
			DataSourceID: sourceID,
			TableName:    report.TableName,
			ColumnName:   report.LogicColumnName,
			AlgoID:       algoID,
		}
		strategyCounts[key] += count
	}
	if totalCount == 0 {
		return nil
	}
	return variable.GormDb.Transaction(func(tx *gorm.DB) error {
		if err := incrementProtectReportCounts(tx, totalCount, today.Unix(), now.Unix()); err != nil {
			return err
		}
		return incrementStrategyReportCounts(tx, strategyCounts)
	})
}

func loadReportDataSourceIDs(reports []Report) (map[string]int64, error) {
	names := make([]string, 0, len(reports))
	seen := make(map[string]struct{}, len(reports))
	for _, report := range reports {
		if _, exists := seen[report.DatabaseName]; exists {
			continue
		}
		seen[report.DatabaseName] = struct{}{}
		names = append(names, report.DatabaseName)
	}
	db := variable.GormDb
	result, missing := getCachedReportDataSourceIDs(db, names)
	if len(missing) == 0 {
		return result, nil
	}
	var dataSources []CnfDataSourceModel
	if err := db.Select("id", "name").Where("name IN ?", missing).Order("id").Find(&dataSources).Error; err != nil {
		return nil, err
	}
	loaded := make(map[string]int64, len(dataSources))
	for _, dataSource := range dataSources {
		if _, exists := loaded[dataSource.Name]; !exists {
			loaded[dataSource.Name] = dataSource.ID
		}
		result[dataSource.Name] = dataSource.ID
	}
	cacheReportDataSourceIDs(db, loaded)
	return result, nil
}

func getCachedReportDataSourceIDs(db *gorm.DB, names []string) (map[string]int64, []string) {
	result := make(map[string]int64, len(names))
	missing := make([]string, 0, len(names))
	now := time.Now()
	reportDataSourceIDCache.RLock()
	defer reportDataSourceIDCache.RUnlock()
	cacheValid := reportDataSourceIDCache.db == db && now.Before(reportDataSourceIDCache.expiresAt)
	for _, name := range names {
		if cacheValid {
			if id, exists := reportDataSourceIDCache.values[name]; exists {
				result[name] = id
				continue
			}
		}
		missing = append(missing, name)
	}
	return result, missing
}

func cacheReportDataSourceIDs(db *gorm.DB, values map[string]int64) {
	if len(values) == 0 {
		return
	}
	now := time.Now()
	reportDataSourceIDCache.Lock()
	defer reportDataSourceIDCache.Unlock()
	if reportDataSourceIDCache.db != db || !now.Before(reportDataSourceIDCache.expiresAt) {
		reportDataSourceIDCache.values = make(map[string]int64, len(values))
	}
	reportDataSourceIDCache.db = db
	reportDataSourceIDCache.expiresAt = now.Add(reportDataSourceCacheTTL)
	for name, id := range values {
		reportDataSourceIDCache.values[name] = id
	}
}

func incrementProtectReportCounts(db *gorm.DB, count int64, createdAt, updatedAt int64) error {
	ssCount := SsCountModel{Key: PROTECT_KEY, Value: count, CreatedAt: createdAt, UpdatedAt: updatedAt}
	if err := db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"value":      gorm.Expr("value + ?", count),
			"updated_at": updatedAt,
		}),
	}).Create(&ssCount).Error; err != nil {
		return err
	}
	ssCountTime := SsCountTimeModel{Key: PROTECT_KEY, Value: count, CreatedAt: createdAt}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}, {Name: "created_at"}},
		DoUpdates: clause.Assignments(map[string]any{"value": gorm.Expr("value + ?", count)}),
	}).Create(&ssCountTime).Error
}

func incrementStrategyReportCounts(db *gorm.DB, strategyCounts map[reportStrategyCountKey]int64) error {
	keys := make([]reportStrategyCountKey, 0, len(strategyCounts))
	for key := range strategyCounts {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].DataSourceID != keys[j].DataSourceID {
			return keys[i].DataSourceID < keys[j].DataSourceID
		}
		if keys[i].TableName != keys[j].TableName {
			return keys[i].TableName < keys[j].TableName
		}
		if keys[i].ColumnName != keys[j].ColumnName {
			return keys[i].ColumnName < keys[j].ColumnName
		}
		return keys[i].AlgoID < keys[j].AlgoID
	})
	for _, key := range keys {
		if err := db.Model(&CnfStrategyModel{}).
			Where("data_source_id = ?", key.DataSourceID).
			Where(map[string]any{"table": key.TableName, "columns": key.ColumnName, "algo_id": key.AlgoID}).
			Update("data_count", gorm.Expr("data_count + ?", strategyCounts[key])).Error; err != nil {
			return err
		}
	}
	return nil
}
