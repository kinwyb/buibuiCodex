package cron_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/cron"
	"github.com/kinwyb/buibuiCodex/core/db"
)

func TestManagerSaveTaskSchedulesUpdatesAndDisables(t *testing.T) {
	storage, err := db.NewSQLiteStorage(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	defer data.Close()

	manager := cron.NewManager(context.Background(), data.Cron(), nil)
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	defer manager.Stop()
	task := &db.Task{
		Name:      "每日报表",
		Enabled:   true,
		Cron:      "0 0 9 * * *",
		SessionID: "session-1",
		Content:   "生成日报",
	}
	if err := manager.SaveTask(task); err != nil {
		t.Fatalf("save new task: %v", err)
	}
	if task.ID == "" {
		t.Fatal("task ID was not assigned")
	}
	if _, ok := manager.NextRun(task.ID); !ok {
		t.Fatal("enabled task was not scheduled")
	}

	task.Name = "每日经营报表"
	task.Cron = "0 30 8 * * *"
	if err := manager.SaveTask(task); err != nil {
		t.Fatalf("update task: %v", err)
	}
	tasks, err := manager.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	if got := tasks[task.ID].Name; got != "每日经营报表" {
		t.Fatalf("stored name = %q", got)
	}

	task.Enabled = false
	if err := manager.SaveTask(task); err != nil {
		t.Fatalf("disable task: %v", err)
	}
	if _, ok := manager.NextRun(task.ID); ok {
		t.Fatal("disabled task is still scheduled")
	}
	tasks, err = manager.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	if tasks[task.ID].Enabled {
		t.Fatal("disabled state was not persisted")
	}

	if err := manager.DeleteTask(task.ID); err != nil {
		t.Fatalf("delete task: %v", err)
	}
	tasks, err = manager.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tasks[task.ID]; ok {
		t.Fatal("task was not deleted")
	}
}

func TestValidateCronRequiresSixFields(t *testing.T) {
	if err := cron.ValidateCron("0 9 * * *"); err == nil {
		t.Fatal("five-field cron should be rejected")
	}
	if err := cron.ValidateCron("0 0 9 * * *"); err != nil {
		t.Fatalf("six-field cron rejected: %v", err)
	}
}
