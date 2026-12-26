package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/migration"

	"data-safe/app/global/variable"
	dsmodel "data-safe/app/model"
	"data-safe/app/taskrunner"
)

func registerBatchTaskExecutor(runtime *cluster.Runtime) {
	taskrunner.Register(func(ctx context.Context, spec taskrunner.Spec, progress func(taskrunner.Progress)) (int64, error) {
		return executeBatchTask(ctx, runtime, spec, progress)
	})
}

func executeBatchTask(ctx context.Context, runtime *cluster.Runtime, spec taskrunner.Spec, progress func(taskrunner.Progress)) (int64, error) {
	if spec.Type != 1 && spec.Type != 2 {
		return 0, fmt.Errorf("不支持的批量任务类型 %d", spec.Type)
	}
	ids, err := parseStrategyIDs(spec.StrategyIDs)
	if err != nil {
		return 0, err
	}
	var strategies []dsmodel.CnfStrategyModel
	if err := variable.GormDb.Where("id IN ?", ids).Order("id").Find(&strategies).Error; err != nil {
		return 0, fmt.Errorf("读取批量任务策略: %w", err)
	}
	if len(strategies) != len(ids) {
		return 0, fmt.Errorf("任务选择的策略不存在或已被删除")
	}
	selection := make(map[string]map[string]bool)
	strategyByColumn := make(map[string]dsmodel.CnfStrategyModel)
	for _, strategy := range strategies {
		if strategy.DataSourceId != spec.DataSourceID {
			return 0, fmt.Errorf("策略 %d 不属于任务数据源", strategy.ID)
		}
		if strategy.AlgoType != 1 || strategy.Status != 1 {
			return 0, fmt.Errorf("策略 %d 不是已启用的加密策略", strategy.ID)
		}
		table := strings.ToLower(strings.TrimSpace(strategy.Table))
		column := strings.ToLower(strings.TrimSpace(strategy.Columns))
		if table == "" || column == "" {
			return 0, fmt.Errorf("策略 %d 的表或字段为空", strategy.ID)
		}
		if selection[table] == nil {
			selection[table] = make(map[string]bool)
		}
		selection[table][column] = true
		strategyByColumn[table+"\x00"+column] = strategy
	}
	state := runtime.Current.Load()
	if state == nil || state.Snapshot == nil {
		return 0, fmt.Errorf("代理配置尚未加载")
	}
	snapshot := state.Snapshot
	database := snapshot.DB[spec.DataSourceName]
	if database == nil {
		return 0, fmt.Errorf("数据源 %s 不在当前代理配置中", spec.DataSourceName)
	}
	for tableName, columns := range selection {
		table := database.Tables[tableName]
		if table == nil {
			return 0, fmt.Errorf("表 %s 不在当前代理配置中", tableName)
		}
		for columnName := range columns {
			column := table.Columns[columnName]
			if column == nil || column.Codec == nil {
				return 0, fmt.Errorf("字段 %s.%s 没有可用加密算法", tableName, columnName)
			}
		}
	}
	directory := strings.TrimSpace(os.Getenv("JM_MIGRATION_DIR"))
	if directory == "" {
		directory = filepath.Join(variable.Dir, "data", "jm-migrations")
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return 0, fmt.Errorf("创建批量任务备份目录: %w", err)
	}
	backupPath := filepath.Join(directory, "task-"+filepath.Base(spec.TaskID)+".jsonl")
	batchSize := 200
	if configured, parseErr := strconv.Atoi(strings.TrimSpace(os.Getenv("JM_BATCH_SIZE"))); parseErr == nil && configured > 0 {
		batchSize = configured
	}
	options := migration.Options{
		Database: spec.DataSourceName, BackupPath: backupPath, BatchSize: batchSize, Selection: selection,
		Progress: func(update migration.Progress) {
			progress(taskrunner.Progress{Phase: update.Phase, Completed: update.Completed, Total: update.Total})
		},
	}
	migrator := &migration.Migrator{Snapshot: snapshot}
	var affected int
	if spec.Type == 1 {
		affected, err = migrator.Migrate(ctx, options)
		if err == nil {
			if reportErr := reportMigratedBatch(backupPath, spec.DataSourceName, database.Source.Schema, strategyByColumn); reportErr != nil {
				log.Printf("batch task %s encrypted %d rows but statistics update failed: %v", spec.TaskID, affected, reportErr)
			}
		}
	} else {
		affected, err = migrator.Decrypt(ctx, options)
		if err == nil {
			_ = variable.GormDb.Model(new(dsmodel.CnfStrategyModel)).Where("id IN ?", ids).Update("data_count", 0).Error
		}
	}
	if _, statErr := os.Stat(backupPath); statErr == nil {
		sealed, sealErr := sealMigrationBackup(backupPath)
		if sealErr != nil {
			if err == nil {
				err = fmt.Errorf("封装迁移备份失败: %w", sealErr)
			} else {
				log.Printf("batch task %s also failed to seal migration backup: %v", spec.TaskID, sealErr)
			}
		} else if sealed != backupPath {
			log.Printf("batch task %s sealed migration backup at %s", spec.TaskID, sealed)
		}
	}
	return int64(affected), err
}

func parseStrategyIDs(value string) ([]int64, error) {
	seen := make(map[int64]bool)
	var ids []int64
	for _, text := range strings.Split(value, ",") {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		id, err := strconv.ParseInt(text, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("无效策略 ID %q", text)
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("任务没有选择字段策略")
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}

func reportMigratedBatch(path, databaseName, schemaName string, strategies map[string]dsmodel.CnfStrategyModel) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	counts := make(map[string]int64)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 64<<20)
	for scanner.Scan() {
		var record migration.Record
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return err
		}
		if record.Operation != "encrypt" {
			continue
		}
		for column := range record.Cipher {
			counts[strings.ToLower(record.Table)+"\x00"+strings.ToLower(column)]++
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	reports := make([]dsmodel.Report, 0, len(counts))
	for key, count := range counts {
		strategy, ok := strategies[key]
		if !ok || count <= 0 {
			continue
		}
		reports = append(reports, dsmodel.Report{
			Typ: "ENCRYPT", DatabaseName: databaseName, SchemaName: schemaName,
			TableName: strategy.Table, LogicColumnName: strategy.Columns,
			ID: strconv.FormatInt(strategy.AlgoId, 10), Count: count,
		})
	}
	return dsmodel.AddReports(reports)
}
