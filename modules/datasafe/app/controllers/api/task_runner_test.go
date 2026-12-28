package api

import (
	"context"
	"data-safe/app/model"
	"data-safe/app/taskrunner"
	"errors"
	"path/filepath"
	"testing"
)

func TestUnifiedBatchTaskLifecycle(t *testing.T) {
	db := openReportControllerTestDB(t)
	taskrunner.Register(func(_ context.Context, spec taskrunner.Spec, progress func(taskrunner.Progress)) (int64, error) {
		if spec.TaskID != "task-encrypt" || spec.Type != 1 {
			t.Fatalf("unexpected spec: %+v", spec)
		}
		progress(taskrunner.Progress{Phase: "encrypting", Completed: 1, Total: 2})
		progress(taskrunner.Progress{Phase: "encrypting", Completed: 2, Total: 2})
		return 42, nil
	})
	defer taskrunner.Register(nil)
	task := model.CnfTaskModel{TaskId: "task-encrypt", Type: 1, Status: model.TaskStatusRunning}
	if err := db.Create(&task).Error; err != nil {
		t.Fatal(err)
	}
	if err := model.RecordTaskError(task.TaskId, "old", "old", "", errors.New("previous failure")); err != nil {
		t.Fatal(err)
	}
	runUnifiedBatchTask(task, taskrunner.Spec{ID: task.ID, TaskID: task.TaskId, Type: 1})
	var stored model.CnfTaskModel
	if err := db.First(&stored, task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != model.TaskStatusSuccess || stored.DataCount != 42 || stored.Prop != "100.00" {
		t.Fatalf("completed task: %+v", stored)
	}
	if errors := model.ListTaskErrors(task.TaskId); len(errors) != 0 {
		t.Fatalf("previous task errors were not cleared: %+v", errors)
	}

	reload := filepath.Join(t.TempDir(), "reload-proxy")
	t.Setenv("SRUN_PROXY_RELOAD_MODE", "container")
	t.Setenv("SRUN_PROXY_RELOAD_FILE", reload)
	strategy := model.CnfStrategyModel{Table: "users", Columns: "phone", Status: 1, AlgoType: 1}
	if err := db.Create(&strategy).Error; err != nil {
		t.Fatal(err)
	}
	taskrunner.Register(func(_ context.Context, spec taskrunner.Spec, _ func(taskrunner.Progress)) (int64, error) {
		if spec.Type != 2 || spec.StrategyIDs != "1" {
			t.Fatalf("unexpected decrypt spec: %+v", spec)
		}
		return 7, nil
	})
	task.Type = 2
	task.TaskId = "task-decrypt"
	task.Status = model.TaskStatusRunning
	if err := db.Save(&task).Error; err != nil {
		t.Fatal(err)
	}
	runUnifiedBatchTask(task, taskrunner.Spec{ID: task.ID, TaskID: task.TaskId, Type: 2, StrategyIDs: "1"})
	if err := db.First(&stored, task.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&strategy, strategy.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != model.TaskStatusSuccess || stored.DataCount != 7 || strategy.Status != 0 {
		t.Fatalf("decrypt task=%+v strategy=%+v", stored, strategy)
	}
}
