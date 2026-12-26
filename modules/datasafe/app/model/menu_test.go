package model

import "testing"

func TestSortRabcMenusUsesOrderThenID(t *testing.T) {
	menus := []*RabcMenu{
		{ID: 45, Name: "SQL执行记录", Order: 7},
		{ID: 42, Name: "删除备份", Order: 24},
		{ID: 38, Name: "数据备份", Order: 6},
		{ID: 43, Name: "运行设置", Order: 8},
		{ID: 39, Name: "定时备份设置", Order: 24},
	}
	sortRabcMenus(menus)
	want := []int64{38, 45, 43, 39, 42}
	for index, id := range want {
		if menus[index].ID != id {
			t.Fatalf("sorted menu[%d] = %d, want %d", index, menus[index].ID, id)
		}
	}
}
