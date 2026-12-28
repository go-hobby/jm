package model

import (
	"data-safe/app/global/variable"
	"strconv"
	"strings"
)

const SuperAdminRoleID int64 = 1

func IsSuperAdminRole(roleID int64) bool {
	return roleID == SuperAdminRoleID
}

type RabcPermission struct {
	ID          int64  `json:"id" gorm:"id"`                   // 主键ID
	RoleId      int64  `json:"role_id" gorm:"role_id"`         // 角色ID
	MenuIds     string `json:"menu_ids" gorm:"menu_ids"`       // menu IDs
	CreatedAt   int64  `json:"created_at" gorm:"created_at"`   // 创建时间
	Description string `json:"description" gorm:"description"` // 描述
}

type Permission struct {
	ID     int64       `json:"id" gorm:"id"`           // 主键ID
	RoleId int64       `json:"role_id" gorm:"role_id"` // 主键ID
	Menu   []*RabcMenu `json:"menu"`
}

// TableName 表名称
func (*RabcPermission) TableName() string {
	return "rabc_permission"
}

func (c *RabcPermission) All() []Permission {
	var data []*RabcPermission
	m := new(RabcMenu)
	menu := m.All("`id`,`name`,`parent`,`path`,`order`,`is_menu`", nil)
	menuMap := make(map[int64]*RabcMenu)
	for _, rabcMenu := range menu {
		menuMap[rabcMenu.ID] = rabcMenu
	}
	variable.GormDb.Find(&data)
	permission := make([]Permission, len(data))
	for i, datum := range data {
		permission[i].ID = datum.ID
		permission[i].RoleId = datum.RoleId
		var rabcMenu = make(map[int64]struct{})
		menuIdArr := strings.Split(datum.MenuIds, ",")
		for _, s := range menuIdArr {
			intValue, _ := strconv.ParseInt(s, 10, 64)
			rabcMenu[intValue] = struct{}{}
		}
		for i2, r := range menuMap {
			var ne RabcMenu
			ne = *r
			if IsSuperAdminRole(datum.RoleId) {
				ne.Exist = true
			} else if _, ok := rabcMenu[i2]; ok {
				ne.Exist = true
			}
			permission[i].Menu = append(permission[i].Menu, &ne)
		}
		sortRabcMenus(permission[i].Menu)

		permission[i].Menu = buildCategoryTree(permission[i].Menu, 0)
	}
	return permission
}

func (c *RabcPermission) Cache() []Permission {
	var data []*RabcPermission
	m := new(RabcMenu)
	menu := m.All("*", nil)
	menuMap := make(map[int64]*RabcMenu)
	for _, rabcMenu := range menu {
		menuMap[rabcMenu.ID] = rabcMenu
	}
	variable.GormDb.Find(&data)
	permission := make([]Permission, len(data))
	for i, datum := range data {
		permission[i].ID = datum.ID
		permission[i].RoleId = datum.RoleId
		menuIdArr := strings.Split(datum.MenuIds, ",")
		for _, s := range menuIdArr {
			intValue, _ := strconv.ParseInt(s, 10, 64)
			if v, ok := menuMap[intValue]; ok {
				permission[i].Menu = append(permission[i].Menu, v)
			}
		}

	}
	return permission
}

func (c *RabcPermission) Get(roleId int64, isChildren bool) *Permission {
	var data *RabcPermission
	m := new(RabcMenu)
	sel := "`id`,`name`,`parent`,`path`,`url`,`order`,`method`,`is_menu`"
	var where any
	if !isChildren {
		where = map[string]any{"parent": 0}
	}
	menu := m.All(sel, where)
	menuMap := make(map[int64]*RabcMenu)
	for _, rabcMenu := range menu {
		menuMap[rabcMenu.ID] = rabcMenu
	}
	variable.GormDb.Where("role_id = ?", roleId).First(&data)
	if data.ID == 0 {
		return nil
	}
	permission := &Permission{}
	permission.ID = data.ID
	permission.RoleId = data.RoleId
	menuIdArr := strings.Split(data.MenuIds, ",")
	var rabcMenu = make(map[int64]struct{})

	for _, s := range menuIdArr {
		intValue, _ := strconv.ParseInt(s, 10, 64)
		rabcMenu[intValue] = struct{}{}
		/*if v, ok := menuMap[intValue]; ok {
			v.Exist = true
			permission.Menu = append(permission.Menu, v)
		}*/
	}
	for i2, r := range menuMap {
		var ne RabcMenu
		ne = *r
		if IsSuperAdminRole(roleId) {
			ne.Exist = true
		} else if _, ok := rabcMenu[i2]; ok {
			ne.Exist = true
		}
		permission.Menu = append(permission.Menu, &ne)
	}
	sortRabcMenus(permission.Menu)
	if isChildren {
		permission.Menu = buildCategoryTree(permission.Menu, 0)
	}
	return permission
}

func (c *RabcPermission) Add(data RabcPermission) (err error) {
	return
}

func (c *RabcPermission) Del(id int64) (err error) {
	return
}

func (c *RabcPermission) Edit(id int64, update any) (err error) {
	return
}
