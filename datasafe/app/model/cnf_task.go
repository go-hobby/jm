package model

import (
	"crypto/rand"
	"data-safe/app/global/variable"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const (
	TaskStatusPending int8 = 1
	TaskStatusRunning int8 = 2
	TaskStatusSuccess int8 = 3
	TaskStatusError   int8 = 4
)

// CnfTask undefined
type CnfTaskModel struct {
	ID           int64  `json:"id" gorm:"id"`                         // ID
	TaskId       string `json:"task_id" gorm:"task_id"`               // ID
	Type         int8   `json:"type" gorm:"type"`                     // 类型 1:加密 2:解密
	AlgoId       int64  `json:"-" gorm:"-"`                           // 对应cnf_algo表ID
	CreatedAt    int64  `json:"created_at" gorm:"created_at"`         // 创建时间
	UpdatedAt    int64  `json:"updated_at" gorm:"updated_at"`         // 更新时间
	DataCount    int64  `json:"data_count" gorm:"data_count"`         // 影响数据量
	Status       int8   `json:"status" gorm:"status"`                 // 状态 1:未开始 2:进行中 3:已完成
	DataSourceId int64  `json:"data_source_id" gorm:"data_source_id"` // 对于cnf_data_source表ID
	StrategyIds  string `json:"strategy_ids" gorm:"strategy_ids"`     // 对应cnf_stategy表ID 多个用逗号隔开

	StatusStr string `json:"status_str" gorm:"-"`
	TypeStr   string `json:"type_str" gorm:"-"`
	Prop      string `json:"prop" gorm:"prop"`
	Duration  int64  `json:"duration" gorm:"duration"`
}

var taskTypeMap = map[int8]string{
	1: "全量加密任务",
	2: "全量解密任务",
	3: "数据备份任务",
}
var taskStatusMap = map[int8]string{
	TaskStatusPending: "未开始",
	TaskStatusRunning: "进行中",
	TaskStatusSuccess: "已完成",
	TaskStatusError:   "执行有错误",
}

// TableName 表名称
func (*CnfTaskModel) TableName() string {
	return "cnf_task"
}

func (c *CnfTaskModel) GetList(page, size int, search string) (data []*CnfTaskModel, count int64) {
	s := variable.GormDb.Model(c).Where("type IN ?", []int8{1, 2})
	if search != "" {
		s = s.Where("`task_id` like ?", "%"+search+"%")
	}
	var rows []*CnfTaskModel
	if err := s.Count(&count).Error; err != nil {
		return nil, 0
	}
	if err := s.Limit(size).Offset((page - 1) * size).Order("id desc").Find(&rows).Error; err != nil {
		return nil, 0
	}
	data = rows
	for _, datum := range data {
		if v, ok := taskStatusMap[datum.Status]; ok {
			datum.StatusStr = v
		}
		if v, ok := taskTypeMap[datum.Type]; ok {
			datum.TypeStr = v
		}
	}
	return
}

func GenerateOrderNumber() string {
	// 使用时间戳作为订单号的一部分
	timestamp := time.Now().UnixNano() / 1e6

	// 生成一个随机数作为订单号的另一部分
	randomNum, _ := rand.Int(rand.Reader, big.NewInt(1000000))

	// 将时间戳和随机数拼接成字符串，作为订单号
	return fmt.Sprintf("%d%06d", timestamp, randomNum)
}
func (c *CnfTaskModel) Add(data *CnfTaskModel) (err error) {
	data.TaskId = GenerateOrderNumber()
	data.Status = 1
	err = variable.GormDb.Model(c).Create(&data).Error
	return
}

func (c *CnfTaskModel) Del(id int64) (err error) {
	err = variable.GormDb.Where("id = ?", id).Delete(&c).Error
	return
}

func (c *CnfTaskModel) Edit(id int64, data any) (err error) {
	err = variable.GormDb.Model(c).Where("id = ?", id).UpdateColumns(data).Error
	return
}
func (c *CnfTaskModel) FindOne(where any) (data CnfTaskModel, err error) {
	err = variable.GormDb.Where(where).First(&data).Error
	return
}

type TaskDetail struct {
	Table    string `json:"table"`
	Columns  string `json:"columns"`
	AlgoName string `json:"algo_name"`
	Type     string `json:"type"`
}

func (c *CnfTaskModel) Details(id int64) (task CnfTaskModel, taskDetails []TaskDetail, err error) {
	err = variable.GormDb.Where("id = ?", id).First(&task).Error
	if err != nil {
		err = errors.New("任务不存在")
	}
	if v, ok := taskStatusMap[task.Status]; ok {
		task.StatusStr = v
	}
	if v, ok := taskTypeMap[task.Type]; ok {
		task.TypeStr = v
	}

	strategy := make([]CnfStrategyModel, 0)
	var in []string
	in = strings.Split(task.StrategyIds, ",")
	if len(in) == 0 {
		return
	}
	variable.GormDb.Where("id in ?", in).Find(&strategy)
	taskDetails = make([]TaskDetail, len(strategy))
	algo := make([]CnfAlgoModel, 0)
	variable.GormDb.Find(&algo)
	algoMap := make(map[int64]CnfAlgoModel)
	for _, model := range algo {
		algoMap[model.ID] = model
	}
	for k, v := range strategy {
		taskDetails[k].Table = v.Table
		taskDetails[k].Columns = v.Columns
		taskDetails[k].Type = v.Type
		if vue, ok := algoMap[v.AlgoId]; ok {
			taskDetails[k].AlgoName = vue.Name
		}
	}
	return
}
