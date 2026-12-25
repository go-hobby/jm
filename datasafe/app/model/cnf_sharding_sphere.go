package model

import (
	"data-safe/app/global/variable"
	"encoding/json"
	"strings"
)

// CnfShardingSphere ShardingSphere账密配置表
type CnfShardingSphereModel struct {
	ID                int64   `json:"id" gorm:"id"`                         // ID
	Username          string  `json:"username" gorm:"username"`             // 账号
	Password          string  `json:"password" gorm:"password"`             // 密码
	CreatedAt         int64   `json:"created_at" gorm:"created_at"`         // 创建时间
	UpdatedAt         int64   `json:"updated_at" gorm:"updated_at"`         // 更新时间
	Name              string  `json:"name" gorm:"name"`                     // 应用名称
	DataSourceId      int64   `json:"data_source_id" gorm:"data_source_id"` // 对应cnf_data_source表ID
	DataSourceIdsJSON string  `json:"-" gorm:"column:data_source_ids"`      // 多个数据源ID的JSON数组
	DataSourceIds     []int64 `json:"data_source_ids" gorm:"-"`             // 请求和响应中的多个数据源ID
	WhiteList         string  `json:"white_list" gorm:"white_list"`
	BlackList         string  `json:"black_list" gorm:"black_list"`
}

// TableName 表名称
func (*CnfShardingSphereModel) TableName() string {
	return "cnf_sharding_sphere"
}

type ShardingSphereList struct {
	ID                int64    `json:"id" gorm:"id"`                         // ID
	Username          string   `json:"username" gorm:"username"`             // 账号
	Password          string   `json:"password" gorm:"password"`             // 密码
	CreatedAt         int64    `json:"created_at" gorm:"created_at"`         // 创建时间
	UpdatedAt         int64    `json:"updated_at" gorm:"updated_at"`         // 更新时间
	Name              string   `json:"name" gorm:"name"`                     // 应用名称
	DataSourceId      int64    `json:"data_source_id" gorm:"data_source_id"` // 对应cnf_data_source表ID
	DataSourceIdsJSON string   `json:"-" gorm:"column:data_source_ids"`      // 多个数据源ID的JSON数组
	DataSourceIds     []int64  `json:"data_source_ids" gorm:"-"`             // 多个数据源ID
	WhiteList         string   `json:"white_list" gorm:"white_list"`
	BlackList         string   `json:"black_list" gorm:"black_list"`
	DataSourceName    string   `json:"data_source_name" gorm:"-"`
	DataSourceNames   []string `json:"data_source_names" gorm:"-"`
	DataSourceExist   bool     `json:"data_source_exist" gorm:"-"`
}

func (c *CnfShardingSphereModel) All() (data []*ShardingSphereList) {
	variable.GormDb.Model(c).Find(&data)
	for _, datum := range data {
		datum.DataSourceIds = decodeShardingSphereDataSourceIds(datum.DataSourceIdsJSON, datum.DataSourceId)
		if len(datum.DataSourceIds) > 0 {
			datum.DataSourceId = datum.DataSourceIds[0]
		}
	}
	return
}

func (c *CnfShardingSphereModel) GetList(page, size int, search string) (data []*ShardingSphereList, count int64) {
	sel := variable.GormDb.Model(c)
	if search != "" {
		sel.Where("(username like ?  or  `name` like ?)", "%"+search+"%", "%"+search+"%")
	}
	sel.Count(&count)
	sel.Limit(size).Offset((page - 1) * size).Order("id desc").Find(&data)
	if len(data) == 0 {
		return
	}
	dataSourceIds := make([]int64, 0, len(data)*2)
	for k, v := range data {
		v.Password = ""
		v.DataSourceIds = decodeShardingSphereDataSourceIds(v.DataSourceIdsJSON, v.DataSourceId)
		if len(v.DataSourceIds) > 0 {
			v.DataSourceId = v.DataSourceIds[0]
		}
		dataSourceIds = append(dataSourceIds, v.DataSourceIds...)
		data[k] = v
	}
	type Name struct {
		Id   int64
		Name string
	}
	name := make([]Name, 0, len(dataSourceIds))
	variable.GormDb.Model(&CnfDataSourceModel{}).Where("id in ?", dataSourceIds).Select("name", "id").Find(&name)
	dataSourceNameMap := make(map[int64]string, len(name))
	for _, v := range name {
		dataSourceNameMap[v.Id] = v.Name
	}
	for _, datum := range data {
		datum.DataSourceNames = make([]string, 0, len(datum.DataSourceIds))
		datum.DataSourceExist = len(datum.DataSourceIds) > 0
		for _, dataSourceId := range datum.DataSourceIds {
			if name, ok := dataSourceNameMap[dataSourceId]; ok {
				datum.DataSourceNames = append(datum.DataSourceNames, name)
			} else {
				datum.DataSourceExist = false
			}
		}
		datum.DataSourceName = strings.Join(datum.DataSourceNames, "、")
	}
	return
}

func (c *CnfShardingSphereModel) ResolveDataSourceIds() []int64 {
	if len(c.DataSourceIds) > 0 {
		return normalizeShardingSphereDataSourceIds(c.DataSourceIds)
	}
	return decodeShardingSphereDataSourceIds(c.DataSourceIdsJSON, c.DataSourceId)
}

func (c *CnfShardingSphereModel) SetDataSourceIds(dataSourceIds []int64) error {
	normalized := normalizeShardingSphereDataSourceIds(dataSourceIds)
	c.DataSourceIds = normalized
	if len(normalized) > 0 {
		c.DataSourceId = normalized[0]
	} else {
		c.DataSourceId = 0
	}
	data, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	c.DataSourceIdsJSON = string(data)
	return nil
}

func decodeShardingSphereDataSourceIds(raw string, legacyDataSourceId int64) []int64 {
	result := make([]int64, 0)
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			result = result[:0]
		}
	}
	if len(result) == 0 && legacyDataSourceId > 0 {
		result = append(result, legacyDataSourceId)
	}
	return normalizeShardingSphereDataSourceIds(result)
}

func normalizeShardingSphereDataSourceIds(dataSourceIds []int64) []int64 {
	result := make([]int64, 0, len(dataSourceIds))
	seen := make(map[int64]struct{}, len(dataSourceIds))
	for _, dataSourceId := range dataSourceIds {
		if dataSourceId <= 0 {
			continue
		}
		if _, exists := seen[dataSourceId]; exists {
			continue
		}
		seen[dataSourceId] = struct{}{}
		result = append(result, dataSourceId)
	}
	return result
}

func (c *CnfShardingSphereModel) Add(data CnfShardingSphereModel) (err error) {
	err = variable.GormDb.Model(c).Create(&data).Error
	return
}

func (c *CnfShardingSphereModel) Del(id int64) (err error) {
	err = variable.GormDb.Where("id = ?", id).Delete(&c).Error
	return
}

func (c *CnfShardingSphereModel) Edit(id int64, data any) (err error) {
	err = variable.GormDb.Model(c).Where("id = ?", id).UpdateColumns(data).Error
	return
}

func (c *CnfShardingSphereModel) FindOne(where any, args ...any) {
	variable.GormDb.Where(where, args...).First(&c)
}

// FindForDataSource returns the first proxy application account that can
// access the given data source. Credentials remain server-side and are never
// returned through the management API.
func (c *CnfShardingSphereModel) FindForDataSource(dataSourceID int64) (*CnfShardingSphereModel, error) {
	if dataSourceID <= 0 {
		return nil, nil
	}
	var accounts []CnfShardingSphereModel
	if err := variable.GormDb.Order("id ASC").Find(&accounts).Error; err != nil {
		return nil, err
	}
	for i := range accounts {
		for _, id := range accounts[i].ResolveDataSourceIds() {
			if id == dataSourceID {
				return &accounts[i], nil
			}
		}
	}
	return nil, nil
}
