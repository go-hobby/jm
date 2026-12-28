package backup

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"data-safe/app/global/variable"
	"data-safe/app/model"
	dsgorm "data-safe/utils/gorm"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

const (
	defaultTimeZone           = "Asia/Shanghai"
	defaultBackupDir          = "/srun3/backup/srun4k-encryption"
	defaultBackupTimeout      = 6 * time.Hour
	defaultRetentionDays      = 30
	maxRetentionDays          = 3650
	schedulerPollInterval     = 30 * time.Second
	scopedBackupFormatVersion = 1
	scopedBackupFileExtension = ".jsonl"
)

var (
	schedulerOnce sync.Once
	operations    = struct {
		sync.Mutex
		bySource map[int64]operation
	}{
		bySource: make(map[int64]operation),
	}
	safeFilePart = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)
)

type operation struct {
	kind     string
	recordID int64
}

type EncryptionTableScope struct {
	Table   string   `json:"table"`
	Columns []string `json:"columns"`
}

type backupTablePlan struct {
	Table       string   `json:"table"`
	PrimaryKeys []string `json:"primary_keys"`
	Columns     []string `json:"columns"`
}

type backupCell struct {
	Type  string `json:"type"`
	Value string `json:"value,omitempty"`
}

type backupLine struct {
	Type       string                `json:"type"`
	Version    int                   `json:"version,omitempty"`
	Database   string                `json:"database,omitempty"`
	Tables     []backupTablePlan     `json:"tables,omitempty"`
	Table      string                `json:"table,omitempty"`
	PrimaryKey map[string]backupCell `json:"primary_key,omitempty"`
	Values     map[string]backupCell `json:"values,omitempty"`
	Rows       int64                 `json:"rows,omitempty"`
}

// StartScheduler starts the in-process source-database backup dispatcher.
func StartScheduler() {
	schedulerOnce.Do(func() {
		recoverInterruptedOperations()
		go schedulerLoop()
	})
}

func schedulerLoop() {
	dispatchDueSchedules()
	ticker := time.NewTicker(schedulerPollInterval)
	defer ticker.Stop()
	for range ticker.C {
		dispatchDueSchedules()
	}
}

func dispatchDueSchedules() {
	if variable.GormDb == nil {
		return
	}
	now := time.Now()
	var schedules []model.CnfBackupScheduleModel
	err := variable.GormDb.
		Where("enabled = ? AND (next_run_at = 0 OR next_run_at <= ?)", 1, now.Unix()).
		Order("id").
		Find(&schedules).Error
	if err != nil {
		log.Printf("查询定时备份计划失败: %v", err)
		return
	}

	for index := range schedules {
		schedule := &schedules[index]
		nextRun, err := nextRunAt(schedule.CronExpression, now)
		if err != nil {
			variable.GormDb.Model(&model.CnfBackupScheduleModel{}).
				Where("id = ?", schedule.ID).
				Updates(map[string]any{
					"enabled":      0,
					"next_run_at":  0,
					"last_status":  model.BackupStatusFailed,
					"last_message": "定时表达式无效：" + err.Error(),
					"updated_at":   now.Unix(),
				})
			continue
		}

		result := variable.GormDb.Model(&model.CnfBackupScheduleModel{}).
			Where("id = ? AND next_run_at = ?", schedule.ID, schedule.NextRunAt).
			Updates(map[string]any{
				"next_run_at": nextRun.Unix(),
				"updated_at":  now.Unix(),
			})
		if result.Error != nil || result.RowsAffected == 0 {
			continue
		}

		if _, err := EnqueueBackup(schedule.DataSourceID, model.BackupTriggerSchedule); err != nil {
			message := truncateMessage("定时备份未启动：" + err.Error())
			variable.GormDb.Model(&model.CnfBackupScheduleModel{}).
				Where("id = ?", schedule.ID).
				Updates(map[string]any{
					"last_run_at":  now.Unix(),
					"last_status":  model.BackupStatusFailed,
					"last_message": message,
					"updated_at":   now.Unix(),
				})
		}
	}
}

func recoverInterruptedOperations() {
	if variable.GormDb == nil {
		return
	}
	now := time.Now().Unix()
	variable.GormDb.Model(&model.CnfBackupRecordModel{}).
		Where("status = ?", model.BackupStatusRunning).
		Updates(map[string]any{
			"status":        model.BackupStatusFailed,
			"error_message": "服务重启，备份任务已中断",
			"completed_at":  now,
		})
	variable.GormDb.Model(&model.CnfBackupRecordModel{}).
		Where("restore_status = ?", model.RestoreStatusRunning).
		Updates(map[string]any{
			"restore_status":  model.RestoreStatusFailed,
			"restore_message": "服务重启，恢复任务已中断",
		})
	variable.GormDb.Model(&model.CnfBackupScheduleModel{}).
		Where("last_status = ?", model.BackupStatusRunning).
		Updates(map[string]any{
			"last_status":  model.BackupStatusFailed,
			"last_message": "服务重启，上次备份已中断",
		})
}

func ValidateCron(expression string) error {
	_, err := cron.ParseStandard(strings.TrimSpace(expression))
	if err != nil {
		return fmt.Errorf("定时表达式无效: %w", err)
	}
	return nil
}

func nextRunAt(expression string, after time.Time) (time.Time, error) {
	schedule, err := cron.ParseStandard(strings.TrimSpace(expression))
	if err != nil {
		return time.Time{}, err
	}
	loc := backupLocation()
	return schedule.Next(after.In(loc)), nil
}

func backupLocation() *time.Location {
	name := strings.TrimSpace(os.Getenv("DATASAFE_BACKUP_TIMEZONE"))
	if name == "" {
		name = defaultTimeZone
	}
	location, err := time.LoadLocation(name)
	if err == nil {
		return location
	}
	return time.FixedZone("CST", 8*60*60)
}

// SaveSchedule creates or updates the automatic source-backup policy.
func SaveSchedule(sourceID int64, enabled bool, expression string, retentionDays int) (model.CnfBackupScheduleModel, error) {
	var result model.CnfBackupScheduleModel
	if sourceID <= 0 {
		return result, errors.New("请选择数据源")
	}
	expression = strings.TrimSpace(expression)
	if err := ValidateCron(expression); err != nil {
		return result, err
	}
	if retentionDays < 1 || retentionDays > maxRetentionDays {
		return result, fmt.Errorf("保留天数必须在 1 到 %d 天之间", maxRetentionDays)
	}

	var source model.CnfDataSourceModel
	if err := variable.GormDb.First(&source, sourceID).Error; err != nil {
		return result, errors.New("数据源不存在")
	}
	if !isSupportedSourceType(source.Type) {
		return result, errors.New("当前仅支持 MySQL/MariaDB/PostgreSQL 源数据备份")
	}

	now := time.Now()
	nextRun := int64(0)
	if enabled {
		next, err := nextRunAt(expression, now)
		if err != nil {
			return result, err
		}
		nextRun = next.Unix()
	}
	enabledValue := int8(0)
	if enabled {
		enabledValue = 1
	}

	err := variable.GormDb.Where("data_source_id = ?", sourceID).
		First(&result).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		result = model.CnfBackupScheduleModel{
			DataSourceID:   sourceID,
			Enabled:        enabledValue,
			CronExpression: expression,
			RetentionDays:  retentionDays,
			NextRunAt:      nextRun,
			CreatedAt:      now.Unix(),
			UpdatedAt:      now.Unix(),
		}
		if err := variable.GormDb.Create(&result).Error; err != nil {
			return model.CnfBackupScheduleModel{}, fmt.Errorf("保存定时备份设置失败: %w", err)
		}
		return result, nil
	case err != nil:
		return model.CnfBackupScheduleModel{}, fmt.Errorf("读取定时备份设置失败: %w", err)
	}

	if err := variable.GormDb.Model(&result).Updates(map[string]any{
		"enabled":         enabledValue,
		"cron_expression": expression,
		"retention_days":  retentionDays,
		"next_run_at":     nextRun,
		"updated_at":      now.Unix(),
	}).Error; err != nil {
		return model.CnfBackupScheduleModel{}, fmt.Errorf("保存定时备份设置失败: %w", err)
	}
	result.Enabled = enabledValue
	result.CronExpression = expression
	result.RetentionDays = retentionDays
	result.NextRunAt = nextRun
	result.UpdatedAt = now.Unix()
	return result, nil
}

// EnqueueBackup starts a backup containing only primary keys and encrypted
// columns for every table referenced by an active encryption strategy.
func EnqueueBackup(sourceID int64, trigger string) (model.CnfBackupRecordModel, error) {
	var source model.CnfDataSourceModel
	if err := variable.GormDb.First(&source, sourceID).Error; err != nil {
		return model.CnfBackupRecordModel{}, errors.New("数据源不存在")
	}
	if !isSupportedSourceType(source.Type) {
		return model.CnfBackupRecordModel{}, errors.New("当前仅支持 MySQL/MariaDB/PostgreSQL 源数据备份")
	}
	scopes, err := ActiveEncryptionScope(sourceID)
	if err != nil {
		return model.CnfBackupRecordModel{}, err
	}
	if len(scopes) == 0 {
		return model.CnfBackupRecordModel{}, errors.New("当前数据源没有已启用的加密策略，无需创建备份")
	}
	if trigger != model.BackupTriggerSchedule {
		trigger = model.BackupTriggerManual
	}
	if !claimOperation(sourceID, "backup", 0) {
		return model.CnfBackupRecordModel{}, errors.New("该数据源正在备份或恢复，请稍后再试")
	}

	now := time.Now()
	tablesJSON, err := json.Marshal(scopes)
	if err != nil {
		releaseOperation(sourceID)
		return model.CnfBackupRecordModel{}, fmt.Errorf("记录备份表范围失败: %w", err)
	}
	fileName := fmt.Sprintf(
		"%s_%s_%03d_%s%s",
		fileSafePart(source.Dbname),
		now.Format("20060102_150405"),
		now.Nanosecond()/int(time.Millisecond),
		trigger,
		scopedBackupFileExtension,
	)
	record := model.CnfBackupRecordModel{
		DataSourceID: source.ID,
		FileName:     fileName,
		TriggerType:  trigger,
		Status:       model.BackupStatusRunning,
		TablesJSON:   string(tablesJSON),
		StartedAt:    now.Unix(),
		CreatedAt:    now.Unix(),
	}
	if err := variable.GormDb.Create(&record).Error; err != nil {
		releaseOperation(sourceID)
		return model.CnfBackupRecordModel{}, fmt.Errorf("创建备份记录失败: %w", err)
	}
	updateOperationRecord(sourceID, record.ID)
	go runBackup(record, source, scopes)
	return record, nil
}

func runBackup(record model.CnfBackupRecordModel, source model.CnfDataSourceModel, scopes []EncryptionTableScope) {
	defer releaseOperation(source.ID)
	started := time.Now()
	backupRoot, err := ensureBackupDirectory()
	if err != nil {
		finishBackupFailure(record, source.ID, started, err)
		return
	}
	finalPath, err := backupPath(backupRoot, record.FileName)
	if err != nil {
		finishBackupFailure(record, source.ID, started, err)
		return
	}
	partialPath := finalPath + ".part"
	_ = os.Remove(partialPath)
	file, err := os.OpenFile(partialPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		finishBackupFailure(record, source.ID, started, fmt.Errorf("创建备份文件失败: %w", err))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), backupTimeout())
	defer cancel()
	_, err = writeTargetedBackup(ctx, file, source, scopes)
	if syncErr := file.Sync(); err == nil && syncErr != nil {
		err = syncErr
	}
	if closeErr := file.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(partialPath)
		if ctx.Err() == context.DeadlineExceeded {
			err = errors.New("备份超时")
		}
		finishBackupFailure(record, source.ID, started, err)
		return
	}
	if err := os.Rename(partialPath, finalPath); err != nil {
		_ = os.Remove(partialPath)
		finishBackupFailure(record, source.ID, started, fmt.Errorf("保存备份文件失败: %w", err))
		return
	}
	if err := os.Chmod(finalPath, 0o600); err != nil {
		_ = os.Remove(finalPath)
		finishBackupFailure(record, source.ID, started, fmt.Errorf("设置备份文件权限失败: %w", err))
		return
	}
	info, err := os.Stat(finalPath)
	if err != nil {
		finishBackupFailure(record, source.ID, started, fmt.Errorf("读取备份文件失败: %w", err))
		return
	}

	now := time.Now()
	duration := int64(now.Sub(started).Seconds())
	if err := variable.GormDb.Model(&model.CnfBackupRecordModel{}).
		Where("id = ?", record.ID).
		Updates(map[string]any{
			"file_size":     info.Size(),
			"status":        model.BackupStatusSuccess,
			"error_message": "",
			"completed_at":  now.Unix(),
			"duration":      duration,
		}).Error; err != nil {
		log.Printf("更新备份成功状态失败: %v", err)
	}
	updateScheduleResult(source.ID, model.BackupStatusSuccess, "备份成功："+record.FileName)
	pruneExpiredBackups(source.ID)
}

func writeTargetedBackup(
	ctx context.Context,
	writer io.Writer,
	source model.CnfDataSourceModel,
	scopes []EncryptionTableScope,
) (int64, error) {
	sourceGormDB, sqlDB, err := openSourceDatabase(source)
	if err != nil {
		return 0, err
	}
	defer sqlDB.Close()

	plans := make([]backupTablePlan, 0, len(scopes))
	for _, scope := range scopes {
		primaryKeys, err := dsgorm.GetPrimaryKeyColumns(ctx, sourceGormDB, sourceMetadataSchema(source), scope.Table)
		if err != nil {
			return 0, fmt.Errorf("读取表 %s 主键失败: %w", scope.Table, err)
		}
		if len(primaryKeys) == 0 {
			return 0, fmt.Errorf("表 %s 没有主键，无法通过主键恢复", scope.Table)
		}
		if len(scope.Columns) == 0 {
			return 0, fmt.Errorf("表 %s 没有加密字段", scope.Table)
		}
		plans = append(plans, backupTablePlan{
			Table:       scope.Table,
			PrimaryKeys: append([]string(nil), primaryKeys...),
			Columns:     append([]string(nil), scope.Columns...),
		})
	}

	tx, err := sqlDB.BeginTx(ctx, &sql.TxOptions{
		ReadOnly:  true,
		Isolation: sql.LevelRepeatableRead,
	})
	if err != nil {
		return 0, fmt.Errorf("启动一致性备份事务失败: %w", err)
	}
	defer tx.Rollback()

	totalRows, err := writeScopedBackupDialect(ctx, tx, source.Dbname, plans, writer, isPostgresSource(source.Type))
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("提交备份事务失败: %w", err)
	}
	return totalRows, nil
}

func writeScopedBackup(
	ctx context.Context,
	tx *sql.Tx,
	databaseName string,
	plans []backupTablePlan,
	writer io.Writer,
) (int64, error) {
	return writeScopedBackupDialect(ctx, tx, databaseName, plans, writer, false)
}

func writeScopedBackupDialect(
	ctx context.Context,
	tx *sql.Tx,
	databaseName string,
	plans []backupTablePlan,
	writer io.Writer,
	postgres bool,
) (int64, error) {
	encoder := json.NewEncoder(writer)
	if err := encoder.Encode(backupLine{
		Type:     "manifest",
		Version:  scopedBackupFormatVersion,
		Database: databaseName,
		Tables:   plans,
	}); err != nil {
		return 0, fmt.Errorf("写入备份清单失败: %w", err)
	}

	var totalRows int64
	for _, plan := range plans {
		query, columns, err := buildSelectSQLDialect(plan, postgres)
		if err != nil {
			return totalRows, err
		}
		rows, err := tx.QueryContext(ctx, query)
		if err != nil {
			return totalRows, fmt.Errorf("读取表 %s 失败: %w", plan.Table, err)
		}
		for rows.Next() {
			values := make([]any, len(columns))
			destinations := make([]any, len(columns))
			for index := range values {
				destinations[index] = &values[index]
			}
			if err := rows.Scan(destinations...); err != nil {
				_ = rows.Close()
				return totalRows, fmt.Errorf("读取表 %s 数据失败: %w", plan.Table, err)
			}
			cells := make(map[string]backupCell, len(columns))
			for index, column := range columns {
				cell, err := encodeBackupCell(values[index])
				if err != nil {
					_ = rows.Close()
					return totalRows, fmt.Errorf("编码表 %s 字段 %s 失败: %w", plan.Table, column, err)
				}
				cells[column] = cell
			}
			primaryKey := make(map[string]backupCell, len(plan.PrimaryKeys))
			for _, column := range plan.PrimaryKeys {
				primaryKey[column] = cells[column]
			}
			encryptedValues := make(map[string]backupCell, len(plan.Columns))
			for _, column := range plan.Columns {
				encryptedValues[column] = cells[column]
			}
			if err := encoder.Encode(backupLine{
				Type:       "row",
				Table:      plan.Table,
				PrimaryKey: primaryKey,
				Values:     encryptedValues,
			}); err != nil {
				_ = rows.Close()
				return totalRows, fmt.Errorf("写入表 %s 数据失败: %w", plan.Table, err)
			}
			totalRows++
		}
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil {
			return totalRows, fmt.Errorf("遍历表 %s 数据失败: %w", plan.Table, rowsErr)
		}
	}
	if err := encoder.Encode(backupLine{Type: "end", Rows: totalRows}); err != nil {
		return totalRows, fmt.Errorf("写入备份结束标记失败: %w", err)
	}
	return totalRows, nil
}

func finishBackupFailure(record model.CnfBackupRecordModel, sourceID int64, started time.Time, cause error) {
	now := time.Now()
	message := truncateMessage("源数据备份失败：" + cause.Error())
	if err := variable.GormDb.Model(&model.CnfBackupRecordModel{}).
		Where("id = ?", record.ID).
		Updates(map[string]any{
			"status":        model.BackupStatusFailed,
			"error_message": message,
			"completed_at":  now.Unix(),
			"duration":      int64(now.Sub(started).Seconds()),
		}).Error; err != nil {
		log.Printf("更新备份失败状态失败: %v", err)
	}
	updateScheduleResult(sourceID, model.BackupStatusFailed, message)
}

func updateScheduleResult(sourceID int64, status int8, message string) {
	now := time.Now().Unix()
	_ = variable.GormDb.Model(&model.CnfBackupScheduleModel{}).
		Where("data_source_id = ?", sourceID).
		Updates(map[string]any{
			"last_run_at":  now,
			"last_status":  status,
			"last_message": truncateMessage(message),
			"updated_at":   now,
		}).Error
}

// RestoreBackup updates only the encrypted columns stored in the backup. Each
// row is matched by its primary key, so all other columns remain untouched.
func RestoreBackup(recordID int64) error {
	var record model.CnfBackupRecordModel
	if err := variable.GormDb.First(&record, recordID).Error; err != nil {
		return errors.New("备份记录不存在")
	}
	if record.Status != model.BackupStatusSuccess {
		return errors.New("只有备份成功的文件才能恢复")
	}
	if record.RestoreStatus == model.RestoreStatusRunning {
		return errors.New("该备份正在恢复")
	}
	if !strings.HasSuffix(strings.ToLower(record.FileName), scopedBackupFileExtension) {
		return errors.New("旧版整表备份已停用，请重新创建按字段备份")
	}
	var source model.CnfDataSourceModel
	if err := variable.GormDb.First(&source, record.DataSourceID).Error; err != nil {
		return errors.New("备份对应的数据源不存在")
	}
	if !claimOperation(source.ID, "restore", record.ID) {
		return errors.New("该数据源正在备份或恢复，请稍后再试")
	}
	if err := variable.GormDb.Model(&model.CnfBackupRecordModel{}).
		Where("id = ?", record.ID).
		Updates(map[string]any{
			"restore_status":  model.RestoreStatusRunning,
			"restore_message": "",
			"restored_at":     0,
		}).Error; err != nil {
		releaseOperation(source.ID)
		return fmt.Errorf("启动恢复失败: %w", err)
	}
	go runRestore(record, source)
	return nil
}

type restoreFailureEntry struct {
	Time       string                `json:"time"`
	RecordID   int64                 `json:"record_id"`
	Table      string                `json:"table"`
	RowNumber  int64                 `json:"row_number"`
	PrimaryKey map[string]backupCell `json:"primary_key,omitempty"`
	Reason     string                `json:"reason"`
}

type restoreFailureLogger struct {
	recordID int64
	file     *os.File
	path     string
}

func newRestoreFailureLogger(recordID int64) *restoreFailureLogger {
	return &restoreFailureLogger{recordID: recordID}
}

func (l *restoreFailureLogger) Log(table string, rowNumber int64, primaryKey map[string]backupCell, cause error) {
	if cause == nil {
		cause = errors.New("未知错误")
	}
	if l.file == nil {
		directory := strings.TrimSpace(os.Getenv("DATASAFE_RESTORE_LOG_DIR"))
		if directory == "" {
			directory = "/srun3/log/srun4k-encryption"
		}
		if err := os.MkdirAll(directory, 0o750); err == nil {
			l.path = filepath.Join(
				directory,
				fmt.Sprintf("backup-restore-%d-%s.log", l.recordID, time.Now().Format("20060102-150405")),
			)
			if file, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				l.file = file
			}
		}
	}
	entry := restoreFailureEntry{
		Time:       time.Now().Format(time.RFC3339Nano),
		RecordID:   l.recordID,
		Table:      table,
		RowNumber:  rowNumber,
		PrimaryKey: primaryKey,
		Reason:     cause.Error(),
	}
	line, _ := json.Marshal(entry)
	if l.file != nil {
		if _, err := l.file.Write(append(line, '\n')); err == nil {
			return
		}
	}
	log.Printf("%s", line)
}

func (l *restoreFailureLogger) Path() string {
	return l.path
}

func (l *restoreFailureLogger) Close() {
	if l.file != nil {
		_ = l.file.Close()
	}
}

func runRestore(record model.CnfBackupRecordModel, source model.CnfDataSourceModel) {
	defer releaseOperation(source.ID)
	finish := func(status int8, message string) {
		update := map[string]any{
			"restore_status":  status,
			"restore_message": truncateMessage(message),
			"restored_at":     0,
		}
		if status == model.RestoreStatusSuccess {
			update["restored_at"] = time.Now().Unix()
		}
		if err := variable.GormDb.Model(&model.CnfBackupRecordModel{}).
			Where("id = ?", record.ID).
			Updates(update).Error; err != nil {
			log.Printf("更新恢复状态失败: %v", err)
		}
	}

	root, err := ensureBackupDirectory()
	if err != nil {
		finish(model.RestoreStatusFailed, "恢复失败："+err.Error())
		return
	}
	path, err := backupPath(root, record.FileName)
	if err != nil {
		finish(model.RestoreStatusFailed, "恢复失败："+err.Error())
		return
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		finish(model.RestoreStatusFailed, "恢复失败：备份文件不存在或为空")
		return
	}
	file, err := os.Open(path)
	if err != nil {
		finish(model.RestoreStatusFailed, "恢复失败：无法读取备份文件")
		return
	}
	defer file.Close()

	_, sqlDB, err := openSourceDatabase(source)
	if err != nil {
		finish(model.RestoreStatusFailed, "恢复失败："+err.Error())
		return
	}
	defer sqlDB.Close()

	ctx, cancel := context.WithTimeout(context.Background(), backupTimeout())
	defer cancel()
	failureLogger := newRestoreFailureLogger(record.ID)
	defer failureLogger.Close()
	restoredRows, skippedRows, err := applyScopedBackupDialect(
		ctx,
		sqlDB,
		source.Dbname,
		file,
		failureLogger.Log,
		isPostgresSource(source.Type),
	)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			err = errors.New("恢复超时")
		}
		message := fmt.Sprintf("恢复失败：%v；已成功 %d 条，跳过 %d 条", err, restoredRows, skippedRows)
		if failureLogger.Path() != "" {
			message += "；错误日志：" + failureLogger.Path()
		}
		finish(model.RestoreStatusFailed, message)
		return
	}
	message := fmt.Sprintf("恢复完成：成功 %d 条", restoredRows)
	if skippedRows > 0 {
		message += fmt.Sprintf("，跳过 %d 条", skippedRows)
		if failureLogger.Path() != "" {
			message += "；错误日志：" + failureLogger.Path()
		}
	}
	finish(model.RestoreStatusSuccess, message)
}

func applyScopedBackup(
	ctx context.Context,
	db *sql.DB,
	databaseName string,
	reader io.Reader,
	onFailure func(table string, rowNumber int64, primaryKey map[string]backupCell, cause error),
) (int64, int64, error) {
	return applyScopedBackupDialect(ctx, db, databaseName, reader, onFailure, false)
}

func applyScopedBackupDialect(
	ctx context.Context,
	db *sql.DB,
	databaseName string,
	reader io.Reader,
	onFailure func(table string, rowNumber int64, primaryKey map[string]backupCell, cause error),
	postgres bool,
) (int64, int64, error) {
	if onFailure == nil {
		onFailure = func(string, int64, map[string]backupCell, error) {}
	}
	decoder := json.NewDecoder(reader)
	var manifest backupLine
	if err := decoder.Decode(&manifest); err != nil {
		return 0, 0, fmt.Errorf("读取备份清单失败: %w", err)
	}
	if manifest.Type != "manifest" || manifest.Version != scopedBackupFormatVersion {
		return 0, 0, errors.New("备份文件格式不受支持")
	}
	if manifest.Database != databaseName {
		return 0, 0, fmt.Errorf("备份所属数据库为 %s，与当前数据源 %s 不一致", manifest.Database, databaseName)
	}
	if len(manifest.Tables) == 0 {
		return 0, 0, errors.New("备份清单中没有表")
	}

	plans := make(map[string]backupTablePlan, len(manifest.Tables))
	for _, plan := range manifest.Tables {
		if plan.Table == "" || len(plan.PrimaryKeys) == 0 || len(plan.Columns) == 0 {
			return 0, 0, errors.New("备份清单中的表、主键或字段为空")
		}
		if _, exists := plans[plan.Table]; exists {
			return 0, 0, fmt.Errorf("备份清单中的表 %s 重复", plan.Table)
		}
		if _, err := buildUpdateSQLDialect(plan, postgres); err != nil {
			return 0, 0, err
		}
		plans[plan.Table] = plan
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("启动恢复事务失败: %w", err)
	}
	defer tx.Rollback()

	statements := make(map[string]*sql.Stmt, len(plans))
	defer func() {
		for _, statement := range statements {
			_ = statement.Close()
		}
	}()

	var rowNumber int64
	var restored int64
	var skipped int64
	sawEnd := false
	for {
		var line backupLine
		err := decoder.Decode(&line)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return restored, skipped, fmt.Errorf("解析第 %d 条备份数据失败: %w", rowNumber+1, err)
		}
		switch line.Type {
		case "row":
			rowNumber++
			plan, exists := plans[line.Table]
			if !exists {
				onFailure(line.Table, rowNumber, line.PrimaryKey, fmt.Errorf("备份数据包含清单之外的表 %s", line.Table))
				skipped++
				continue
			}
			if err := validateRowKeys(line, plan); err != nil {
				onFailure(plan.Table, rowNumber, line.PrimaryKey, err)
				skipped++
				continue
			}
			args, err := restoreArguments(line, plan)
			if err != nil {
				onFailure(plan.Table, rowNumber, line.PrimaryKey, err)
				skipped++
				continue
			}
			statement := statements[plan.Table]
			if statement == nil {
				updateSQL, err := buildUpdateSQLDialect(plan, postgres)
				if err != nil {
					return restored, skipped, err
				}
				statement, err = tx.PrepareContext(ctx, updateSQL)
				if err != nil {
					return restored, skipped, fmt.Errorf("准备表 %s 恢复语句失败: %w", plan.Table, err)
				}
				statements[plan.Table] = statement
			}
			result, err := statement.ExecContext(ctx, args...)
			if err != nil {
				onFailure(plan.Table, rowNumber, line.PrimaryKey, err)
				skipped++
				if ctx.Err() != nil {
					return restored, skipped, ctx.Err()
				}
				continue
			}
			affected, err := result.RowsAffected()
			if err != nil {
				onFailure(plan.Table, rowNumber, line.PrimaryKey, err)
				skipped++
				continue
			}
			if affected != 1 {
				onFailure(plan.Table, rowNumber, line.PrimaryKey, errors.New("没有匹配到唯一主键"))
				skipped++
				continue
			}
			restored++
		case "end":
			if line.Rows != rowNumber {
				return restored, skipped, fmt.Errorf("备份文件行数校验失败：清单 %d 条，实际 %d 条", line.Rows, rowNumber)
			}
			sawEnd = true
		default:
			return restored, skipped, fmt.Errorf("未知的备份数据类型 %s", line.Type)
		}
		if sawEnd {
			break
		}
	}
	if !sawEnd {
		return restored, skipped, errors.New("备份文件不完整，缺少结束标记")
	}
	if err := tx.Commit(); err != nil {
		return restored, skipped, fmt.Errorf("提交恢复事务失败: %w", err)
	}
	return restored, skipped, nil
}

func validateRowKeys(line backupLine, plan backupTablePlan) error {
	expectedPrimaryKeys := make(map[string]struct{}, len(plan.PrimaryKeys))
	for _, column := range plan.PrimaryKeys {
		expectedPrimaryKeys[column] = struct{}{}
	}
	if len(line.PrimaryKey) != len(expectedPrimaryKeys) {
		return fmt.Errorf("表 %s 的主键数据不完整", plan.Table)
	}
	for column := range line.PrimaryKey {
		if _, exists := expectedPrimaryKeys[column]; !exists {
			return fmt.Errorf("表 %s 包含清单之外的主键 %s", plan.Table, column)
		}
	}

	expectedColumns := make(map[string]struct{}, len(plan.Columns))
	for _, column := range plan.Columns {
		expectedColumns[column] = struct{}{}
	}
	if len(line.Values) != len(expectedColumns) {
		return fmt.Errorf("表 %s 的加密字段数据不完整", plan.Table)
	}
	for column := range line.Values {
		if _, exists := expectedColumns[column]; !exists {
			return fmt.Errorf("表 %s 包含清单之外的字段 %s", plan.Table, column)
		}
	}
	return nil
}

func restoreArguments(line backupLine, plan backupTablePlan) ([]any, error) {
	args := make([]any, 0, len(plan.Columns)+len(plan.PrimaryKeys))
	for _, column := range plan.Columns {
		value, err := decodeBackupCell(line.Values[column])
		if err != nil {
			return nil, fmt.Errorf("解析表 %s 字段 %s 失败: %w", plan.Table, column, err)
		}
		args = append(args, value)
	}
	for _, column := range plan.PrimaryKeys {
		value, err := decodeBackupCell(line.PrimaryKey[column])
		if err != nil {
			return nil, fmt.Errorf("解析表 %s 主键 %s 失败: %w", plan.Table, column, err)
		}
		args = append(args, value)
	}
	return args, nil
}

func buildSelectSQL(plan backupTablePlan) (string, []string, error) {
	return buildSelectSQLDialect(plan, false)
}

func buildSelectSQLDialect(plan backupTablePlan, postgres bool) (string, []string, error) {
	table, err := quoteBackupIdentifier(plan.Table, postgres)
	if err != nil {
		return "", nil, fmt.Errorf("表名无效: %w", err)
	}
	columns := selectColumns(plan)
	quotedColumns := make([]string, 0, len(columns))
	for _, column := range columns {
		quoted, err := quoteBackupIdentifier(column, postgres)
		if err != nil {
			return "", nil, fmt.Errorf("表 %s 字段名无效: %w", plan.Table, err)
		}
		quotedColumns = append(quotedColumns, quoted)
	}
	orderColumns := make([]string, 0, len(plan.PrimaryKeys))
	for _, column := range plan.PrimaryKeys {
		quoted, err := quoteBackupIdentifier(column, postgres)
		if err != nil {
			return "", nil, fmt.Errorf("表 %s 主键名无效: %w", plan.Table, err)
		}
		orderColumns = append(orderColumns, quoted)
	}
	query := fmt.Sprintf(
		"SELECT %s FROM %s ORDER BY %s",
		strings.Join(quotedColumns, ", "),
		table,
		strings.Join(orderColumns, ", "),
	)
	return query, columns, nil
}

func buildUpdateSQL(plan backupTablePlan) (string, error) {
	return buildUpdateSQLDialect(plan, false)
}

func buildUpdateSQLDialect(plan backupTablePlan, postgres bool) (string, error) {
	table, err := quoteBackupIdentifier(plan.Table, postgres)
	if err != nil {
		return "", fmt.Errorf("表名无效: %w", err)
	}
	assignments := make([]string, 0, len(plan.Columns))
	argument := 0
	placeholder := func() string {
		if postgres {
			argument++
			return fmt.Sprintf("$%d", argument)
		}
		return "?"
	}
	for _, column := range plan.Columns {
		quoted, err := quoteBackupIdentifier(column, postgres)
		if err != nil {
			return "", fmt.Errorf("表 %s 字段名无效: %w", plan.Table, err)
		}
		assignments = append(assignments, quoted+" = "+placeholder())
	}
	conditions := make([]string, 0, len(plan.PrimaryKeys))
	for _, column := range plan.PrimaryKeys {
		quoted, err := quoteBackupIdentifier(column, postgres)
		if err != nil {
			return "", fmt.Errorf("表 %s 主键名无效: %w", plan.Table, err)
		}
		conditions = append(conditions, quoted+" = "+placeholder())
	}
	return fmt.Sprintf(
		"UPDATE %s SET %s WHERE %s",
		table,
		strings.Join(assignments, ", "),
		strings.Join(conditions, " AND "),
	), nil
}

func quoteBackupIdentifier(value string, postgres bool) (string, error) {
	quoted, err := dsgorm.QuoteIdentifier(value)
	if err != nil || !postgres {
		return quoted, err
	}
	if len(quoted) >= 2 && quoted[0] == '`' && quoted[len(quoted)-1] == '`' {
		value = strings.ReplaceAll(quoted[1:len(quoted)-1], "``", "`")
		return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`, nil
	}
	return quoted, nil
}

func selectColumns(plan backupTablePlan) []string {
	seen := make(map[string]struct{}, len(plan.PrimaryKeys)+len(plan.Columns))
	columns := make([]string, 0, len(plan.PrimaryKeys)+len(plan.Columns))
	for _, column := range append(append([]string(nil), plan.PrimaryKeys...), plan.Columns...) {
		if _, exists := seen[column]; exists {
			continue
		}
		seen[column] = struct{}{}
		columns = append(columns, column)
	}
	return columns
}

func encodeBackupCell(value any) (backupCell, error) {
	switch typed := value.(type) {
	case nil:
		return backupCell{Type: "null"}, nil
	case string:
		return backupCell{Type: "string", Value: typed}, nil
	case []byte:
		return backupCell{Type: "bytes", Value: base64.StdEncoding.EncodeToString(typed)}, nil
	case int:
		return backupCell{Type: "int64", Value: strconv.FormatInt(int64(typed), 10)}, nil
	case int8:
		return backupCell{Type: "int64", Value: strconv.FormatInt(int64(typed), 10)}, nil
	case int16:
		return backupCell{Type: "int64", Value: strconv.FormatInt(int64(typed), 10)}, nil
	case int32:
		return backupCell{Type: "int64", Value: strconv.FormatInt(int64(typed), 10)}, nil
	case int64:
		return backupCell{Type: "int64", Value: strconv.FormatInt(typed, 10)}, nil
	case uint:
		return backupCell{Type: "uint64", Value: strconv.FormatUint(uint64(typed), 10)}, nil
	case uint8:
		return backupCell{Type: "uint64", Value: strconv.FormatUint(uint64(typed), 10)}, nil
	case uint16:
		return backupCell{Type: "uint64", Value: strconv.FormatUint(uint64(typed), 10)}, nil
	case uint32:
		return backupCell{Type: "uint64", Value: strconv.FormatUint(uint64(typed), 10)}, nil
	case uint64:
		return backupCell{Type: "uint64", Value: strconv.FormatUint(typed, 10)}, nil
	case float32:
		return backupCell{Type: "float64", Value: strconv.FormatFloat(float64(typed), 'g', -1, 32)}, nil
	case float64:
		return backupCell{Type: "float64", Value: strconv.FormatFloat(typed, 'g', -1, 64)}, nil
	case bool:
		return backupCell{Type: "bool", Value: strconv.FormatBool(typed)}, nil
	case time.Time:
		return backupCell{Type: "time", Value: typed.Format(time.RFC3339Nano)}, nil
	default:
		return backupCell{}, fmt.Errorf("不支持的字段值类型 %T", value)
	}
}

func decodeBackupCell(cell backupCell) (any, error) {
	switch cell.Type {
	case "null":
		return nil, nil
	case "string":
		return cell.Value, nil
	case "bytes":
		value, err := base64.StdEncoding.DecodeString(cell.Value)
		if err != nil {
			return nil, err
		}
		return value, nil
	case "int64":
		return strconv.ParseInt(cell.Value, 10, 64)
	case "uint64":
		return strconv.ParseUint(cell.Value, 10, 64)
	case "float64":
		return strconv.ParseFloat(cell.Value, 64)
	case "bool":
		return strconv.ParseBool(cell.Value)
	case "time":
		return time.Parse(time.RFC3339Nano, cell.Value)
	default:
		return nil, fmt.Errorf("未知字段值类型 %q", cell.Type)
	}
}

func openSourceDatabase(source model.CnfDataSourceModel) (*gorm.DB, *sql.DB, error) {
	var dsn string
	if isPostgresSource(source.Type) {
		caPath := source.CaPath
		certPath := ""
		keyPath := ""
		if source.TLSCertificateID > 0 {
			if certificate, err := model.FindTLSCertificate(source.TLSCertificateID); err == nil {
				if strings.TrimSpace(certificate.KeyPath) != "" {
					certPath = certificate.CertPath
					keyPath = certificate.KeyPath
				}
				if caPath == "" {
					if strings.TrimSpace(certificate.CAPath) != "" {
						caPath = certificate.CAPath
					} else if strings.TrimSpace(certificate.KeyPath) == "" {
						caPath = certificate.CertPath
					}
				}
			}
		}
		dsn = dsgorm.BuildPostgresDSNWithOptions(
			source.Username, source.Password, source.Ip, source.Port, source.Dbname,
			sourceMetadataSchema(source), "10s", source.PostgresSSLMode, caPath, certPath, keyPath,
		)
	} else {
		dsn = dsgorm.BuildMysqlDSN(
			source.Username,
			source.Password,
			source.Ip,
			source.Port,
			source.Dbname,
			"10s",
			source.CaPath,
			source.MysqlTLSVersion,
		)
	}
	sourceGormDB, err := dsgorm.GetSqlDriver(dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("连接源数据库失败: %w", err)
	}
	sqlDB, err := sourceGormDB.DB()
	if err != nil {
		return nil, nil, fmt.Errorf("获取源数据库连接失败: %w", err)
	}
	return sourceGormDB, sqlDB, nil
}

// DeleteBackup removes one inactive backup record and its backup file.
func DeleteBackup(recordID int64) error {
	var record model.CnfBackupRecordModel
	if err := variable.GormDb.First(&record, recordID).Error; err != nil {
		return errors.New("备份记录不存在")
	}
	if record.Status == model.BackupStatusRunning || record.RestoreStatus == model.RestoreStatusRunning {
		return errors.New("备份或恢复处理中，不能删除")
	}
	if !claimOperation(record.DataSourceID, "delete", record.ID) {
		return errors.New("该数据源正在备份或恢复，请稍后再试")
	}
	defer releaseOperation(record.DataSourceID)

	root, err := ensureBackupDirectory()
	if err != nil {
		return err
	}
	path, err := backupPath(root, record.FileName)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("删除备份文件失败: %w", err)
	}
	if err := variable.GormDb.Delete(&record).Error; err != nil {
		return fmt.Errorf("删除备份记录失败: %w", err)
	}
	return nil
}

func pruneExpiredBackups(sourceID int64) {
	retentionDays := defaultRetentionDays
	var schedule model.CnfBackupScheduleModel
	if err := variable.GormDb.Where("data_source_id = ?", sourceID).First(&schedule).Error; err == nil &&
		schedule.RetentionDays > 0 {
		retentionDays = schedule.RetentionDays
	}
	cutoff := time.Now().AddDate(0, 0, -retentionDays).Unix()
	var expired []model.CnfBackupRecordModel
	if err := variable.GormDb.
		Where("data_source_id = ? AND status = ? AND created_at < ?", sourceID, model.BackupStatusSuccess, cutoff).
		Find(&expired).Error; err != nil {
		return
	}
	root, err := ensureBackupDirectory()
	if err != nil {
		return
	}
	for index := range expired {
		path, err := backupPath(root, expired[index].FileName)
		if err != nil {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			continue
		}
		_ = variable.GormDb.Delete(&expired[index]).Error
	}
}

func ActiveEncryptionTables(sourceID int64) ([]string, error) {
	scopes, err := ActiveEncryptionScope(sourceID)
	if err != nil {
		return nil, err
	}
	return scopeTableNames(scopes), nil
}

func ActiveEncryptionScope(sourceID int64) ([]EncryptionTableScope, error) {
	if sourceID <= 0 {
		return []EncryptionTableScope{}, nil
	}
	var strategies []model.CnfStrategyModel
	err := variable.GormDb.Model(&model.CnfStrategyModel{}).
		Select([]string{"table", "columns"}).
		Where("data_source_id = ? AND status = ? AND algo_type = ?", sourceID, 1, 1).
		Find(&strategies).Error
	if err != nil {
		return nil, fmt.Errorf("查询加密策略涉及的表和字段失败: %w", err)
	}
	grouped := make(map[string]map[string]struct{})
	for _, strategy := range strategies {
		table := strings.TrimSpace(strategy.Table)
		column := strings.TrimSpace(strategy.Columns)
		if table == "" || column == "" {
			continue
		}
		if _, err := dsgorm.QuoteIdentifier(table); err != nil {
			return nil, fmt.Errorf("加密策略中的表名不合法 %q: %w", table, err)
		}
		if _, err := dsgorm.QuoteIdentifier(column); err != nil {
			return nil, fmt.Errorf("加密策略中的字段名不合法 %q: %w", column, err)
		}
		if grouped[table] == nil {
			grouped[table] = make(map[string]struct{})
		}
		grouped[table][column] = struct{}{}
	}
	tableNames := make([]string, 0, len(grouped))
	for table := range grouped {
		tableNames = append(tableNames, table)
	}
	sort.Strings(tableNames)
	scopes := make([]EncryptionTableScope, 0, len(tableNames))
	for _, table := range tableNames {
		columns := make([]string, 0, len(grouped[table]))
		for column := range grouped[table] {
			columns = append(columns, column)
		}
		sort.Strings(columns)
		scopes = append(scopes, EncryptionTableScope{Table: table, Columns: columns})
	}
	return scopes, nil
}

func scopeTableNames(scopes []EncryptionTableScope) []string {
	tables := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		tables = append(tables, scope.Table)
	}
	sort.Strings(tables)
	return tables
}

func ensureBackupDirectory() (string, error) {
	root := strings.TrimSpace(os.Getenv("DATASAFE_BACKUP_DIR"))
	if root == "" {
		root = defaultBackupDir
	}
	root = filepath.Clean(root)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("创建备份目录失败: %w", err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return "", fmt.Errorf("设置备份目录权限失败: %w", err)
	}
	return root, nil
}

func backupPath(root, fileName string) (string, error) {
	if fileName == "" || strings.ContainsRune(fileName, '\\') || filepath.Base(fileName) != fileName {
		return "", errors.New("备份文件名无效")
	}
	path := filepath.Join(root, fileName)
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return "", errors.New("备份文件路径无效")
	}
	return path, nil
}

func fileSafePart(value string) string {
	value = strings.TrimSpace(value)
	value = safeFilePart.ReplaceAllString(value, "_")
	value = strings.Trim(value, "._-")
	if value == "" {
		return "database"
	}
	return value
}

func isMySQLFamily(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "mysql", "mariadb":
		return true
	default:
		return false
	}
}

func isPostgresSource(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "postgres", "postgresql", "pg", "pgx":
		return true
	default:
		return false
	}
}

func isSupportedSourceType(value string) bool {
	return isMySQLFamily(value) || isPostgresSource(value)
}

func sourceMetadataSchema(source model.CnfDataSourceModel) string {
	if !isPostgresSource(source.Type) {
		return source.Dbname
	}
	if schema := strings.TrimSpace(source.Schema); schema != "" {
		return schema
	}
	return "public"
}

func backupTimeout() time.Duration {
	value := strings.TrimSpace(os.Getenv("DATASAFE_BACKUP_TIMEOUT"))
	if value == "" {
		return defaultBackupTimeout
	}
	duration, err := time.ParseDuration(value)
	if err != nil || duration <= 0 {
		return defaultBackupTimeout
	}
	return duration
}

func truncateMessage(value string) string {
	const maxRunes = 500
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= maxRunes {
		return string(runes)
	}
	return string(runes[:maxRunes])
}

func claimOperation(sourceID int64, kind string, recordID int64) bool {
	operations.Lock()
	defer operations.Unlock()
	if _, exists := operations.bySource[sourceID]; exists {
		return false
	}
	operations.bySource[sourceID] = operation{kind: kind, recordID: recordID}
	return true
}

func updateOperationRecord(sourceID, recordID int64) {
	operations.Lock()
	defer operations.Unlock()
	current := operations.bySource[sourceID]
	current.recordID = recordID
	operations.bySource[sourceID] = current
}

func releaseOperation(sourceID int64) {
	operations.Lock()
	delete(operations.bySource, sourceID)
	operations.Unlock()
}
