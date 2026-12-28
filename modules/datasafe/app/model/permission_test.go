package model

import (
	"testing"

	"data-safe/app/global/variable"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSuperAdminPermissionTreeContainsAllMenus(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&RabcMenu{}, &RabcPermission{}); err != nil {
		t.Fatal(err)
	}
	menus := []RabcMenu{
		{ID: 48, Name: "证书与 TLS", Parent: 0, Url: "/admin/tls", Method: "GET", IsMenu: 1},
		{ID: 52, Name: "下载证书", Parent: 48, Url: "/admin/tls/certificates/detail", Method: "GET"},
	}
	if err := db.Create(&menus).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&RabcPermission{RoleId: 1, MenuIds: "48"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&RabcPermission{RoleId: 2, MenuIds: "48"}).Error; err != nil {
		t.Fatal(err)
	}
	previous := variable.GormDb
	variable.GormDb = db
	t.Cleanup(func() { variable.GormDb = previous })

	super := new(RabcPermission).Get(SuperAdminRoleID, true)
	if super == nil || !permissionTreeContainsEnabled(super.Menu, 52) {
		t.Fatalf("super administrator permission tree missing menu 52: %+v", super)
	}
	ordinary := new(RabcPermission).Get(2, true)
	if ordinary == nil || permissionTreeContainsEnabled(ordinary.Menu, 52) {
		t.Fatalf("ordinary administrator unexpectedly received menu 52: %+v", ordinary)
	}
}

func permissionTreeContainsEnabled(menus []*RabcMenu, id int64) bool {
	for _, menu := range menus {
		if menu.ID == id {
			return menu.Exist
		}
		if permissionTreeContainsEnabled(menu.Children, id) {
			return true
		}
	}
	return false
}
