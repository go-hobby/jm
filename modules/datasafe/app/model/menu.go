package model

import (
	"data-safe/app/global/variable"
	"sort"
)

type RabcMenu struct {
	ID        int64       `json:"id" gorm:"id"`     // 主键ID
	Name      string      `json:"name" gorm:"name"` // 菜单名称
	Parent    int64       `json:"-" gorm:"parent"`  // 父级菜单ID
	Path      string      `json:"path" gorm:"path"` // 菜单地址
	Url       string      `json:"url" gorm:"url"`
	Method    string      `json:"method" gorm:"method"`
	Order     int64       `json:"order" gorm:"order"` // 菜单排序
	IsMenu    int8        `json:"is_menu" gorm:"is_menu"`
	CreatedAt int64       `json:"-" gorm:"created_at"` // 创建时间
	Icon      string      `json:"-" gorm:"icon"`       // 菜单前面的icon代码
	Exist     bool        `json:"exist" gorm:"-"`
	Children  []*RabcMenu `json:"children" gorm:"-"`
}

type Menu struct {
	ID       int64   `json:"id" gorm:"id"`     // 主键ID
	Name     string  `json:"name" gorm:"name"` // 菜单名称
	Parent   int64   `json:"-" gorm:"parent"`  // 父级菜单ID
	Path     string  `json:"path" gorm:"path"` // 菜单地址
	Url      string  `json:"url" gorm:"url"`
	Method   string  `json:"method" gorm:"method"`
	Order    int64   `json:"order" gorm:"order"` // 菜单排序
	CreateAt int64   `json:"-" gorm:"create_at"` // 创建时间
	Icon     string  `json:"-" gorm:"icon"`      // 菜单前面的icon代码
	Exist    bool    `json:"exist" gorm:"-"`
	Children []*Menu `json:"children" gorm:"-"`
}

type Children struct {
}

func buildCategoryTree(categories []*RabcMenu, parentID int64) []*RabcMenu {
	var result []*RabcMenu
	for _, category := range categories {
		if category.Parent == parentID {
			category.Children = buildCategoryTree(categories, category.ID)
			result = append(result, category)
		}
	}
	return result
}

// TableName 表名称
func (*RabcMenu) TableName() string {
	return "rabc_menu"
}

func (c *RabcMenu) All(sel string, where any) (data []*RabcMenu) {
	variable.GormDb.Select(normalizeSelectColumns(sel)).Where(where).Find(&data)
	return
}

func (c *RabcMenu) Get(sel string, where any) (data []*RabcMenu) {
	db := variable.GormDb
	db.Select(normalizeSelectColumns(sel)).Where(where).
		Order("parent asc").
		Order(quoteDBIdentifier(db, "order") + " asc").
		Order("id asc").
		Find(&data)
	sortRabcMenus(data)
	data = buildCategoryTree(data, 0)
	return
}

func sortRabcMenus(data []*RabcMenu) {
	sort.SliceStable(data, func(i, j int) bool {
		if data[i].Order != data[j].Order {
			return data[i].Order < data[j].Order
		}
		return data[i].ID < data[j].ID
	})
}

func (c *RabcMenu) Add(data RabcMenu) (err error) {
	return
}

func (c *RabcMenu) Del(id int64) (err error) {
	return
}

func (c *RabcMenu) Edit(id int64, update any) (err error) {
	return
}
