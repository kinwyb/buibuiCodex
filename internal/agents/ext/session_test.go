package ext

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

func TestSessionExtensionBindsLastThreadAndSavesRequest(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	now := time.Now()
	if err := store.ThreadSave(ctx, &db.SessionThread{
		ThreadID: "th-1", SessionID: "s-1", Agent: "codex", CreateTime: now, LastUpdate: now,
	}); err != nil {
		t.Fatalf("准备 thread 失败: %v", err)
	}

	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")

	if err := ext.BeforePrompt(ctx, state, agent); err != nil {
		t.Fatalf("BeforePrompt 失败: %v", err)
	}
	if got := state.Input.ThreadID(); got != "th-1" {
		t.Fatalf("应恢复会话 thread，实际 %q", got)
	}

	if s := store.SessionQueryByID(ctx, "s-1"); s == nil || s.Channel != "ws" || s.AccountID != "acc" ||
		s.ChatID != "chat" || s.UserID != "user" {
		t.Fatalf("会话未保存: %+v", s)
	}
	turns, err := store.TurnList(ctx, db.TurnQuery{SessionID: "s-1"})
	if err != nil || len(turns) != 1 {
		t.Fatalf("请求未保存: %+v err=%v", turns, err)
	}
	if turns[0].ReqID != "req-1" || turns[0].Question != "你好" || turns[0].Agent != "codex" ||
		turns[0].TurnID != "req-1" || turns[0].RunTurnID != "" {
		t.Fatalf("请求记录不符: %+v", turns[0])
	}
}

func TestSessionExtensionIgnoresStaleThread(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	old := time.Now().Add(-2 * time.Hour)
	if err := store.ThreadSave(ctx, &db.SessionThread{
		ThreadID: "th-old", SessionID: "s-1", Agent: "codex", CreateTime: old, LastUpdate: old,
	}); err != nil {
		t.Fatalf("准备 thread 失败: %v", err)
	}

	ext := NewSessionExtension(store)
	state := newTestState("req-1", "s-1", "你好")
	if err := ext.BeforePrompt(ctx, state, &fakeAgent{id: "codex"}); err != nil {
		t.Fatalf("BeforePrompt 失败: %v", err)
	}
	if got := state.Input.ThreadID(); got != "" {
		t.Fatalf("超过有效期的 thread 不应被复用，实际 %q", got)
	}
}

func TestSessionExtensionNewCommandForcesNewThread(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	now := time.Now()
	_ = store.ThreadSave(ctx, &db.SessionThread{
		ThreadID: "th-old", SessionID: "s-1", Agent: "codex", CreateTime: now, LastUpdate: now,
	})

	ext := NewSessionExtension(store)
	state := newTestState("req-1", "s-1", "/new 换个话题")
	state.Input.Metadata.SetThreadID("th-old")

	if err := ext.BeforePrompt(ctx, state, &fakeAgent{id: "codex"}); err != nil {
		t.Fatalf("BeforePrompt 失败: %v", err)
	}
	if state.Input.Content != "换个话题" {
		t.Fatalf("/new 前缀未剥离: %q", state.Input.Content)
	}
	if state.Input.ThreadID() != "" {
		t.Fatalf("/new 应强制新 thread，实际 %q", state.Input.ThreadID())
	}
	if !state.Input.Metadata.NoHistory() {
		t.Fatal("/new 应标记不注入历史")
	}
}

func TestSessionExtensionAfterPromptSavesThreadAndTurn(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")

	_ = ext.BeforePrompt(ctx, state, agent)
	state.Input.Metadata.SetThreadID("th-1")
	state.AddNewMessage(&messages.Message{Role: messages.RoleAssistant, Content: "回答"})
	ext.AfterPrompt(ctx, state, agent, nil)

	turn := store.TurnQueryByID(ctx, "req-1")
	if turn == nil || turn.Answer != "回答" || !turn.IsCompleted || turn.CompletedAt == nil ||
		turn.ThreadID != "th-1" || turn.RecoveryStatus != db.RecoveryStatusCompleted {
		t.Fatalf("turn 未正确保存: %+v", turn)
	}
	if th := store.ThreadQueryByID(ctx, "th-1"); th == nil || th.SessionID != "s-1" || th.Agent != "codex" {
		t.Fatalf("thread 未保存: %+v", th)
	}
}

func TestSessionExtensionAfterPromptRecordsError(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")

	_ = ext.BeforePrompt(ctx, state, agent)
	state.Input.Metadata.SetThreadID("th-1")
	ext.AfterPrompt(ctx, state, agent, errors.New("boom"))

	turn := store.TurnQueryByID(ctx, "req-1")
	if turn == nil || turn.Answer != "错误：boom" || !turn.IsCompleted ||
		turn.RecoveryStatus != db.RecoveryStatusFailed || turn.RecoveryError != "boom" {
		t.Fatalf("失败轮次记录不符: %+v", turn)
	}
}

func TestSessionExtensionOnCancelMarksInterrupted(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	_ = ext.BeforePrompt(ctx, state, agent)

	ext.OnCancel(ctx, state, agent)

	turn := store.TurnQueryByID(ctx, "req-1")
	if turn == nil || !turn.IsCompleted || turn.CompletedAt == nil ||
		turn.RecoveryStatus != db.RecoveryStatusInterrupted {
		t.Fatalf("取消轮次记录不符: %+v", turn)
	}
}

func TestSessionExtensionSupplementEventPersistsAndTracksUsage(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	_ = ext.BeforePrompt(ctx, state, agent)
	state.Input.Metadata.SetThreadID("th-1")
	_ = store.ThreadSave(ctx, &db.SessionThread{ThreadID: "th-1", SessionID: "s-1", Agent: "codex"})

	// 增量帧不落库
	delta := state.BuildEvent()
	delta.Type = messages.EventMessageDelta
	delta.EventID = "item-1"
	delta.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "你"}
	ext.SupplementEvent(ctx, state, agent, delta)

	// 生命周期事件落库，重复下发幂等
	start := state.BuildEvent()
	start.Type = messages.EventMessageStart
	start.EventID = "item-1"
	ext.SupplementEvent(ctx, state, agent, start)
	ext.SupplementEvent(ctx, state, agent, start)

	events, err := store.TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{"req-1"}})
	if err != nil || len(events) != 1 {
		t.Fatalf("事件落库不符: %+v err=%v", events, err)
	}
	if events[0].Type != string(messages.EventMessageStart) || events[0].ThreadID != "th-1" {
		t.Fatalf("事件记录不符: %+v", events[0])
	}

	usage := state.BuildEvent()
	usage.Type = messages.EventTokenUsage
	usage.EventID = "turn-x"
	usage.Usage = &messages.TokenUsage{
		Total:              messages.TokenDetail{TotalTokens: 100, InputTokens: 80, OutputTokens: 20},
		Last:               messages.TokenDetail{TotalTokens: 10, InputTokens: 8, OutputTokens: 2},
		ModelContextWindow: 200000,
	}
	ext.SupplementEvent(ctx, state, agent, usage)

	turn := store.TurnQueryByID(ctx, "req-1")
	if turn == nil || turn.TokenUsage.TotalTokens != 10 || turn.ModelContextWindow != 200000 {
		t.Fatalf("turn token 用量未更新: %+v", turn)
	}
	thread := store.ThreadQueryByID(ctx, "th-1")
	if thread == nil || thread.TokenUsage.TotalTokens != 100 {
		t.Fatalf("thread token 用量未更新: %+v", thread)
	}
}

func TestSessionExtensionAfterPromptMarksInterrupted(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	_ = ext.BeforePrompt(ctx, state, agent)
	state.Input.Metadata.SetThreadID("th-1")
	state.Interrupted = true
	ext.AfterPrompt(ctx, state, agent, nil)

	turn := store.TurnQueryByID(ctx, "req-1")
	if turn == nil || !turn.IsCompleted || turn.RecoveryStatus != db.RecoveryStatusInterrupted {
		t.Fatalf("中断轮次记录不符: %+v", turn)
	}
}

func TestSessionExtensionPersistsCodexEventSemantics(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	_ = ext.BeforePrompt(ctx, state, agent)
	state.Input.Metadata.SetThreadID("th-1")
	_ = store.ThreadSave(ctx, &db.SessionThread{ThreadID: "th-1", SessionID: "s-1", Agent: "codex"})

	raw := `{"threadId":"th-1","turnId":"tu-1","item":{"id":"item-1","type":"agentMessage","text":""}}`
	start := state.BuildEvent()
	start.Type = messages.EventMessageStart
	start.EventID = "item-1"
	start.Message = &messages.Message{Role: messages.RoleAssistant}
	start.Metadata.SetValue("codex_event_type", "notification")
	start.Metadata.SetValue("codex_event_method", "item/started")
	start.Metadata.SetValue("codex_raw_data", raw)
	start.Metadata.SetValue("codex_thread_id", "th-1")
	start.Metadata.SetValue("codex_turn_id", "tu-1")
	ext.SupplementEvent(ctx, state, agent, start)

	// 实际 turn ID 同步到 session_turns.run_turn_id
	if turn := store.TurnQueryByID(ctx, "req-1"); turn == nil || turn.RunTurnID != "tu-1" {
		t.Fatalf("应绑定实际 run turn id: %+v", turn)
	}
	events, err := store.TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{"req-1"}})
	if err != nil || len(events) != 1 {
		t.Fatalf("事件落库不符: %+v err=%v", events, err)
	}
	ev := events[0]
	if ev.Type != "notification" || ev.Method != "item/started" || ev.RawData != raw ||
		ev.RunTurnID != "tu-1" || ev.TurnID != "req-1" || ev.ThreadID != "th-1" {
		t.Fatalf("事件应保留旧链路语义: %+v", ev)
	}
	if ev.ID != stableLifecycleEventID("tu-1", "item-1", "item/started") {
		t.Fatalf("生命周期事件 ID 应与旧链路一致: %s", ev.ID)
	}

	// 未收到 completed：旧 db 对账扫描可直接扫到
	open, err := store.TurnEventOpenTurns(ctx, time.Now().Add(-time.Minute), 10)
	if err != nil || len(open) != 1 || open[0].TurnID != "req-1" || open[0].RunTurnID != "tu-1" {
		t.Fatalf("未完成事件扫描不符: %+v err=%v", open, err)
	}

	// 收尾不应覆盖已绑定的 run turn id
	ext.AfterPrompt(ctx, state, agent, nil)
	if turn := store.TurnQueryByID(ctx, "req-1"); turn == nil || turn.RunTurnID != "tu-1" {
		t.Fatalf("收尾不应覆盖 run turn id: %+v", turn)
	}
}
