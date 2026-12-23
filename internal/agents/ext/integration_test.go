package ext

import (
	"context"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

// 三个扩展挂到 Manager 上的完整链路：会话/请求落库 → 新 thread → 事件落库 → turn/thread 收尾。
func TestExtensionsIntegrateWithManager(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	bus := common.NewMessageBus(32)
	defer bus.Close()

	agent := &fakeAgent{id: "codex"}
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		// 模拟 codex agent：新建 thread 后回写 thread_id、逻辑 TurnID 与 RunTurnID，并下发消息事件
		state.Input.Metadata.SetThreadID("th-new")
		state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
		state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-1")
		start := state.BuildEvent()
		start.Type = messages.EventMessageStart
		start.EventID = "item-1"
		start.Message = &messages.Message{Role: messages.RoleAssistant}
		start.Metadata.SetValue(messages.MetaDataRawEventType, "notification")
		start.Metadata.SetValue(messages.MetaDataRawEventMethod, "item/started")
		start.Metadata.SetValue(messages.MetaDataRawData, `{"threadId":"th-new","turnId":"run-1","item":{"id":"item-1","type":"agentMessage","text":""}}`)
		state.EventHandler(start)
		done := state.BuildEvent()
		done.Type = messages.EventMessageCompleted
		done.EventID = "item-1"
		done.Message = &messages.Message{Role: messages.RoleAssistant, Content: "新回答"}
		done.Metadata.SetValue(messages.MetaDataRawEventType, "notification")
		done.Metadata.SetValue(messages.MetaDataRawEventMethod, "item/completed")
		done.Metadata.SetValue(messages.MetaDataRawData, `{"threadId":"th-new","turnId":"run-1","item":{"id":"item-1","type":"agentMessage","text":"新回答"}}`)
		state.EventHandler(done)
		state.AddNewMessage(done.Message)
		return nil
	}

	mgr := agents.NewManager(bus, agents.WithExtension(
		NewSessionExtension(store),
		NewHistoryExtension(t.TempDir(), store, 5),
		NewEventSupplementExtension(),
	))
	mgr.RegisterAgent(agent, true)
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer mgr.Stop()

	sub, err := bus.SubEvent()
	if err != nil {
		t.Fatalf("订阅事件失败: %v", err)
	}
	defer sub.Close()

	state := newTestState("req-1", "s-1", "你好")
	if err := bus.PushInptMessage(ctx, state.Input); err != nil {
		t.Fatalf("推送入站消息失败: %v", err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		event, ok := sub.Consume(waitCtx)
		if !ok || event == nil {
			t.Fatal("等待 finished 事件超时")
		}
		if event.Type == messages.EventFinished {
			break
		}
	}

	turn := store.TurnQueryByID(ctx, "turn-1")
	if turn == nil || turn.Answer != "新回答" || !turn.IsCompleted ||
		turn.TurnID != "turn-1" || turn.RunTurnID != "run-1" ||
		turn.ThreadID != "th-new" || turn.RecoveryStatus != db.RecoveryStatusCompleted {
		t.Fatalf("turn 记录不符: %+v", turn)
	}
	if th := store.ThreadQueryByID(ctx, "th-new"); th == nil || th.SessionID != "s-1" {
		t.Fatalf("thread 未保存: %+v", th)
	}
	if s := store.SessionQueryByID(ctx, "s-1"); s == nil || s.Channel != "ws" {
		t.Fatalf("会话未保存: %+v", s)
	}
	events, err := store.TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{"turn-1"}})
	if err != nil || len(events) != 2 {
		t.Fatalf("事件落库不符（finished 等业务合成事件不写 turn_events）: %+v err=%v", events, err)
	}
	wantMethods := []string{"item/started", "item/completed"}
	for i, event := range events {
		if event.ThreadID != "th-new" || event.TurnID != "turn-1" ||
			event.RunTurnID != "run-1" || event.Type != "notification" || event.Method != wantMethods[i] {
			t.Fatalf("事件记录不符: %+v", event)
		}
	}
}
