package model

import (
	"data-safe/app/global/variable"
	"sort"
	"time"
)

// SsCountTime 基于时间维度的统计表
type SsCountTimeModel struct {
	ID        int64  `json:"id" gorm:"id"`                 // ID
	Key       string `json:"key" gorm:"key"`               // 统计key
	Value     int64  `json:"value" gorm:"value"`           // 统计值
	CreatedAt int64  `json:"created_at" gorm:"created_at"` // 创建时间
}

// TableName 表名称
func (*SsCountTimeModel) TableName() string {
	return "ss_count_time"
}

type Protect struct {
	Value     int64  `json:"value"`
	CreatedAt string `json:"created_at"`
}

func (s *SsCountTimeModel) GetCount(key string) ([]SsCountTimeModel, []SsCountTimeModel) {
	r := make([]SsCountTimeModel, 0)
	//r1 := make([]SsCountTimeModel, 0)
	variable.GormDb.Model(s).Where(map[string]any{"key": key}).Order("created_at DESC").Limit(15).Find(&r)
	/*sort.Slice(r, func(i, j int) bool {
		return r[i].CreatedAt < r[j].CreatedAt
	})*/
	sort.Slice(r, func(i, j int) bool {
		return r[i].CreatedAt < r[j].CreatedAt
	})
	now := time.Now()
	// 获取今天零点时间
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)

	// 将时间转换为时间戳
	timestamp := startOfDay.Unix()
	//	return r
	var rMap = make(map[int64]SsCountTimeModel)
	data := make([]SsCountTimeModel, 0)
	for _, v := range r {
		rMap[v.CreatedAt] = v
	}
	for i := 0; i < 15; i++ {
		if vue, ok := rMap[timestamp]; ok {
			data = append(data, SsCountTimeModel{
				ID:        vue.ID,
				CreatedAt: vue.CreatedAt,
				Value:     vue.Value,
				Key:       vue.Key,
			})
		} else {
			data = append(data, SsCountTimeModel{
				ID:        0,
				CreatedAt: timestamp,
				Value:     0,
				Key:       key,
			})
		}
		timestamp -= 86400
	}
	sort.Slice(data, func(i, j int) bool {
		return data[i].CreatedAt < data[j].CreatedAt
	})
	return r, data
}
