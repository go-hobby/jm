package api

import (
	"data-safe/app/backup"
	"data-safe/app/global/consts"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/utils/response"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Backup struct{}

type backupScheduleResponse struct {
	ID             int64  `json:"id"`
	DataSourceID   int64  `json:"data_source_id"`
	Enabled        bool   `json:"enabled"`
	CronExpression string `json:"cron_expression"`
	RetentionDays  int    `json:"retention_days"`
	LastRunAt      int64  `json:"last_run_at"`
	NextRunAt      int64  `json:"next_run_at"`
	LastStatus     int8   `json:"last_status"`
	LastMessage    string `json:"last_message"`
}

func (*Backup) List(c *gin.Context) {
	params := struct {
		Page         int   `form:"page"`
		Size         int   `form:"size"`
		DataSourceID int64 `form:"data_source_id"`
	}{}
	_ = c.ShouldBindQuery(&params)
	if params.Page <= 0 {
		params.Page = 1
	}
	if params.Size <= 0 || params.Size > 200 {
		params.Size = 20
	}
	backupScope, err := backup.ActiveEncryptionScope(params.DataSourceID)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	backupTables := make([]string, 0, len(backupScope))
	for _, scope := range backupScope {
		backupTables = append(backupTables, scope.Table)
	}

	schedule := backupScheduleResponse{
		DataSourceID:   params.DataSourceID,
		Enabled:        false,
		CronExpression: "0 2 * * *",
		RetentionDays:  30,
	}
	var storedSchedule model.CnfBackupScheduleModel
	err = variable.GormDb.Where("data_source_id = ?", params.DataSourceID).First(&storedSchedule).Error
	if err == nil {
		schedule = scheduleResponse(storedSchedule)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		response.Fail(c, consts.ServerOccurredErrorCode, "查询定时备份设置失败", "")
		return
	}

	query := variable.GormDb.Model(&model.CnfBackupRecordModel{})
	if params.DataSourceID > 0 {
		query = query.Where("data_source_id = ?", params.DataSourceID)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "查询备份记录失败", "")
		return
	}
	var records []model.CnfBackupRecordModel
	if err := query.Order("id DESC").
		Limit(params.Size).
		Offset((params.Page - 1) * params.Size).
		Find(&records).Error; err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "查询备份记录失败", "")
		return
	}

	names := make(map[int64]string)
	var sources []model.CnfDataSourceModel
	if err := variable.GormDb.Select("id", "name").Find(&sources).Error; err == nil {
		for _, source := range sources {
			names[source.ID] = source.Name
		}
	}
	for index := range records {
		record := &records[index]
		record.DataSourceName = names[record.DataSourceID]
		record.StatusStr = backupStatusLabel(record.Status)
		record.RestoreStr = restoreStatusLabel(record.RestoreStatus)
		if record.TablesJSON != "" {
			var scopes []backup.EncryptionTableScope
			if err := json.Unmarshal([]byte(record.TablesJSON), &scopes); err == nil && len(scopes) > 0 {
				record.Scope = scopes
				for _, scope := range scopes {
					record.Tables = append(record.Tables, scope.Table)
				}
			} else {
				_ = json.Unmarshal([]byte(record.TablesJSON), &record.Tables)
			}
		}
	}

	response.Success(c, consts.CurdStatusOkMsg, map[string]any{
		"list":     records,
		"count":    count,
		"schedule": schedule,
		"tables":   backupTables,
		"scope":    backupScope,
	})
}

func (*Backup) SaveSchedule(c *gin.Context) {
	params := struct {
		DataSourceID   int64  `json:"data_source_id"`
		Enabled        bool   `json:"enabled"`
		CronExpression string `json:"cron_expression"`
		RetentionDays  int    `json:"retention_days"`
	}{}
	if err := c.ShouldBindJSON(&params); err != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "参数格式错误", "")
		return
	}
	schedule, err := backup.SaveSchedule(
		params.DataSourceID,
		params.Enabled,
		params.CronExpression,
		params.RetentionDays,
	)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, scheduleResponse(schedule))
}

func (*Backup) Run(c *gin.Context) {
	params := struct {
		DataSourceID int64 `json:"data_source_id"`
	}{}
	if err := c.ShouldBindJSON(&params); err != nil || params.DataSourceID <= 0 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "请选择数据源", "")
		return
	}
	record, err := backup.EnqueueBackup(params.DataSourceID, model.BackupTriggerManual)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	response.Success(c, "备份任务已启动", map[string]any{
		"id":        record.ID,
		"file_name": record.FileName,
		"status":    record.Status,
	})
}

func (*Backup) Restore(c *gin.Context) {
	params := struct {
		ID int64 `json:"id"`
	}{}
	if err := c.ShouldBindJSON(&params); err != nil || params.ID <= 0 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "请选择备份记录", "")
		return
	}
	if err := backup.RestoreBackup(params.ID); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	response.Success(c, "恢复任务已启动", nil)
}

func (*Backup) Delete(c *gin.Context) {
	id, err := strconv.ParseInt(c.Query("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, "备份记录参数错误", "")
		return
	}
	if err := backup.DeleteBackup(id); err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
}

func scheduleResponse(schedule model.CnfBackupScheduleModel) backupScheduleResponse {
	return backupScheduleResponse{
		ID:             schedule.ID,
		DataSourceID:   schedule.DataSourceID,
		Enabled:        schedule.Enabled == 1,
		CronExpression: schedule.CronExpression,
		RetentionDays:  schedule.RetentionDays,
		LastRunAt:      schedule.LastRunAt,
		NextRunAt:      schedule.NextRunAt,
		LastStatus:     schedule.LastStatus,
		LastMessage:    schedule.LastMessage,
	}
}

func backupStatusLabel(status int8) string {
	switch status {
	case model.BackupStatusRunning:
		return "备份中"
	case model.BackupStatusSuccess:
		return "备份成功"
	case model.BackupStatusFailed:
		return "备份失败"
	default:
		return "未开始"
	}
}

func restoreStatusLabel(status int8) string {
	switch status {
	case model.RestoreStatusRunning:
		return "恢复中"
	case model.RestoreStatusSuccess:
		return "恢复成功"
	case model.RestoreStatusFailed:
		return "恢复失败"
	default:
		return ""
	}
}
