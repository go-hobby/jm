package api

import (
	"data-safe/app/model"
	"testing"
)

func TestSQLAuditListFiltersAndPaginates(t *testing.T) {
	db := openReportControllerTestDB(t)
	if err := db.AutoMigrate(&model.SQLAuditRecord{}); err != nil {
		t.Fatal(err)
	}
	rows := []model.SQLAuditRecord{
		{Username: "app", ClientIP: "127.0.0.1", DatabaseName: "test", Command: "COM_QUERY", OriginalSQL: "SELECT 1", ExecutedSQL: "SELECT 1", Success: true, DurationUS: 120},
		{Username: "app", ClientIP: "127.0.0.1", DatabaseName: "test", Command: "COM_QUERY", OriginalSQL: "SELECT 2", ExecutedSQL: "SELECT 2", Success: false, ErrorMessage: "denied", DurationUS: 340},
		{Username: "report", ClientIP: "10.0.0.2", DatabaseName: "test", Command: "COM_STMT_EXECUTE", OriginalSQL: "UPDATE users SET email=?", ExecutedSQL: "UPDATE users SET email='***'", Success: true, DurationUS: 500, AffectedRows: 1},
	}
	for _, row := range rows {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	list, total, err := model.SQLAuditRecord{}.List(1, 2, "", "")
	if err != nil || total != 3 || len(list) != 2 {
		t.Fatalf("page list=%d total=%d err=%v", len(list), total, err)
	}
	if list[0].ID < list[1].ID {
		t.Fatal("SQL audit list is not newest first")
	}
	list, total, err = model.SQLAuditRecord{}.List(1, 20, "failed", "")
	if err != nil || total != 1 || len(list) != 1 || list[0].ErrorMessage != "denied" {
		t.Fatalf("failed filter list=%+v total=%d err=%v", list, total, err)
	}
	list, total, err = model.SQLAuditRecord{}.List(1, 20, "", "UPDATE users")
	if err != nil || total != 1 || len(list) != 1 || list[0].Command != "COM_STMT_EXECUTE" {
		t.Fatalf("search filter list=%+v total=%d err=%v", list, total, err)
	}
}
