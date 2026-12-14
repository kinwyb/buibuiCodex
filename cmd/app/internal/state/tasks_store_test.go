package state

import (
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
)

func TestTaskStoreLoadSelectSaveAndDelete(t *testing.T) {
	store := New()
	if !store.BeginTasksLoad() {
		t.Fatal("begin load rejected")
	}
	store.FinishTasks(api.TasksSnapshot{
		Tasks: []api.Task{
			{ID: "task-a", Name: "A 任务", Enabled: true, Cron: "0 0 9 * * *", SessionID: "session-1", Content: "执行 A", NextRun: time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local)},
			{ID: "task-b", Name: "B 任务", Enabled: false, Cron: "0 0 10 * * *", SessionID: "session-1", Content: "执行 B"},
		},
		Channels: []string{"ws", "wxcom"},
	}, nil)

	page := store.Snapshot().Tasks
	if !page.Loaded || page.Selected != "task-a" || page.Draft.Name != "A 任务" {
		t.Fatalf("unexpected loaded page: %#v", page)
	}
	if len(page.Channels) != 2 || page.Channels[0] != "ws" {
		t.Fatalf("unexpected channels: %#v", page.Channels)
	}

	store.SelectTask("task-b")
	store.UpdateTaskDraft(TaskDraft{
		OriginalID: "task-b",
		Name:       "B 任务（修改）",
		Enabled:    true,
		Cron:       "0 0 10 * * *",
		SessionID:  "session-1",
		Content:    "执行 B",
	})
	if !store.Snapshot().Tasks.Dirty {
		t.Fatal("draft change was not marked dirty")
	}

	if !store.BeginTaskAction() {
		t.Fatal("begin save rejected")
	}
	store.FinishTaskSave(api.Task{
		ID: "task-b", Name: "B 任务（修改）", Enabled: true, Cron: "0 0 10 * * *", SessionID: "session-1", Content: "执行 B",
	})
	page = store.Snapshot().Tasks
	if page.Dirty || page.Selected != "task-b" || page.Tasks[1].Name != "B 任务（修改）" {
		t.Fatalf("unexpected saved page: %#v", page)
	}

	if !store.BeginTaskAction() {
		t.Fatal("begin delete rejected")
	}
	store.FinishTaskDelete("task-b")
	page = store.Snapshot().Tasks
	if len(page.Tasks) != 1 || page.Selected != "task-a" {
		t.Fatalf("unexpected deleted page: %#v", page)
	}
}

func TestTaskStoreNewTaskUsesSessionOption(t *testing.T) {
	store := New()
	store.FinishTasks(api.TasksSnapshot{}, nil)
	store.UpdateTaskSessionFilter("ws", "user-1")
	if !store.BeginTaskSessionSearch() {
		t.Fatal("begin session search rejected")
	}
	store.FinishTaskSessionSearch([]api.TaskSession{{SessionID: "session-1", Channel: "ws", UserID: "user-1"}}, nil)
	store.NewTask()
	draft := store.Snapshot().Tasks.Draft
	if !draft.New || !draft.Enabled || draft.SessionID != "session-1" || draft.Cron == "" {
		t.Fatalf("unexpected new task draft: %#v", draft)
	}
	filter := store.Snapshot().Tasks.SessionFilter
	if filter.Channel != "ws" || filter.UserID != "user-1" || len(filter.Results) != 1 || !filter.Searched {
		t.Fatalf("unexpected session filter: %#v", filter)
	}
}

func TestTaskStoreDiscardNewTaskWithEmptyListClearsDirty(t *testing.T) {
	store := New()
	store.FinishTasks(api.TasksSnapshot{}, nil)
	store.NewTask()
	if !store.Snapshot().Tasks.Dirty {
		t.Fatal("new task should be dirty")
	}

	store.DiscardTaskDraft()
	page := store.Snapshot().Tasks
	if page.Dirty {
		t.Fatal("discard left the page dirty")
	}
	if page.Selected != "" || page.Draft.New || page.Draft.OriginalID != "" {
		t.Fatalf("discard left a draft selected: %#v", page)
	}
}
