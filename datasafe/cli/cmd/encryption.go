package cmd

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"data-safe/app/global/variable"
	"data-safe/app/model"
	_ "data-safe/bootstrap"
	"data-safe/utils/gorm"

	"github.com/spf13/cobra"
	gorm2 "gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

const (
	dbConnectTimeout       = "10s"
	encryptionChunkSize    = 2000
	progressReportInterval = int64(500)
	proxyUsername          = "root"
	proxyPassword          = "root"
	proxyHost              = "127.0.0.1"
)

var encryptionCmd = &cobra.Command{
	Use:           "encryption decryption",
	Short:         "Encryption and decryption",
	Long:          `Encryption and decryption`,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(_ *cobra.Command, _ []string) error {
		message, err := runEncryptionTask()
		if message != "" {
			if err != nil {
				fmt.Fprintln(os.Stderr, message)
			} else {
				fmt.Println(message)
			}
		}
		return err
	},
}

func runEncryptionTask() (string, error) {
	var task model.CnfTaskModel
	err := variable.GormDb.Where("task_id = ?", taskID).First(&task).Error
	if err != nil {
		return "任务不存在", errors.New("任务不存在")
	}
	if task.Status == 2 {
		return "任务处理中", errors.New("任务处理中")
	}
	if task.Status == 3 {
		return "任务已处理", errors.New("任务已处理")
	}
	if task.Type != 1 && task.Type != 2 {
		message := "该任务不是加解密任务；旧版备份任务已停用，请使用数据备份功能"
		return message, errors.New(message)
	}
	_ = model.DeleteTaskErrors(task.TaskId)
	variable.GormDb.Model(new(model.CnfTaskModel)).
		Where("task_id = ?", taskID).
		UpdateColumns(map[string]any{
			"status":     2,
			"prop":       "0.00",
			"data_count": 0,
			"duration":   0,
			"updated_at": time.Now().Unix(),
		})
	cnfDataSource := model.CnfDataSourceModel{}
	variable.GormDb.Where("id = ?", task.DataSourceId).First(&cnfDataSource)
	if cnfDataSource.ID == 0 {
		return failTask(task.TaskId, "数据源连接", "读取数据源配置", "", errors.New("数据源不存在"))
	}
	strategy := make([]model.CnfStrategyModel, 0)
	strategyIDs := strings.Split(task.StrategyIds, ",")
	variable.GormDb.Where("id in ? and status = 1", strategyIDs).Find(&strategy)
	tableColumns := make(map[string][]string)
	dsn := gorm.BuildMysqlDSN(
		cnfDataSource.Username,
		cnfDataSource.Password,
		cnfDataSource.Ip,
		cnfDataSource.Port,
		cnfDataSource.Dbname,
		dbConnectTimeout,
		cnfDataSource.CaPath,
		cnfDataSource.MysqlTLSVersion,
	)
	dataSourceGormDb, err := gorm.GetSqlDriver(dsn)
	if err != nil {
		return failTask(
			task.TaskId,
			"数据源连接",
			fmt.Sprintf("连接源数据库 %s:%d/%s", cnfDataSource.Ip, cnfDataSource.Port, cnfDataSource.Dbname),
			"",
			err,
		)
	}
	sqlDB, err := dataSourceGormDb.DB()
	if err == nil {
		defer sqlDB.Close()
	}
	tableCount := make(map[string]int64)
	for _, v := range strategy {
		tableColumns[v.Table] = append(tableColumns[v.Table], v.Columns)
	}
	var total int64 // 总加密数
	for table := range tableColumns {
		var count int64
		if err := dataSourceGormDb.Table(table).Count(&count).Error; err != nil {
			return failTask(
				task.TaskId,
				"数据读取失败",
				fmt.Sprintf("统计表 %s 数据量", table),
				fmt.Sprintf("SELECT COUNT(*) FROM `%s`", escapeLogIdentifier(table)),
				err,
			)
		}
		tableCount[table] = count // 行数
		total += count * int64(len(tableColumns[table]))
	}
	fmt.Printf("需扫描总行%v\n", total)
	proxyPort := variable.ProxyPort   //端口
	proxyDnname := cnfDataSource.Name //数据库名
	proxyDsn := fmt.Sprintf("%s:%s@tcp(%s:%v)/%s?timeout=%s&charset=utf8&parseTime=true&loc=Local", proxyUsername, proxyPassword, proxyHost, proxyPort, proxyDnname, dbConnectTimeout)
	proxyGormDb, err := gorm.GetSqlDriver(proxyDsn)
	if err != nil {
		return failTask(
			task.TaskId,
			"Proxy连接",
			fmt.Sprintf("连接加密代理 %s:%v/%s", proxyHost, proxyPort, proxyDnname),
			"",
			err,
		)
	}
	sqlDB, err = proxyGormDb.DB()
	if err == nil {
		defer sqlDB.Close()
	}
	var count int64     // 总加密数 总执行数
	var execTotal int64 // 执行的总数
	collector := newTaskErrorCollector()
	start := time.Now()
	for table, columns := range tableColumns {
		updated, err := processTable(
			dataSourceGormDb,
			proxyGormDb,
			cnfDataSource.Dbname,
			table,
			tableCount,
			columns,
			task.Type,
			total,
			&execTotal,
			task.TaskId,
			collector,
		)
		count += updated
		if err != nil {
			return failTask(
				task.TaskId,
				"表处理失败",
				fmt.Sprintf("处理表 %s", table),
				"",
				err,
			)
		}
	}
	collector.Flush(task.TaskId)
	errorCount := atomic.LoadInt64(&collector.total)
	status := model.TaskStatusSuccess
	if errorCount > 0 {
		status = model.TaskStatusError
	}
	update := map[string]any{
		"status":     status,
		"prop":       "1.00",
		"updated_at": time.Now().Unix(),
	}
	update["data_count"] = count
	update["duration"] = int64(time.Since(start).Seconds()) // 计算耗时
	variable.GormDb.Model(new(model.CnfTaskModel)).Where("task_id = ?", taskID).UpdateColumns(update)
	message := fmt.Sprintf("本次加密数量%v", count)
	if task.Type == 1 {
		message = fmt.Sprintf("本次加密数量%v", count)
	} else {
		message = fmt.Sprintf("本次解密数量%v", count)
	}
	if errorCount > 0 {
		message = fmt.Sprintf("%s，错误 %d 次，详细错误已聚合到任务错误日志", message, errorCount)
		return message, fmt.Errorf("任务执行完成但存在 %d 次错误", errorCount)
	}
	return message, nil
}

func isBase64(s string) bool {
	return len(s) >= 3 && strings.HasSuffix(s, "|^|")
}

func hasCipherMarker(s string) bool {
	if len(s) < 3 {
		return false
	}
	if strings.HasSuffix(s, "|^|") {
		return true
	}
	return len(s) > 3 && strings.Contains(s[1:], "|^|")
}

func processTable(
	dataSourceGormDb,
	proxyGormDb *gorm2.DB,
	schema,
	table string,
	tableCount map[string]int64,
	selects []string,
	typ int8,
	total int64,
	execTotal *int64,
	taskID string,
	collector *taskErrorCollector,
) (int64, error) {
	count := tableCount[table]
	var proxyCount int64
	primaryKeys, err := gorm.GetPrimaryKeyColumns(context.Background(), dataSourceGormDb, schema, table)
	if err != nil {
		return 0, fmt.Errorf("获取表 %s 主键失败: %w", table, err)
	}
	if len(primaryKeys) == 0 {
		return 0, fmt.Errorf("表 %s 没有主键", table)
	}
	primaryKey := primaryKeys[0]

	selects = append(selects, primaryKey)
	// 计算分块的次数
	numChunks := int(math.Ceil(float64(count) / float64(encryptionChunkSize)))
	var wg sync.WaitGroup
	// 协程数量
	n := 1
	if numChunks < n {
		n = numChunks
	}
	sem := make(chan struct{}, n)
	var readErr error
	for chunkIndex := 0; chunkIndex < numChunks; chunkIndex++ {
		// 计算当前分块的偏移量
		wg.Add(1)
		sem <- struct{}{}
		offset := chunkIndex * encryptionChunkSize
		var chunk []map[string]any
		// 获取数据
		if err := dataSourceGormDb.Table(table).
			Select(selects).
			Limit(encryptionChunkSize).
			Offset(offset).
			Find(&chunk).Error; err != nil {
			<-sem
			wg.Done()
			readErr = err
			break
		}

		if typ == 1 { // 加密
			go processChunk(chunk, primaryKey, table, &proxyCount, proxyGormDb, total, execTotal, &wg, sem, taskID, collector)
		} else { // 解密
			go processChunkDecrypt(chunk, primaryKey, table, &proxyCount, dataSourceGormDb, proxyGormDb, total, execTotal, &wg, sem, taskID, collector)
		}

	}
	wg.Wait()
	if readErr != nil {
		return proxyCount, fmt.Errorf("读取表 %s 数据失败: %w", table, readErr)
	}
	return proxyCount, nil

}

func shouldReportProgress(rowNumber, rowCount int64) bool {
	return rowNumber%progressReportInterval == 0 || rowNumber == rowCount
}

func updateTaskProgress(total, executed int64) {
	progress := fmt.Sprintf("%.2f", float64(executed)/float64(total))
	variable.GormDb.Model(&model.CnfTaskModel{}).
		Where("task_id = ?", taskID).
		UpdateColumns(map[string]any{"prop": progress})
}

// 分块处理函数 chunk 源数据  primaryKey 主键  table 表 proxyCount 加密数
func processChunk(
	chunk []map[string]any,
	primaryKey,
	table string,
	proxyCount *int64,
	proxyGormDb *gorm2.DB,
	total int64,
	execTotal *int64,
	wg *sync.WaitGroup,
	sem chan struct{},
	taskID string,
	collector *taskErrorCollector,
) {
	defer wg.Done()
	defer func() { <-sem }() // 释放令牌
	defer collector.Flush(taskID)
	silentProxy := proxyGormDb.Session(&gorm2.Session{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	rowCount := int64(len(chunk))
	for rowNumber, data := range chunk {
		var id any
		fieldsToUpdate := make(map[string]any)
		atomic.AddInt64(execTotal, int64(len(data)-1))

		for column, value := range data {
			if column == primaryKey {
				id = value
			}
			text, ok := value.(string)
			if !ok || text == primaryKey {
				continue
			}
			if !hasCipherMarker(text) && text != "" { // 开头或结尾带密文标记时不再加密
				fieldsToUpdate[column] = text
				atomic.AddInt64(proxyCount, 1)
			}
		}

		shouldUpdateProgress := shouldReportProgress(int64(rowNumber+1), rowCount)
		if len(fieldsToUpdate) == 0 {
			if shouldUpdateProgress {
				updateTaskProgress(total, *execTotal)
			}
			continue
		}

		err := silentProxy.Table(table).Where(fmt.Sprintf("%s = ?", primaryKey), id).UpdateColumns(fieldsToUpdate).Error
		if err != nil {
			operationName, sampleSQL := updateLogInfo("加密更新", table, primaryKey, fieldsToUpdate)
			collector.Add("加密写入失败", operationName, sampleSQL, err)
			atomic.AddInt64(proxyCount, -int64(len(fieldsToUpdate)))
			atomic.AddInt64(execTotal, -int64(len(fieldsToUpdate)))
		}
		if shouldUpdateProgress {
			updateTaskProgress(total, *execTotal)
		}
	}
}

func processChunkDecrypt(
	chunk []map[string]any,
	primaryKey,
	table string,
	proxyCount *int64,
	dataSourceGormDb,
	proxyGormDb *gorm2.DB,
	total int64,
	execTotal *int64,
	wg *sync.WaitGroup,
	sem chan struct{},
	taskID string,
	collector *taskErrorCollector,
) {
	defer wg.Done()
	defer func() { <-sem }() // 释放令牌
	defer collector.Flush(taskID)
	silentProxy := proxyGormDb.Session(&gorm2.Session{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	silentSource := dataSourceGormDb.Session(&gorm2.Session{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	rowCount := int64(len(chunk))
	for rowNumber, data := range chunk {
		var id any
		var selectedColumns []string
		updates := make(map[string]any)
		atomic.AddInt64(execTotal, int64(len(data)-1))

		for column, value := range data {
			if column == primaryKey {
				id = value
			}
			text, ok := value.(string)
			if !ok || text == primaryKey {
				continue
			}
			if isBase64(text) && text != "" {
				updates[column] = text
				atomic.AddInt64(proxyCount, 1)
				selectedColumns = append(selectedColumns, column)
			}
		}

		shouldUpdateProgress := shouldReportProgress(int64(rowNumber+1), rowCount)
		if len(updates) == 0 || len(selectedColumns) == 0 {
			if shouldUpdateProgress {
				updateTaskProgress(total, *execTotal)
			}
			continue
		}

		// 保留原有行为：仅更新失败时回退计数。
		err := silentProxy.Table(table).Select(selectedColumns).Where(fmt.Sprintf("%s = ?", primaryKey), id).Scan(updates).Error
		if err != nil {
			operationName, sampleSQL := selectLogInfo("解密读取", table, primaryKey, selectedColumns)
			collector.Add("解密读取失败", operationName, sampleSQL, err)
			atomic.AddInt64(proxyCount, -int64(len(updates)))
			atomic.AddInt64(execTotal, -int64(len(updates)))
			if shouldUpdateProgress {
				updateTaskProgress(total, *execTotal)
			}
			continue
		}
		err = silentSource.Table(table).Where(fmt.Sprintf("%s = ?", primaryKey), id).UpdateColumns(updates).Error
		if err != nil {
			operationName, sampleSQL := updateLogInfo("解密更新", table, primaryKey, updates)
			collector.Add("解密写入失败", operationName, sampleSQL, err)
			atomic.AddInt64(proxyCount, -int64(len(updates)))
			atomic.AddInt64(execTotal, -int64(len(updates)))
		}
		if shouldUpdateProgress {
			updateTaskProgress(total, *execTotal)
		}
	}
}

type taskErrorCollector struct {
	mu      sync.Mutex
	entries map[string]model.TaskErrorAggregate
	total   int64
}

func newTaskErrorCollector() *taskErrorCollector {
	return &taskErrorCollector{
		entries: make(map[string]model.TaskErrorAggregate),
	}
}

func (c *taskErrorCollector) Add(category, operationName, sampleSQL string, cause error) {
	if c == nil || cause == nil {
		return
	}
	aggregate := model.BuildTaskErrorAggregate(category, operationName, sampleSQL, cause, 1)
	if aggregate.ErrorKey == "" {
		return
	}
	atomic.AddInt64(&c.total, 1)
	c.mu.Lock()
	if existing, ok := c.entries[aggregate.ErrorKey]; ok {
		existing.Occurrences += aggregate.Occurrences
		c.entries[aggregate.ErrorKey] = existing
	} else {
		c.entries[aggregate.ErrorKey] = aggregate
	}
	c.mu.Unlock()
}

func (c *taskErrorCollector) Flush(taskID string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if len(c.entries) == 0 {
		c.mu.Unlock()
		return
	}
	batch := c.entries
	c.entries = make(map[string]model.TaskErrorAggregate)
	c.mu.Unlock()

	for _, aggregate := range batch {
		if err := model.SaveTaskErrorAggregate(taskID, aggregate); err != nil {
			fmt.Fprintln(os.Stderr, "记录任务错误日志失败：", err)
		}
	}
}

func failTask(taskID, category, operationName, sampleSQL string, cause error) (string, error) {
	if cause == nil {
		cause = errors.New("未知错误")
	}
	if err := model.RecordTaskError(taskID, category, operationName, sampleSQL, cause); err != nil {
		fmt.Fprintln(os.Stderr, "记录任务错误日志失败：", err)
	}
	variable.GormDb.Model(new(model.CnfTaskModel)).
		Where("task_id = ?", taskID).
		UpdateColumns(map[string]any{
			"status":     model.TaskStatusError,
			"prop":       "1.00",
			"updated_at": time.Now().Unix(),
		})
	message := fmt.Sprintf("%s失败：%v", category, cause)
	return message, errors.New(message)
}

func updateLogInfo(action, table, primaryKey string, values map[string]any) (string, string) {
	columns := make([]string, 0, len(values))
	for column := range values {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	assignments := make([]string, 0, len(columns))
	for _, column := range columns {
		assignments = append(assignments, fmt.Sprintf("`%s` = ?", escapeLogIdentifier(column)))
	}
	operationName := fmt.Sprintf("%s %s（%s）", action, table, strings.Join(columns, "、"))
	sampleSQL := fmt.Sprintf(
		"UPDATE `%s` SET %s WHERE `%s` = ?",
		escapeLogIdentifier(table),
		strings.Join(assignments, ", "),
		escapeLogIdentifier(primaryKey),
	)
	return operationName, sampleSQL
}

func selectLogInfo(action, table, primaryKey string, columns []string) (string, string) {
	selected := make([]string, 0, len(columns))
	for _, column := range columns {
		selected = append(selected, fmt.Sprintf("`%s`", escapeLogIdentifier(column)))
	}
	operationName := fmt.Sprintf("%s %s（%s）", action, table, strings.Join(columns, "、"))
	sampleSQL := fmt.Sprintf(
		"SELECT %s FROM `%s` WHERE `%s` = ?",
		strings.Join(selected, ", "),
		escapeLogIdentifier(table),
		escapeLogIdentifier(primaryKey),
	)
	return operationName, sampleSQL
}

func escapeLogIdentifier(value string) string {
	return strings.ReplaceAll(value, "`", "``")
}
