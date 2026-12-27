package api

import (
	"data-safe/app/model"
	"testing"
)

func TestSQLAuditListFiltersAndPaginates(t *testing.T) {
	db := openReportControllerTestDB(t)
	if err := db.AutoMigrate(&model.SQLAuditRecord{}, &model.SQLAuditContentRecord{}); err != nil {
		t.Fatal(err)
	}
	rows := []model.SQLAuditRecord{
		{Username: "app", ClientIP: "127.0.0.1", DatabaseName: "test", Command: "COM_QUERY", Operation: "QUERY", OriginalSQL: "SELECT 1", ExecutedSQL: "SELECT 1", Success: true, DurationUS: 120},
		{Username: "app", ClientIP: "127.0.0.1", DatabaseName: "test", Command: "COM_QUERY", Operation: "QUERY", OriginalSQL: "SELECT 2", ExecutedSQL: "SELECT 2", Success: false, ErrorMessage: "denied", DurationUS: 340},
		{Username: "report", ClientIP: "10.0.0.2", DatabaseName: "test", Command: "COM_STMT_EXECUTE", Operation: "UPDATE", OriginalSQL: "UPDATE users SET email=?", ExecutedSQL: "UPDATE users SET email='***'", Success: true, DurationUS: 500, AffectedRows: 1},
		{Username: "report", ClientIP: "127.0.0.1", CallerPID: 4321, ProcessName: "billing", ProcessExe: "/opt/billing/server", DatabaseName: "test", Command: "COM_QUERY", Operation: "CONTROL", Technical: true, OriginalSQL: "START TRANSACTION", ExecutedSQL: "START TRANSACTION", Success: true, TransactionID: "tx-demo", TransactionSeq: 1},
		{Username: "report", ClientIP: "127.0.0.1", CallerPID: 4321, ProcessName: "billing", ProcessExe: "/opt/billing/server", DatabaseName: "test", Command: "COM_QUERY", Operation: "CONTROL", Technical: true, OriginalSQL: "ROLLBACK", ExecutedSQL: "ROLLBACK", Success: true, TransactionID: "tx-demo", TransactionSeq: 2},
	}
	for _, row := range rows {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&model.SQLAuditContentRecord{
			AuditID: row.ID, OriginalSQL: row.OriginalSQL, ExecutedSQL: row.ExecutedSQL,
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	list, total, err := model.SQLAuditRecord{}.List(1, 2, "", "", "", true)
	if err != nil || total != 5 || len(list) != 2 {
		t.Fatalf("page list=%d total=%d err=%v", len(list), total, err)
	}
	if list[0].ID < list[1].ID {
		t.Fatal("SQL audit list is not newest first")
	}
	list, total, err = model.SQLAuditRecord{}.List(1, 20, "failed", "", "", true)
	if err != nil || total != 1 || len(list) != 1 || list[0].ErrorMessage != "denied" {
		t.Fatalf("failed filter list=%+v total=%d err=%v", list, total, err)
	}
	list, total, err = model.SQLAuditRecord{}.List(1, 20, "", "UPDATE users", "", true)
	if err != nil || total != 1 || len(list) != 1 || list[0].Command != "COM_STMT_EXECUTE" {
		t.Fatalf("search filter list=%+v total=%d err=%v", list, total, err)
	}
	list, total, err = model.SQLAuditRecord{}.List(1, 20, "", "billing", "", true)
	if err != nil || total != 2 || len(list) != 2 {
		t.Fatalf("process search list=%+v total=%d err=%v", list, total, err)
	}
	if list[0].CallerPID != 4321 || list[0].ProcessName != "billing" {
		t.Fatalf("process attribution was not scanned: %+v", list[0])
	}
	list, total, err = model.SQLAuditRecord{}.List(1, 20, "", "", "", false)
	if err != nil || total != 3 {
		t.Fatalf("default business-only list=%+v total=%d err=%v", list, total, err)
	}
	list, total, err = model.SQLAuditRecord{}.List(1, 20, "", "billing", "", false)
	if err != nil || total != 0 || len(list) != 0 {
		t.Fatalf("business-only technical search list=%+v total=%d err=%v", list, total, err)
	}
	list, total, err = model.SQLAuditRecord{}.List(1, 20, "", "", "UPDATE", true)
	if err != nil || total != 1 || len(list) != 1 || list[0].Operation != "UPDATE" {
		t.Fatalf("operation filter list=%+v total=%d err=%v", list, total, err)
	}
	batch, err := model.SQLAuditRecord{}.ListTransaction("tx-demo", 100)
	if err != nil || len(batch) != 2 || batch[0].TransactionSeq != 1 || batch[1].OriginalSQL != "ROLLBACK" {
		t.Fatalf("transaction batch=%+v err=%v", batch, err)
	}
}
