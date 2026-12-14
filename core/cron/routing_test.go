package cron

import (
	"context"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/db"
	"github.com/kinwyb/buibuiCodex/core/types"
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

type recordingRouter struct {
	msg *types.InputMessage
	err error
}

func (r *recordingRouter) PublishInbound(_ context.Context, msg *types.InputMessage) error {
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
	if router.msg.ChatType != types.ChatTypeDirect {
		t.Fatalf("chat type = %q, want %q", router.msg.ChatType, types.ChatTypeDirect)
	}
	if router.msg.Channel != "wxcom:bot" || router.msg.AccountID != "bot" {
		t.Fatalf("channel fields = %q/%q", router.msg.Channel, router.msg.AccountID)
	}
	if router.msg.SenderID != "user-1" || router.msg.ChatID != "room-1" {
		t.Fatalf("sender/chat = %q/%q", router.msg.SenderID, router.msg.ChatID)
	}
	if router.msg.Content != "查询今日订单" {
		t.Fatalf("content = %q", router.msg.Content)
	}
}

func TestScheduledTaskFallsBackToBusWithoutRouter(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	sub, err := msgBus.SubscribeInput()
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
	if msg.Content != "兜底投递" || msg.ChatType != types.ChatTypeDirect {
		t.Fatalf("fallback message = %#v", msg)
	}
}
