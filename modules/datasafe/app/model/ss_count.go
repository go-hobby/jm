package model

import "data-safe/app/global/variable"

const PROTECT_KEY = "PROTECT" // 数据保护key
// SsCount key-value型统计表
type SsCountModel struct {
	Key       string `json:"key" gorm:"key"`               // 统计key
	Value     int64  `json:"value" gorm:"value"`           // 统计值
	CreatedAt int64  `json:"created_at" gorm:"created_at"` // 创建时间
	UpdatedAt int64  `json:"updated_at" gorm:"updated_at"` // 更新时间
}

// TableName 表名称
func (*SsCountModel) TableName() string {
	return "ss_count"
}

func (s *SsCountModel) GetCount(key string) (count int64) {
	variable.GormDb.Model(s).Where(map[string]any{"key": key}).First(&s)
	count = s.Value
	return

}
