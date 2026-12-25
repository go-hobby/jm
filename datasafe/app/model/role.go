package model

import (
	"data-safe/app/global/variable"
	"fmt"
	"gorm.io/gorm"
)

type RabcRole struct {
	ID          int64  `json:"id" gorm:"id"`                   // 主键ID
	Name        string `json:"name" gorm:"name"`               // 角色名称
	CreatedAt   int64  `json:"-" gorm:"created_at"`            // 创建时间
	Description string `json:"description" gorm:"description"` // 描述
	//	Permission  *Permission `json:"permission" gorm:"-"`
	Menu []*RabcMenu `json:"menu"  gorm:"-"` //
}

type Role struct {
	ID          int64  `json:"id" gorm:"id"`                   // 主键ID
	Name        string `json:"name" gorm:"name"`               // 角色名称
	CreatedAt   int64  `json:"created_at" gorm:"created_at"`   // 创建时间
	Description string `json:"description" gorm:"description"` // 描述
}

// TableName 表名称
func (*RabcRole) TableName() string {
	return "rabc_role"
}

func (c *RabcRole) All(where any) (data []*RabcRole) {
	variable.GormDb.Where(where).Find(&data)
	permission := new(RabcPermission).All()
	permissionMap := make(map[int64]Permission)
	for _, p := range permission {
		permissionMap[p.RoleId] = p
	}
	for _, datum := range data {
		if v, ok := permissionMap[datum.ID]; ok {
			datum.Menu = v.Menu
		}
	}
	return
}
func (c *RabcRole) GetOne(where any, args ...any) (data RabcRole) {
	variable.GormDb.Where(where, args...).First(&data)
	return
}
func (c *RabcRole) Select() (data []*RabcRole) {
	variable.GormDb.Find(&data)
	return
}

func (c *RabcRole) List(page, size int, search string) (data []*Role, count int64) {
	f := variable.GormDb.Model(c)
	if search != "" {
		f.Where("name like ?", "%"+search+"%")
	}
	f.Count(&count)
	f.Limit(size).Offset((page - 1) * size).Order("`id` desc").Find(&data)
	return
}
func (c *RabcRole) Details(id int64) (data RabcRole) {
	variable.GormDb.Where("id = ?", id).First(&data)
	permission := new(RabcPermission).Get(id, true)
	if permission != nil {
		data.Menu = permission.Menu
	}
	//data.Permission = permission
	return
}

func (c *RabcRole) Add(name, menuIds, description string) (err error) {
	err = variable.GormDb.Transaction(func(tx *gorm.DB) error {
		c.Name = name
		c.Description = description
		if err := tx.Create(&c).Error; err != nil {
			return err
		}
		if err := tx.Create(&RabcPermission{RoleId: c.ID, MenuIds: menuIds}).Error; err != nil {
			return err
		}
		return nil
	})
	if err == nil {
		r := RabcPermission{}
		if err == nil {
			Cache := r.Cache()
			for _, datum := range Cache {
				variable.Cache.Set(fmt.Sprintf(variable.RoleCacheKey+"%v", datum.RoleId), datum.Menu)
			}
		}
	}
	return nil
}

func (c *RabcRole) Del(id int64) (err error) {
	err = variable.GormDb.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&c).Where("id = ?", id).Delete(&c).Error; err != nil {
			return err
		}
		if err := tx.Model(&RabcPermission{}).Where("role_id = ?", id).Delete(&RabcPermission{}).Error; err != nil {
			return err
		}
		return nil
	})
	if err == nil {
		r := RabcPermission{}
		if err == nil {
			Cache := r.Cache()
			for _, datum := range Cache {
				variable.Cache.Set(fmt.Sprintf(variable.RoleCacheKey+"%v", datum.RoleId), datum.Menu)
			}
		}
	}
	return
}

func (c *RabcRole) Edit(Id int64, name, menuIds, description string) (err error) {
	err = variable.GormDb.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&c).Where("id = ? ", Id).UpdateColumns(map[string]any{"name": name, "description": description}).Error; err != nil {
			return err
		}
		if err := tx.Model(&RabcPermission{}).Where("role_id = ?", Id).UpdateColumns(map[string]any{"menu_ids": menuIds}).Error; err != nil {
			return err
		}
		return nil
	})
	if err == nil {
		r := RabcPermission{}
		if err == nil {
			Cache := r.Cache()
			for _, datum := range Cache {
				variable.Cache.Set(fmt.Sprintf(variable.RoleCacheKey+"%v", datum.RoleId), datum.Menu)
			}
		}
	}
	return
}
