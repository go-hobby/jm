package api

import (
	"context"
	"data-safe/app/common"
	"data-safe/app/global/consts"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/app/taskrunner"
	"data-safe/utils/gorm"
	"data-safe/utils/response"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type Task struct {
}

func (*Task) List(c *gin.Context) {
	cnfCnfTask := model.CnfTaskModel{}
	Params := struct {
		Page   int    `form:"page"`
		Size   int    `form:"size"`
		Search string `form:"search"`
	}{}
	c.BindQuery(&Params)
	if Params.Page == 0 {
		Params.Page = 1
	}
	if Params.Size == 0 {
		Params.Size = 10
	}
	data, count := cnfCnfTask.GetList(Params.Page, Params.Size, Params.Search)
	response.Success(c, consts.CurdStatusOkMsg, map[string]any{
		"list":  data,
		"count": count,
	})
	return
}

func (*Task) Add(c *gin.Context) {
	cnfCnfTask := model.CnfTaskModel{}
	if c.ShouldBindJSON(&cnfCnfTask) != nil {
		response.Fail(c, consts.ValidatorParamsCheckFailCode, consts.ValidatorParamsCheckFailMsg, "")
		return
	}
	timestamp := time.Now().UnixNano() / int64(time.Second)
	cnfCnfTask.UpdatedAt, cnfCnfTask.CreatedAt = timestamp, timestamp
	if cnfCnfTask.Add(&cnfCnfTask) != nil {
		response.Fail(c, consts.CurdCreatFailCode, consts.CurdCreatFailMsg, "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, map[string]int64{"id": cnfCnfTask.ID})
	return
}

func (*Task) Del(c *gin.Context) {
	cnfCnfTask := model.CnfTaskModel{}
	Params := struct {
		Id int64 `form:"id"`
	}{}
	c.BindQuery(&Params)
	task, _ := cnfCnfTask.FindOne(map[string]any{"id": Params.Id})
	if task.Status == 2 {
		response.Fail(c, consts.ServerOccurredErrorCode, "处理中不能删除", "")
		return
	}
	if cnfCnfTask.Del(Params.Id) != nil {
		response.Fail(c, consts.CurdDeleteFailCode, consts.CurdDeleteFailMsg, "")
		return
	}
	_ = model.DeleteTaskErrors(task.TaskId)
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*Task) Edit(c *gin.Context) {
	cnfCnfTask := model.CnfTaskModel{}
	type JSONData struct {
		ID           int64  `json:"id" gorm:"id"`                         // ID
		Type         int8   `json:"type" gorm:"type"`                     // 类型 1:加密 2:解密
		AlgoId       int64  `json:"algo_id" gorm:"algo_id"`               // 对应cnf_algo表ID
		CreatedAt    int64  `json:"created_at" gorm:"created_at"`         // 创建时间
		UpdatedAt    int64  `json:"updated_at" gorm:"updated_at"`         // 更新时间
		DataCount    int64  `json:"data_count" gorm:"data_count"`         // 影响数据量
		DataSourceId int64  `json:"data_source_id" gorm:"data_source_id"` // 对于cnf_data_source表ID
		StrategyIds  string `json:"strategy_ids" gorm:"strategy_ids"`     // 对应cnf_stategy表ID 多个用逗号隔开
	}
	var jsonData JSONData
	if c.ShouldBindJSON(&jsonData) != nil {
		response.Fail(c, consts.CurdUpdateFailCode, consts.CurdUpdateFailMsg, "")
		return
	}
	data, err := cnfCnfTask.FindOne(map[string]any{"id": jsonData.ID})
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, "当前任务不存在", "")
		return
	}
	if data.Status != 1 {
		response.Fail(c, consts.ServerOccurredErrorCode, "当前任务状态不能修改", "")
		return
	}
	timestamp := time.Now().UnixNano() / int64(time.Second)
	jsonData.UpdatedAt = timestamp
	if cnfCnfTask.Edit(jsonData.ID, jsonData) != nil {
		response.Fail(c, consts.CurdUpdateFailCode, consts.CurdUpdateFailMsg, "")
		return
	}
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func (*Task) Details(c *gin.Context) {
	cnfCnfTask := model.CnfTaskModel{}
	Params := struct {
		Id int64 `form:"id"`
	}{}
	c.BindQuery(&Params)

	task, details, err := cnfCnfTask.Details(Params.Id)
	if err != nil {
		response.Fail(c, consts.ServerOccurredErrorCode, err.Error(), "")
		return
	}
	cnfDataSource := model.CnfDataSourceModel{}
	sourceErr := cnfDataSource.FindOne(map[string]any{"id": task.DataSourceId})
	type Tasks struct {
		TaskId    string `json:"task_id"`
		TypeStr   string `json:"type_str"`
		StatusStr string `json:"status_str"`
		Status    int8   `json:"status"`
		CreatedAt int64  `json:"created_at"`
		Sh        string `json:"sh"`
		Address   string `json:"address"`
	}
	type Data struct {
		Task    Tasks                        `json:"task"`
		Details []model.TaskDetail           `json:"details"`
		Errors  []model.CnfTaskErrorLogModel `json:"errors"`
	}
	var data Data
	data.Task.TaskId = task.TaskId
	data.Task.StatusStr = task.StatusStr
	data.Task.Status = task.Status
	data.Task.TypeStr = task.TypeStr
	data.Task.CreatedAt = task.CreatedAt
	data.Details = details
	data.Errors = model.ListTaskErrors(task.TaskId)
	if sourceErr == nil {
		data.Task.Address = fmt.Sprintf("jdbc:%s://%s:%v/%s", cnfDataSource.Type, cnfDataSource.Ip, cnfDataSource.Port, cnfDataSource.Dbname)
	}
	if task.Type == 1 || task.Type == 2 {
		if taskrunner.Available() {
			data.Task.Sh = "由统一 jm 进程分批执行，无需外部 CLI"
		} else {
			data.Task.Sh = fmt.Sprintf("cd "+variable.Dir+"; ./srun4kEncryptionCli encryption --taskid %s", task.TaskId)
		}
	}
	response.Success(c, consts.CurdStatusOkMsg, data)
	return
}

func (*Task) Progress(c *gin.Context) {
	cnfCnfTask := model.CnfTaskModel{}
	Params := struct {
		Id int64 `form:"id"`
	}{}
	c.BindQuery(&Params)
	task, _ := cnfCnfTask.FindOne(Params.Id)
	if task.ID == 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "当前任务不存在", "")
		return
	}
	data := make(map[string]any)
	data["status"] = task.Status
	data["prop"] = task.Prop
	response.Success(c, consts.CurdStatusOkMsg, data)
	return
}

func (*Task) Exec(c *gin.Context) {
	cnfCnfTask := model.CnfTaskModel{}
	Params := struct {
		Id int64 `json:"id"`
	}{}
	c.ShouldBindJSON(&Params)
	data, _ := cnfCnfTask.FindOne(Params.Id)
	if data.ID == 0 {
		response.Fail(c, consts.ServerOccurredErrorCode, "当前任务不存在", "")
		return
	}

	if data.Status == 2 {
		response.Fail(c, consts.ServerOccurredErrorCode, "任务正在进行中", "")
		return
	}
	if data.Status == 3 {
		response.Fail(c, consts.ServerOccurredErrorCode, "任务已处理", "")
		return
	}
	if data.Type == 3 {
		response.Fail(c, consts.ServerOccurredErrorCode, "旧版备份任务已停用，请使用“数据备份”功能", "")
		return
	}
	cnfDataSource := model.CnfDataSourceModel{}
	variable.GormDb.Where("id = ?", data.DataSourceId).First(&cnfDataSource)
	if cnfDataSource.ID == 0 {
		_ = model.RecordTaskError(
			data.TaskId,
			"数据源连接",
			"读取数据源配置",
			"",
			fmt.Errorf("数据源不存在"),
		)
		variable.GormDb.Model(new(model.CnfTaskModel)).
			Where("id = ?", data.ID).
			UpdateColumns(map[string]any{"status": model.TaskStatusError, "updated_at": time.Now().Unix()})
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源不存在", "")
		return
	}
	_, err := gorm.GetDataSourceDB(cnfDataSource.ID, dataSourceDSN(&cnfDataSource))
	if err != nil {
		_ = model.RecordTaskError(
			data.TaskId,
			"数据源连接",
			fmt.Sprintf("连接源数据库 %s:%d/%s", cnfDataSource.Ip, cnfDataSource.Port, cnfDataSource.Dbname),
			"",
			err,
		)
		variable.GormDb.Model(new(model.CnfTaskModel)).
			Where("id = ?", data.ID).
			UpdateColumns(map[string]any{"status": model.TaskStatusError, "updated_at": time.Now().Unix()})
		response.Fail(c, consts.ServerOccurredErrorCode, "数据源连接失败，错误已记录到任务日志", "")
		return
	}
	if taskrunner.Available() {
		now := time.Now().Unix()
		result := variable.GormDb.Model(new(model.CnfTaskModel)).
			Where("id = ? AND status IN ?", data.ID, []int8{model.TaskStatusPending, model.TaskStatusError}).
			UpdateColumns(map[string]any{
				"status": model.TaskStatusRunning, "prop": "0.00", "duration": 0, "updated_at": now,
			})
		if result.Error != nil || result.RowsAffected != 1 {
			response.Fail(c, consts.ServerOccurredErrorCode, "任务状态已变化，无法启动", "")
			return
		}
		spec := taskrunner.Spec{
			ID: data.ID, TaskID: data.TaskId, Type: data.Type, DataSourceID: data.DataSourceId,
			DataSourceName: cnfDataSource.Name, StrategyIDs: data.StrategyIds,
		}
		go runUnifiedBatchTask(data, spec)
		response.Success(c, consts.CurdStatusOkMsg, nil)
		return
	}
	cliPath := filepath.Join(variable.Dir, "srun4kEncryptionCli")
	cmd := exec.Command(cliPath, "encryption", "--taskid", data.TaskId)
	if err := cmd.Start(); err != nil {
		_ = model.RecordTaskError(
			data.TaskId,
			"任务进程",
			"启动 srun4kEncryptionCli",
			"",
			err,
		)
		variable.GormDb.Model(new(model.CnfTaskModel)).
			Where("id = ?", data.ID).
			UpdateColumns(map[string]any{"status": model.TaskStatusError, "updated_at": time.Now().Unix()})
		response.Fail(c, consts.ServerOccurredErrorCode, "任务执行程序启动失败，错误已记录到任务日志", "")
		return
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			var current model.CnfTaskModel
			if variable.GormDb.First(&current, data.ID).Error == nil &&
				current.Status == model.TaskStatusRunning {
				_ = model.RecordTaskError(
					data.TaskId,
					"任务进程",
					"执行 srun4kEncryptionCli",
					"",
					err,
				)
				variable.GormDb.Model(new(model.CnfTaskModel)).
					Where("id = ? AND status = ?", data.ID, model.TaskStatusRunning).
					UpdateColumns(map[string]any{
						"status":     model.TaskStatusError,
						"updated_at": time.Now().Unix(),
					})
			}
		}
	}()
	response.Success(c, consts.CurdStatusOkMsg, nil)
	return
}

func runUnifiedBatchTask(task model.CnfTaskModel, spec taskrunner.Spec) {
	started := time.Now()
	progress := func(update taskrunner.Progress) {
		percent := float64(0)
		if update.Total > 0 {
			percent = float64(update.Completed) * 100 / float64(update.Total)
		}
		if percent > 99 {
			percent = 99
		}
		variable.GormDb.Model(new(model.CnfTaskModel)).
			Where("id = ? AND status = ?", task.ID, model.TaskStatusRunning).
			UpdateColumns(map[string]any{
				"prop": fmt.Sprintf("%.2f", percent), "duration": int64(time.Since(started).Seconds()),
				"updated_at": time.Now().Unix(),
			})
	}
	count, err := taskrunner.Execute(context.Background(), spec, progress)
	if err == nil && spec.Type == 2 {
		err = disableDecryptedStrategies(spec.StrategyIDs)
	}
	if err != nil {
		operation := "执行全量加密任务"
		if spec.Type == 2 {
			operation = "执行全量解密任务"
		}
		_ = model.RecordTaskError(task.TaskId, "批量任务", operation, "", err)
		variable.GormDb.Model(new(model.CnfTaskModel)).
			Where("id = ? AND status = ?", task.ID, model.TaskStatusRunning).
			UpdateColumns(map[string]any{
				"status": model.TaskStatusError, "updated_at": time.Now().Unix(),
				"duration": int64(time.Since(started).Seconds()),
			})
		return
	}
	variable.GormDb.Model(new(model.CnfTaskModel)).
		Where("id = ? AND status = ?", task.ID, model.TaskStatusRunning).
		UpdateColumns(map[string]any{
			"status": model.TaskStatusSuccess, "data_count": count, "prop": "100.00",
			"duration": int64(time.Since(started).Seconds()), "updated_at": time.Now().Unix(),
		})
}

func disableDecryptedStrategies(strategyIDs string) error {
	var ids []int64
	for _, text := range strings.Split(strategyIDs, ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return fmt.Errorf("任务没有选择有效策略")
	}
	if err := variable.GormDb.Model(new(model.CnfStrategyModel)).Where("id IN ?", ids).Update("status", 0).Error; err != nil {
		return fmt.Errorf("停用已解密策略: %w", err)
	}
	if err := common.RestartProxy(); err != nil {
		return fmt.Errorf("刷新代理策略: %w", err)
	}
	return nil
}
