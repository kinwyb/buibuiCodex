package cron

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/db"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type staticTaskStore struct {
	task *db.Task
}

func (s *staticTaskStore) Init() {}

func (s *staticTaskStore) Load(context.Context) (map[string]*db.Task, error) {
	return nil, nil
}

func (s *staticTaskStore) TaskQueryBySessionID(context.Context, string) ([]*db.Task, error) {
	return nil, nil
}

func (s *staticTaskStore) Save(context.Context, *db.Task) error { return nil }

func (s *staticTaskStore) Delete(context.Context, string) error { return nil }

func (s *staticTaskStore) QueryByID(context.Context, string) (*db.Task, error) {
	return s.task, nil
}

type flakyTaskStore struct {
	*staticTaskStore
	failSave bool
}

func (s *flakyTaskStore) Save(ctx context.Context, task *db.Task) error {
	if s.failSave {
		return errors.New("db down")
	}
	return s.staticTaskStore.Save(ctx, task)
}

type recordingRouter struct {
	msg *messages.InputMessage
	err error
}

func (r *recordingRouter) PublishInbound(_ context.Context, msg *messages.InputMessage) error {
	r.msg = msg
	return r.err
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
	manager := NewManager(context.Background(), &staticTaskStore{task: task}, nil)
	manager.SetInboundRouter(router)

	manager.executeRealLogic(task)

	if router.msg == nil {
		t.Fatal("定时消息没有进入渠道入站链路")
	}
	if router.msg.Sender.ChatType != messages.ChatTypeDirect {
		t.Fatalf("chat type = %q, want %q", router.msg.Sender.ChatType, messages.ChatTypeDirect)
	}
	if router.msg.Sender.Channel != "wxcom:bot" || router.msg.Sender.AccountID != "bot" {
		t.Fatalf("channel fields = %q/%q", router.msg.Sender.Channel, router.msg.Sender.AccountID)
	}
	if router.msg.Sender.SenderID != "user-1" || router.msg.Sender.ChatID != "room-1" {
		t.Fatalf("sender/chat = %q/%q", router.msg.Sender.SenderID, router.msg.Sender.ChatID)
	}
	if router.msg.Content != "查询今日订单" {
		t.Fatalf("content = %q", router.msg.Content)
	}
	if router.msg.Metadata.Map()[messages.MetaDataTaskID] != "task-1" {
		t.Fatalf("scheduled task metadata = %#v", router.msg.Metadata)
	}
}

func TestAddTaskKeepsPreviousScheduleWhenSaveFails(t *testing.T) {
	store := &flakyTaskStore{staticTaskStore: &staticTaskStore{}}
	manager := NewManager(context.Background(), store, nil)
	if err := manager.Start(); err != nil {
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

	store.failSave = true
	task.Cron = "0 30 8 * * *"
	if err := manager.SaveTask(task); err == nil {
		t.Fatal("save failure should be reported")
	}
	if _, ok := manager.NextRun(task.ID); !ok {
		t.Fatal("save failure dropped the previous schedule")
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
	manager := NewManager(context.Background(), &staticTaskStore{task: task}, msgBus)

	manager.executeRealLogic(task)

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
