package cron

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

// memoryTaskStore 是定时任务测试用的内存存储。
type memoryTaskStore struct {
	mu       sync.Mutex
	tasks    map[string]*db.Task
	failSave bool
}

func newMemoryTaskStore(tasks ...*db.Task) *memoryTaskStore {
	s := &memoryTaskStore{tasks: make(map[string]*db.Task, len(tasks))}
	for _, task := range tasks {
		s.tasks[task.ID] = task
	}
	return s
}

func (s *memoryTaskStore) Init() {}

func (s *memoryTaskStore) Load(context.Context) (map[string]*db.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]*db.Task, len(s.tasks))
	for id, task := range s.tasks {
		out[id] = task
	}
	return out, nil
}

func (s *memoryTaskStore) TaskQueryBySessionID(_ context.Context, sessionID string) ([]*db.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*db.Task
	for _, task := range s.tasks {
		if task.SessionID == sessionID {
			out = append(out, task)
		}
	}
	return out, nil
}

func (s *memoryTaskStore) Save(_ context.Context, task *db.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failSave {
		return errors.New("db down")
	}
	cp := *task
	s.tasks[task.ID] = &cp
	return nil
}

func (s *memoryTaskStore) Delete(_ context.Context, taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tasks, taskID)
	return nil
}

func (s *memoryTaskStore) QueryByID(_ context.Context, taskID string) (*db.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	task := s.tasks[taskID]
	if task == nil {
		return nil, errors.New("task not found")
	}
	cp := *task
	return &cp, nil
}

type recordingRouter struct {
	mu  sync.Mutex
	msg *messages.InputMessage
	err error
}

func (r *recordingRouter) PushInputMessage(_ context.Context, msg *messages.InputMessage) error {
	r.mu.Lock()
	r.msg = msg
	r.mu.Unlock()
	return r.err
}

func (r *recordingRouter) message() *messages.InputMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.msg
}

func TestManagerSaveTaskSchedulesUpdatesAndDisables(t *testing.T) {
	storage, err := db.NewSQLiteStorage(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	defer data.Close()

	manager := NewManager(data.Task(), nil)
	if err := manager.Start(context.Background()); err != nil {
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
	if err := ValidateCron("0 9 * * *"); err == nil {
		t.Fatal("five-field cron should be rejected")
	}
	if err := ValidateCron("0 0 9 * * *"); err != nil {
		t.Fatalf("six-field cron rejected: %v", err)
	}
	if err := ValidateCron(""); err == nil {
		t.Fatal("empty cron should be rejected")
	}
}

func TestManagerLoadsTasksOnStart(t *testing.T) {
	task := &db.Task{ID: "task-1", Name: "启动加载", Enabled: true, Cron: "0 0 9 * * *", SessionID: "s-1", Content: "x"}
	manager := NewManager(newMemoryTaskStore(task), nil)
	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer manager.Stop()
	if _, ok := manager.NextRun("task-1"); !ok {
		t.Fatal("Start 应加载并调度持久化任务")
	}
}

func TestManagerStartRejectsInvalidPersistedTask(t *testing.T) {
	task := &db.Task{ID: "task-1", Enabled: true, Cron: "bad", SessionID: "s-1"}
	manager := NewManager(newMemoryTaskStore(task), nil)
	if err := manager.Start(context.Background()); err == nil {
		t.Fatal("无效 cron 应在启动时报告")
	}
}

func TestAddTaskKeepsPreviousScheduleWhenSaveFails(t *testing.T) {
	store := newMemoryTaskStore()
	manager := NewManager(store, nil)
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer manager.Stop()

	task := &db.Task{Name: "每日报表", Enabled: true, Cron: "0 0 9 * * *", SessionID: "session-1", Content: "生成"}
	if err := manager.SaveTask(task); err != nil {
		t.Fatalf("save new task: %v", err)
	}
	if _, ok := manager.NextRun(task.ID); !ok {
		t.Fatal("enabled task was not scheduled")
	}

	store.mu.Lock()
	store.failSave = true
	store.mu.Unlock()
	task.Cron = "0 30 8 * * *"
	if err := manager.SaveTask(task); err == nil {
		t.Fatal("save failure should be reported")
	}
	if _, ok := manager.NextRun(task.ID); !ok {
		t.Fatal("save failure dropped the previous schedule")
	}
}

func TestScheduledTaskDeliversThroughChannelRouter(t *testing.T) {
	task := &db.Task{
		ID:      "task-1",
		Content: "查询今日订单",
		Session: &db.Session{
			SessionID: "wxcom:bot_room_user1",
			Channel:   "wxcom:bot",
			AccountID: "bot",
			ChatID:    "room-1",
			UserID:    "user-1",
		},
	}
	router := &recordingRouter{}
	manager := NewManager(newMemoryTaskStore(task), nil)
	manager.SetInboundRouter(router)

	manager.runTask(task.ID)

	msg := router.message()
	if msg == nil {
		t.Fatal("定时消息没有进入渠道入站链路")
	}
	if msg.Sender.ChatType != messages.ChatTypeDirect {
		t.Fatalf("chat type = %q, want %q", msg.Sender.ChatType, messages.ChatTypeDirect)
	}
	if msg.Sender.Channel != "wxcom:bot" || msg.Sender.AccountID != "bot" ||
		msg.Sender.SenderID != "user-1" || msg.Sender.ChatID != "room-1" {
		t.Fatalf("sender fields = %+v", msg.Sender)
	}
	if msg.Content != "查询今日订单" || msg.Metadata.TaskID() != "task-1" {
		t.Fatalf("content/metadata = %q/%+v", msg.Content, msg.Metadata)
	}
}

func TestScheduledTaskFallsBackToBusWithoutRouter(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	sub, err := msgBus.SubInputMessage()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	task := &db.Task{
		ID:      "task-2",
		Content: "兜底投递",
		Session: &db.Session{
			SessionID: "ws_user-1",
			Channel:   "ws",
			ChatID:    "ws_user-1",
			UserID:    "user-1",
		},
	}
	manager := NewManager(newMemoryTaskStore(task), msgBus)
	manager.runTask(task.ID)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	msg, ok := sub.Consume(ctx)
	if !ok || msg == nil {
		t.Fatal("未注入路由时定时消息应退回消息总线")
	}
	if msg.Content != "兜底投递" || msg.Sender.ChatType != messages.ChatTypeDirect {
		t.Fatalf("fallback message = %#v", msg)
	}
}

func TestOneTimeTaskDeletedAfterTrigger(t *testing.T) {
	task := &db.Task{
		ID:      "task-once",
		OneTime: true,
		Content: "只执行一次",
		Session: &db.Session{SessionID: "s-1", Channel: "ws", ChatID: "c-1", UserID: "u-1"},
	}
	store := newMemoryTaskStore(task)
	router := &recordingRouter{}
	manager := NewManager(store, nil)
	manager.SetInboundRouter(router)

	manager.runTask(task.ID)

	if router.message() == nil {
		t.Fatal("一次性任务触发后应先投递消息")
	}
	if _, err := store.QueryByID(context.Background(), task.ID); err == nil {
		t.Fatal("一次性任务触发后应被删除")
	}
}
