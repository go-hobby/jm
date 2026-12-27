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
	if !taskrunner.Available() {
		_ = model.RecordTaskError(
			data.TaskId,
			"任务执行器",
			"启动统一任务执行器",
			"",
			fmt.Errorf("统一任务执行器不可用"),
		)
		variable.GormDb.Model(new(model.CnfTaskModel)).
			Where("id = ?", data.ID).
			UpdateColumns(map[string]any{"status": model.TaskStatusError, "updated_at": time.Now().Unix()})
		response.Fail(c, consts.ServerOccurredErrorCode, "统一任务执行器不可用，错误已记录到任务日志", "")
		return
	}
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
	if err := shrinkDecryptedStrategyColumns(ids); err != nil {
		return fmt.Errorf("恢复原字段长度: %w", err)
	}
	return nil
}

func canShrinkDecryptedStrategy(strategy *model.CnfStrategyModel, remainingActive int64) bool {
	return strategy != nil && strategy.AlgoType == 1 && strategy.Number > 0 && remainingActive == 0
}

func shrinkDecryptedStrategyColumns(ids []int64) error {
	var strategies []model.CnfStrategyModel
	if err := variable.GormDb.Where("id IN ?", ids).Find(&strategies).Error; err != nil {
		return err
	}
	for index := range strategies {
		strategy := &strategies[index]
		var remaining int64
		if err := variable.GormDb.Model(new(model.CnfStrategyModel)).
			Where("data_source_id = ? AND `table` = ? AND `columns` = ? AND algo_type = 1 AND status = 1",
				strategy.DataSourceId, strategy.Table, strategy.Columns).
			Count(&remaining).Error; err != nil {
			return err
		}
		if !canShrinkDecryptedStrategy(strategy, remaining) {
			continue
		}
		cnfDataSource := model.CnfDataSourceModel{}
		if cnfDataSource.FindOne(map[string]any{"id": strategy.DataSourceId}) != nil {
			return fmt.Errorf("数据源 %d 不存在", strategy.DataSourceId)
		}
		db, err := gorm.GetDataSourceDB(cnfDataSource.ID, dataSourceDSN(&cnfDataSource))
		if err != nil {
			return fmt.Errorf("连接数据源失败: %w", err)
		}
		var version string
		if err := db.Raw("SELECT VERSION()").Scan(&version).Error; err != nil {
			return err
		}
		mariaDB := strings.Contains(strings.ToLower(version), "mariadb")
		var info strategyColumnInfo
		if err := db.Raw(`
			SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, COLUMN_COMMENT, EXTRA
			FROM INFORMATION_SCHEMA.COLUMNS
			WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ?`,
			strategy.Table, strategy.Columns).Scan(&info).Error; err != nil {
			return err
		}
		if info.TableName == "" || info.ColumnName == "" {
			return fmt.Errorf("字段 %s.%s 不存在", strategy.Table, strategy.Columns)
		}
		tableName, err := gorm.QuoteIdentifier(info.TableName)
		if err != nil {
			return err
		}
		columnName, err := gorm.QuoteIdentifier(info.ColumnName)
		if err != nil {
			return err
		}
		targetLength := int(strategy.Number)
		var maxLength int
		if err := db.Raw(fmt.Sprintf("SELECT COALESCE(MAX(CHAR_LENGTH(%s)), 0) FROM %s", columnName, tableName)).
			Scan(&maxLength).Error; err != nil {
			return err
		}
		if maxLength > targetLength {
			return fmt.Errorf("字段 %s.%s 数据最大长度 %d 超过原长度 %d，拒绝缩容",
				strategy.Table, strategy.Columns, maxLength, targetLength)
		}
		nullable := "NOT NULL"
		if info.IsNullable == "YES" {
			nullable = "NULL"
		}
		defaultClause := buildColumnDefaultClause(info, mariaDB)
		commentClause := ""
		if info.ColumnComment != "" {
			commentClause = " COMMENT " + gorm.QuoteMySQLString(info.ColumnComment)
		}
		alterSQL := fmt.Sprintf("ALTER TABLE %s MODIFY COLUMN %s VARCHAR(%d) %s%s%s",
			tableName, columnName, targetLength, nullable, defaultClause, commentClause)
		if err := gorm.AlterColumnSync(context.Background(), db, alterSQL); err != nil {
			return err
		}
	}
	return nil
}
