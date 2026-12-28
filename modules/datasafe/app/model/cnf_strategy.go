package model

import (
	"data-safe/app/global/variable"
)

// CnfStrategy 加密策略表
type CnfStrategyModel struct {
	ID           int64  `json:"id" gorm:"id"`                         // ID
	DataSourceId int64  `json:"data_source_id" gorm:"data_source_id"` // 对应cnf_data_source表ID
	Table        string `json:"table" gorm:"table"`                   // 表名称
	Columns      string `json:"columns" gorm:"columns"`               // 列名称
	AlgoId       int64  `json:"algo_id" gorm:"algo_id"`               // 对应cnf_algo表ID
	CreatedAt    int64  `json:"created_at" gorm:"created_at"`         // 创建时间
	UpdatedAt    int64  `json:"updated_at" gorm:"updated_at"`         // 更新时间
	Type         string `json:"type" gorm:"type"`                     // 字段类型
	Number       int    `json:"number" gorm:"number"`                 // 字段原长度
	Status       int8   `json:"status" gorm:"status"`                 // 状态 1:开启 2:关闭
	DataCount    int64  `json:"data_count" gorm:"data_count"`         // 加密数据量
	M            int64  `json:"m" gorm:"m"`
	N            int64  `json:"n" gorm:"n"`
	ReplaceChar  string `json:"replace_char" gorm:"replace_char"`
	SpecialChar  string `json:"special_char" gorm:"special_char"`
	AlgoType     int8   `json:"algo_type" gorm:"algo_type"`
}
type AddStrategyJSONData struct {
	DataSourceId int64  `json:"data_source_id" gorm:"data_source_id"` // 对应cnf_data_source表ID
	Table        string `json:"table" gorm:"table"`                   // 表名称
	Columns      string `json:"columns" gorm:"columns"`               // 列名称
	AlgoId       int64  `json:"algo_id" gorm:"algo_id"`               // 对应cnf_algo表ID
	CreatedAt    int64  `json:"created_at" gorm:"created_at"`         // 创建时间
	UpdatedAt    int64  `json:"updated_at" gorm:"updated_at"`         // 更新时间
	Type         string `json:"type" gorm:"type"`                     // 字段类型
}

// TableName 表名称
func (*CnfStrategyModel) TableName() string {
	return "cnf_strategy"
}

func (c *CnfStrategyModel) GetCount(status int) (count int64) {
	db := variable.GormDb.Model(c)
	if status != 0 {
		db.Where("status = ?", status)
	}
	db.Count(&count)
	return
}

type Strategy struct {
	AlgoId int    `json:"algo_id"`
	Count  int    `json:"count"`
	Name   string `json:"name"`
}

func (c *CnfStrategyModel) GetEncryptionAlgorithmCount(status int) (data []*Strategy, count int) {
	variable.GormDb.Model(c).Select("algo_id", "sum(data_count) as count").Group("algo_id").Where("status = ? and algo_id in ?", status, []int64{1, 2, 3, 4, 5, 6, 7}).Scan(&data)
	var algoId []int
	for _, v := range data {
		algoId = append(algoId, v.AlgoId)
	}
	type algo struct {
		Name string `gorm:"name"`
		Id   int    `gorm:"id"`
	}
	algos := make([]algo, 0)
	variable.GormDb.Model(new(CnfAlgoModel)).Select("name", "id").Where("id in ? and type =  ?", algoId, 1).Find(&algos)
	var algoMaps = make(map[int]algo)
	for _, m := range algos {
		algoMaps[m.Id] = m
	}
	for _, datum := range data {
		if v, ok := algoMaps[datum.AlgoId]; ok {
			datum.Name = v.Name
		}
		count += datum.Count
	}

	return
}

func (c *CnfStrategyModel) GetEncryptionTop(status int) (data []map[string]any) {
	variable.GormDb.Model(c).Select([]string{"columns", "data_count", "data_source_id", "table"}).
		Where("status = ?", status).Order("data_count desc").Limit(10).Scan(&data)
	var dataSourceIds = make([]int64, len(data))
	for i, datum := range data {
		if id, ok := datum["data_source_id"].(uint32); ok {
			dataSourceIds[i] = int64(id)
		}
	}
	cnfDataSource := make([]CnfDataSourceModel, 0)
	cnfDataSourceMap := make(map[int64]CnfDataSourceModel)
	variable.GormDb.Select("id,name,ip").Where("id IN ?", dataSourceIds).Find(&cnfDataSource)
	for _, model := range cnfDataSource {
		cnfDataSourceMap[model.ID] = model
	}
	for _, datum := range data {
		if id, ok := datum["data_source_id"].(uint32); ok {
			datum["data_source_name"] = cnfDataSourceMap[int64(id)].Name
			datum["data_source_ip"] = cnfDataSourceMap[int64(id)].Ip
		}
	}
	return
}

func (c *CnfStrategyModel) GetDataCount(status int) (count int64) {
	type co struct {
		Count int64
	}
	scan := co{}
	variable.GormDb.Model(c).Select("SUM(data_count) as count").Where("status = ? and data_count>0", status).Scan(&scan)
	count = scan.Count
	return
}

func (c *CnfStrategyModel) FindOne(where any) {
	variable.GormDb.Where(where).First(&c)
}

func (c *CnfStrategyModel) Count(where any, typ int8) (count int64) {
	variable.GormDb.Model(c).Where(where).Where("algo_type = ?", typ).Count(&count)
	return
}

type StrategyList struct {
	Id            int64  `json:"id"`
	AlgoId        int64  `json:"algo_id"`
	Table         string `json:"table"`
	Columns       string `json:"columns"`
	Type          string `json:"type"`
	AlgorithmName string `json:"algorithm_name" gorm:"-"`
	Status        int64  `json:"status"`
	M             int64  `json:"m"`
	N             int64  `json:"n"`
	ReplaceChar   string `json:"replace_char"`
	SpecialChar   string `json:"special_char"`
	AlgoType      int8   `json:"algo_type"`
}

func (c *CnfStrategyModel) ALL(where any) (data []*StrategyList) {
	variable.GormDb.Model(c).Where(where).Find(&data)
	return
}
func (c *CnfStrategyModel) GetList(page, size, dataSourceId, status int, search string, algoType int) (data []*StrategyList, count int64) {
	sel := variable.GormDb.Model(c)
	if dataSourceId > 0 {
		sel.Where("data_source_id = ?", dataSourceId)
	}
	if status > 0 {
		sel.Where("status = ?", status)
	}
	if algoType > 0 {
		sel.Where("algo_type = ?", algoType)
	}
	if search != "" {
		sel.Where("(columns like ? or "+quoteDBIdentifier(sel, "table")+" like ?)",
			"%"+search+"%", "%"+search+"%")
	}
	sel.Count(&count)
	sel.Limit(size).Offset((page - 1) * size).Order("id desc").Find(&data)
	if len(data) == 0 {
		return
	}
	algoIds := make([]int64, len(data))
	for k, v := range data {
		algoIds[k] = v.AlgoId
	}
	type AlgoName struct {
		Id   int64
		Name string
	}
	algoName := make([]AlgoName, 0)
	variable.GormDb.Model(&CnfAlgoModel{}).Where("id in ?", algoIds).Select("name", "id").Find(&algoName)
	var algoNameMap = make(map[int64]AlgoName, len(algoName))
	for _, name := range algoName {
		algoNameMap[name.Id] = name
	}
	for _, datum := range data {
		datum.AlgorithmName = algoNameMap[datum.AlgoId].Name
	}
	return
}

func (c *CnfStrategyModel) Add(data []*CnfStrategyModel) (err error) {
	err = variable.GormDb.Model(c).Create(&data).Error
	return
}

func (c *CnfStrategyModel) Del(id int64) (err error) {
	err = variable.GormDb.Model(c).Where("id = ?", id).Delete(&c).Error
	return
}

func (c *CnfStrategyModel) Edit(id int64, data any) (err error) {
	err = variable.GormDb.Model(c).Where("id = ?", id).UpdateColumns(data).Error
	return
}
