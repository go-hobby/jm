package model

import (
	"crypto/rand"
	"data-safe/app/global/variable"
	"math/big"
)

// CnfAlgo 算法表
type CnfAlgoModel struct {
	ID        int64  `json:"id" gorm:"id"`                 // ID
	Name      string `json:"name" gorm:"name"`             // 算法名称
	Value     string `json:"value" gorm:"value"`           // 算法值
	CreatedAt int64  `json:"created_at" gorm:"created_at"` // 创建时间
	UpdatedAt int64  `json:"updated_at" gorm:"updated_at"` // 更新时间
	Type      int8   `json:"type" gorm:"type"`             // 类型 1:加密算法 2:脱敏策略
	Desc      string `json:"desc" gorm:"desc"`             // 描述
	Keys      string `json:"-" gorm:"keys"`                // key
	Default   int    `json:"default"`                      // 默认 1:系统默认 2:非系统
	Achieve   int8   `json:"achieve" gorm:"achieve"`       // 是否支持 1:支持 2:不支持
	IsSupport int8   `json:"is_support" gorm:"is_support"` // 是否支持like 1:支持 2:不支持

}

// TableName 表名称
func (*CnfAlgoModel) TableName() string {
	return "cnf_algo"
}

func (c *CnfAlgoModel) GetList(page, size int, search string, achieve, typ int) (data []*CnfAlgoModel, count int64) {
	f := variable.GormDb.Model(c)
	if search != "" {
		f.Where("name like ?", "%"+search+"%")
	}
	if achieve != 0 {
		f.Where(map[string]any{"achieve": achieve})
	}
	if typ != 0 {
		f.Where(map[string]any{"type": typ})
	}
	f.Count(&count)
	f.Limit(size).Offset((page - 1) * size).
		Order(quoteDBIdentifier(f, "default") + " asc").Find(&data)
	return
}

func (c *CnfAlgoModel) GetListSelect(page, size int, search string, achieve, typ int) (data []*CnfAlgoModel, count int64) {
	f := variable.GormDb.Model(c)
	if search != "" {
		f.Where("name like ?", "%"+search+"%")
	}
	if achieve != 0 {
		f.Where(map[string]any{"achieve": achieve})
	}
	if typ != 0 {
		f.Where(map[string]any{"type": typ})
	}
	f.Where(map[string]any{"achieve": 1})
	f.Count(&count)
	f.Limit(size).Offset((page - 1) * size).
		Order(quoteDBIdentifier(f, "default") + " asc").Find(&data)
	return
}

func (c *CnfAlgoModel) All(where any) (data []*CnfAlgoModel) {
	variable.GormDb.Where(where).Find(&data)
	return
}

func (c *CnfAlgoModel) GetKey() string {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890"
	b := make([]byte, 16)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		if err != nil {
			return ""
		}
		b[i] = letters[n.Int64()]
	}
	return string(b)

}

func (c *CnfAlgoModel) Add(data CnfAlgoModel) error {
	data.Default = 2
	data.Achieve = 2
	data.Keys = c.GetKey()
	return variable.GormDb.Create(&data).Error
}

func (c *CnfAlgoModel) Edit(data CnfAlgoModel) error {
	return variable.GormDb.Model(c).Where("id = ?", data.ID).UpdateColumns(&data).Error
}

func (c *CnfAlgoModel) Del(id int64) error {
	return variable.GormDb.Where("id = ?", id).Where(map[string]any{"default": 2}).Delete(c).Error
}

func (c *CnfAlgoModel) FindOne(where any, args ...any) {
	variable.GormDb.Where(where, args...).First(&c)
}
