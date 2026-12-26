package model

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"data-safe/app/global/variable"

	"github.com/glebarez/sqlite"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestTaskErrorNormalizationGroupsEquivalentErrors(t *testing.T) {
	first := BuildTaskErrorAggregate(
		"加密写入失败",
		"加密更新 users（user_real_name）",
		"UPDATE `users` SET `user_real_name` = ? WHERE `user_id` = ?",
		&mysqlDriver.MySQLError{
			Number:  1406,
			Message: "Data truncation: Data too long for column 'user_real_name' at row 1",
		},
		1,
	)
	second := BuildTaskErrorAggregate(
		"加密写入失败",
		"加密更新 users（user_real_name）",
		"UPDATE `users` SET `user_real_name` = ? WHERE `user_id` = ?",
		errors.New("Error 1406 (22001): Data truncation: Data too long for column 'user_real_name' at row 17"),
		1,
	)
	if first.ErrorKey != second.ErrorKey {
		t.Fatalf("equivalent errors produced different keys: %s != %s", first.ErrorKey, second.ErrorKey)
	}
	if first.ErrorCode != 1406 || second.ErrorCode != 1406 {
		t.Fatalf("error codes = %d/%d, want 1406", first.ErrorCode, second.ErrorCode)
	}
	if !strings.Contains(second.ErrorMessage, "at row N") {
		t.Fatalf("row number was not normalized: %q", second.ErrorMessage)
	}
}

func TestTaskErrorNormalizationRemovesSensitiveValues(t *testing.T) {
	cause := errors.New("Duplicate entry 'student001' for key 'uniq_email'")
	aggregate := BuildTaskErrorAggregate("加密写入失败", "更新 users", "", cause, 1)
	if strings.Contains(aggregate.ErrorMessage, "student001") {
		t.Fatalf("sensitive value leaked into error message: %q", aggregate.ErrorMessage)
	}
	if !strings.Contains(aggregate.ErrorMessage, "'***'") {
		t.Fatalf("duplicate value was not redacted: %q", aggregate.ErrorMessage)
	}

	connection := BuildTaskErrorAggregate(
		"数据源连接",
		"连接源数据库",
		"",
		fmt.Errorf("failed to initialize database, got error Error 1049 (42000): Unknown database 'srun4k'"),
		1,
	)
	if connection.ErrorCode != 1049 || connection.ErrorMessage != "Unknown database 'srun4k'" {
		t.Fatalf("unexpected connection aggregate: %#v", connection)
	}
}

func TestSaveTaskErrorAggregateCombinesOccurrences(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:task_error_test?mode=memory&cache=shared"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&CnfTaskErrorLogModel{}); err != nil {
		t.Fatal(err)
	}
	previous := variable.GormDb
	variable.GormDb = db
	t.Cleanup(func() {
		variable.GormDb = previous
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	aggregate := BuildTaskErrorAggregate(
		"加密写入失败",
		"加密更新 users（user_real_name）",
		"UPDATE `users` SET `user_real_name` = ? WHERE `user_id` = ?",
		&mysqlDriver.MySQLError{
			Number:  1406,
			Message: "Data too long for column 'user_real_name' at row 1",
		},
		100,
	)
	if err := SaveTaskErrorAggregate("task-001", aggregate); err != nil {
		t.Fatal(err)
	}
	aggregate.Occurrences = 25
	if err := SaveTaskErrorAggregate("task-001", aggregate); err != nil {
		t.Fatal(err)
	}

	var logs []CnfTaskErrorLogModel
	if err := db.Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("log rows = %d, want 1", len(logs))
	}
	if logs[0].Occurrences != 125 {
		t.Fatalf("occurrences = %d, want 125", logs[0].Occurrences)
	}
}

func TestRecoverInterruptedTasksRecordsOneError(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:task_recover_test?mode=memory&cache=shared"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&CnfTaskModel{}, &CnfTaskErrorLogModel{}); err != nil {
		t.Fatal(err)
	}
	previous := variable.GormDb
	variable.GormDb = db
	t.Cleanup(func() {
		variable.GormDb = previous
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	task := CnfTaskModel{TaskId: "interrupted-task", Type: 1, Status: TaskStatusRunning}
	if err := db.Create(&task).Error; err != nil {
		t.Fatal(err)
	}
	RecoverInterruptedTasks()

	var stored CnfTaskModel
	if err := db.First(&stored, task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != TaskStatusError || stored.Prop != "1.00" {
		t.Fatalf("recovered task status/prop = %d/%q", stored.Status, stored.Prop)
	}
	logs := ListTaskErrors(task.TaskId)
	if len(logs) != 1 || logs[0].Category != "任务中断" {
		t.Fatalf("unexpected recovered task errors: %#v", logs)
	}
}
