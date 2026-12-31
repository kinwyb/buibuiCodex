package ext

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
	"github.com/kinwyb/buibuiCodex/internal/common"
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
		turns[0].TurnID != "" || turns[0].ThreadID != "th-1" || turns[0].RunTurnID != "" {
		t.Fatalf("请求记录不符（TurnID 应等 codex turn 启动后再绑定）: %+v", turns[0])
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

func TestSessionExtensionBindsThreadAndRunTurnFromEventMetadata(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	_ = ext.BeforePrompt(ctx, state, agent)

	event := state.BuildEvent()
	event.EventID = "item-1"
	event.Type = messages.EventMessageStart
	event.Message = &messages.Message{Role: messages.RoleAssistant}
	event.Metadata.SetValue(messages.MetaDataThreadID, "th-1")
	event.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	event.Metadata.SetValue(messages.MetaDataTurnID, "run-1")
	event.Metadata.SetValue(messages.MetaDataRawEventType, "notification")
	event.Metadata.SetValue(messages.MetaDataRawEventMethod, "item/started")
	event.Metadata.SetValue(messages.MetaDataRawData, `{"threadId":"th-1","turnId":"run-1","item":{"id":"item-1","type":"agentMessage","text":""}}`)
	ext.SupplementEvent(ctx, state, agent, event)

	turn := store.TurnQueryByID(ctx, "turn-1")
	if turn == nil || turn.TurnID != "turn-1" || turn.RunTurnID != "run-1" || turn.ThreadID != "th-1" {
		t.Fatalf("事件元数据应绑定 thread/root turn/run turn: %+v", turn)
	}

	// 恢复续跑：逻辑 TurnID 保持不变，RunTurnID 更新为新的执行 ID
	recovered := state.BuildEvent()
	recovered.EventID = "item-2"
	recovered.Type = messages.EventMessageStart
	recovered.Message = &messages.Message{Role: messages.RoleAssistant}
	recovered.Metadata.SetValue(messages.MetaDataThreadID, "th-1")
	recovered.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	recovered.Metadata.SetValue(messages.MetaDataTurnID, "run-2")
	recovered.Metadata.SetValue(messages.MetaDataRawEventType, "notification")
	recovered.Metadata.SetValue(messages.MetaDataRawEventMethod, "item/started")
	recovered.Metadata.SetValue(messages.MetaDataRawData, `{"threadId":"th-1","turnId":"run-2","item":{"id":"item-2","type":"agentMessage","text":""}}`)
	ext.SupplementEvent(ctx, state, agent, recovered)

	turn = store.TurnQueryByID(ctx, "turn-1")
	if turn == nil || turn.TurnID != "turn-1" || turn.RunTurnID != "run-2" {
		t.Fatalf("恢复续跑应保留 TurnID 并更新 RunTurnID: %+v", turn)
	}
}

func TestSessionExtensionAfterPromptPersistsWithCanceledContext(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	_ = ext.BeforePrompt(ctx, state, agent)
	state.Input.Metadata.SetThreadID("th-1")
	state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-1")
	state.AddNewMessage(&messages.Message{Role: messages.RoleAssistant, Content: "回答"})

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	ext.AfterPrompt(canceled, state, agent, nil)

	turn := store.TurnQueryByID(ctx, "turn-1")
	if turn == nil || !turn.IsCompleted || turn.Answer != "回答" ||
		turn.TurnID != "turn-1" || turn.RunTurnID != "run-1" ||
		turn.ThreadID != "th-1" || turn.RecoveryStatus != db.RecoveryStatusCompleted {
		t.Fatalf("AfterPrompt 应忽略已取消的调用 ctx: %+v", turn)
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
	state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-1")
	state.AddNewMessage(&messages.Message{Role: messages.RoleAssistant, Content: "回答"})
	ext.AfterPrompt(ctx, state, agent, nil)

	turn := store.TurnQueryByID(ctx, "turn-1")
	if turn == nil || turn.Answer != "回答" || !turn.IsCompleted || turn.CompletedAt == nil ||
		turn.TurnID != "turn-1" || turn.ThreadID != "th-1" || turn.RunTurnID != "run-1" ||
		turn.RecoveryStatus != db.RecoveryStatusCompleted {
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
	state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-1")
	ext.AfterPrompt(ctx, state, agent, errors.New("boom"))

	turn := store.TurnQueryByID(ctx, "turn-1")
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
	state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-1")

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	ext.OnCancel(canceled, state, agent)

	turn := store.TurnQueryByID(ctx, "turn-1")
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
	state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-1")
	_ = store.ThreadSave(ctx, &db.SessionThread{ThreadID: "th-1", SessionID: "s-1", Agent: "codex"})

	// 增量帧不落库
	delta := state.BuildEvent()
	delta.Type = messages.EventMessageDelta
	delta.EventID = "item-1"
	delta.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "你"}
	ext.SupplementEvent(ctx, state, agent, delta)

	// codex 协议事件落库，重复下发幂等
	start := state.BuildEvent()
	start.Type = messages.EventMessageStart
	start.EventID = "item-1"
	start.Metadata.SetValue(messages.MetaDataRawEventType, "notification")
	start.Metadata.SetValue(messages.MetaDataRawEventMethod, "item/started")
	start.Metadata.SetValue(messages.MetaDataRawData, `{"threadId":"th-1","turnId":"run-1","item":{"id":"item-1","type":"agentMessage","text":""}}`)
	ext.SupplementEvent(ctx, state, agent, start)
	ext.SupplementEvent(ctx, state, agent, start)

	// 没有 codex method 的业务合成事件（如 finished）不写 turn_events，与旧版一致。
	finished := state.BuildEvent()
	finished.Type = messages.EventFinished
	ext.SupplementEvent(ctx, state, agent, finished)

	events, err := store.TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{"turn-1"}})
	if err != nil || len(events) != 1 {
		t.Fatalf("事件落库不符: %+v err=%v", events, err)
	}
	if events[0].Type != "notification" || events[0].Method != "item/started" ||
		events[0].ThreadID != "th-1" || events[0].TurnID != "turn-1" || events[0].RunTurnID != "run-1" {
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

	turn := store.TurnQueryByID(ctx, "turn-1")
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
	state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-1")
	state.Interrupted = true
	ext.AfterPrompt(ctx, state, agent, nil)

	turn := store.TurnQueryByID(ctx, "turn-1")
	if turn == nil || !turn.IsCompleted || turn.RecoveryStatus != db.RecoveryStatusInterrupted {
		t.Fatalf("中断轮次记录不符: %+v", turn)
	}
}

func TestSessionExtensionAfterPromptInterruptedTakesPrecedenceOverError(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	_ = ext.BeforePrompt(ctx, state, agent)
	state.Input.Metadata.SetThreadID("th-1")
	state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-1")
	state.Interrupted = true

	// Stop 强制退出时 Prompt 同时置 Interrupted 并返回 errAgentStopping。
	ext.AfterPrompt(ctx, state, agent, errors.New("agent is stopping"))

	turn := store.TurnQueryByID(ctx, "turn-1")
	if turn == nil || !turn.IsCompleted || turn.RecoveryStatus != db.RecoveryStatusInterrupted {
		t.Fatalf("中断应优先于 err 记为 interrupted: %+v", turn)
	}
	if turn.RecoveryError != "agent is stopping" || turn.Answer != "错误：agent is stopping" {
		t.Fatalf("中断轮次应保留错误信息: %+v", turn)
	}
}

func TestSessionExtensionResolveUnknownTurnState(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "原问题")
	_ = ext.BeforePrompt(ctx, state, agent)
	state.Input.Metadata.SetThreadID("th-1")
	state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-2")
	if err := store.TurnSave(ctx, &db.SessionTurn{
		ReqID: "req-1", SessionID: "s-1", ThreadID: "th-1",
		TurnID: "turn-1", RunTurnID: "run-2", Agent: "codex",
	}); err != nil {
		t.Fatalf("保存轮次失败: %v", err)
	}
	_ = store.SessionSave(ctx, &db.Session{SessionID: "s-1", Channel: "ws", AccountID: "acc", ChatID: "chat", UserID: "user"})

	// 直接按逻辑 TurnID 解析
	got := ext.ResolveUnknownTurnState("turn-1", "")
	if got == nil || got.SessionID != "s-1" || got.ReqID != "req-1" || got.Input.Content != "原问题" ||
		got.Input.ThreadID() != "th-1" || got.Input.Metadata.GetString(messages.MetaDataRootTurnID) != "turn-1" ||
		got.Input.Sender.Channel != "ws" || got.Input.Sender.ChatID != "chat" {
		t.Fatalf("按逻辑 TurnID 重建状态不符: %+v", got)
	}

	// 只有 RunTurnID 时（重启后恢复续跑的事件），经 turn_events 反查逻辑 TurnID
	if err := store.TurnEventUpsert(ctx, &db.TurnEvent{
		ID: "evt-1", ThreadID: "th-1", TurnID: "turn-1", RunTurnID: "run-2",
		Type: "notification", Method: "item/completed", RawData: "{}",
	}); err != nil {
		t.Fatalf("保存事件失败: %v", err)
	}
	got = ext.ResolveUnknownTurnState("run-2", "run-2")
	if got == nil || got.ReqID != "req-1" || got.Input.Metadata.GetString(messages.MetaDataRootTurnID) != "turn-1" {
		t.Fatalf("RunTurnID 应能反查逻辑 TurnID: %+v", got)
	}
	if ext.ResolveUnknownTurnState("missing", "missing") != nil {
		t.Fatal("找不到轮次应返回 nil")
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
	start.Metadata.SetValue(messages.MetaDataRawEventType, "notification")
	start.Metadata.SetValue(messages.MetaDataRawEventMethod, "item/started")
	start.Metadata.SetValue(messages.MetaDataRawData, raw)
	start.Metadata.SetValue(messages.MetaDataThreadID, "th-1")
	start.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	start.Metadata.SetValue(messages.MetaDataTurnID, "tu-1")
	ext.SupplementEvent(ctx, state, agent, start)

	// 逻辑 TurnID 与本次 RunTurnID 同步到 session_turns
	if turn := store.TurnQueryByID(ctx, "turn-1"); turn == nil || turn.TurnID != "turn-1" || turn.RunTurnID != "tu-1" {
		t.Fatalf("应绑定逻辑 TurnID 与 run turn id: %+v", turn)
	}
	events, err := store.TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{"turn-1"}})
	if err != nil || len(events) != 1 {
		t.Fatalf("事件落库不符: %+v err=%v", events, err)
	}
	ev := events[0]
	if ev.Type != "notification" || ev.Method != "item/started" || ev.RawData != raw ||
		ev.RunTurnID != "tu-1" || ev.TurnID != "turn-1" || ev.ThreadID != "th-1" {
		t.Fatalf("事件应保留旧链路语义: %+v", ev)
	}
	if ev.ID != stableLifecycleEventID("tu-1", "item-1", "item/started") {
		t.Fatalf("生命周期事件 ID 应与旧链路一致: %s", ev.ID)
	}

	// 未收到 completed：旧 db 对账扫描可直接扫到
	open, err := store.TurnEventOpenTurns(ctx, time.Now().Add(-time.Minute), 10)
	if err != nil || len(open) != 1 || open[0].TurnID != "turn-1" || open[0].RunTurnID != "tu-1" {
		t.Fatalf("未完成事件扫描不符: %+v err=%v", open, err)
	}

	// 收尾不应覆盖已绑定的 TurnID / run turn id
	ext.AfterPrompt(ctx, state, agent, nil)
	if turn := store.TurnQueryByID(ctx, "turn-1"); turn == nil || turn.TurnID != "turn-1" || turn.RunTurnID != "tu-1" {
		t.Fatalf("收尾不应覆盖 turn id: %+v", turn)
	}
}

func TestSessionExtensionPersistsRawCodexEvent(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	_ = ext.BeforePrompt(ctx, state, agent)
	state.Input.Metadata.SetThreadID("th-1")

	raw := `{"callId":"call-1","namespace":"heldiamorder","tool":"order_query"}`
	event := state.BuildEvent()
	event.EventID = "call-1"
	event.Metadata.SetValue(messages.MetaDataRawEventType, "request")
	event.Metadata.SetValue(messages.MetaDataRawEventMethod, "item/tool/call")
	event.Metadata.SetValue(messages.MetaDataThreadID, "th-1")
	event.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	event.Metadata.SetValue(messages.MetaDataTurnID, "run-1")
	event.Metadata.SetValue(messages.MetaDataRawData, raw)
	ext.SupplementEvent(ctx, state, agent, event)

	rows, err := store.TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{"turn-1"}})
	if err != nil || len(rows) != 1 {
		t.Fatalf("原始事件未落库: %+v err=%v", rows, err)
	}
	row := rows[0]
	if row.Type != "request" || row.Method != "item/tool/call" || row.RawData != raw ||
		row.ThreadID != "th-1" || row.TurnID != "turn-1" || row.RunTurnID != "run-1" {
		t.Fatalf("原始事件记录不符: %+v", row)
	}
}

func TestSessionExtensionRecordRawEventSkipsDeltas(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)

	startRaw := `{"threadId":"th-1","turnId":"tu-1","item":{"id":"item-1","type":"agentMessage","text":""}}`
	deltaRaw := `{"threadId":"th-1","turnId":"tu-1","itemId":"item-1","delta":"你"}`
	completeRaw := `{"threadId":"th-1","turnId":"tu-1","item":{"id":"item-1","type":"agentMessage","text":"你好"}}`
	turnDoneRaw := `{"threadId":"th-1","turn":{"id":"tu-1","rootTurnId":"turn-1","status":"completed"}}`
	errorRaw := `{"error":{"message":"boom"}}`

	ext.RecordRawEvent(&common.RawEvent{
		ThreadID: "th-1", TurnID: "turn-1", RunTurnID: "tu-1",
		Type: "notification", Method: string(rpcitem.ItemStarted), RawData: startRaw, ItemID: "item-1",
	})
	ext.RecordRawEvent(&common.RawEvent{
		ThreadID: "th-1", TurnID: "turn-1", RunTurnID: "tu-1",
		Type: "notification", Method: string(rpcitem.ItemAgentMessageDelta), RawData: deltaRaw,
	})
	// 增量帧不落库：不需要先写后删
	if rows, err := store.TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{"turn-1"}}); err != nil || len(rows) != 1 {
		t.Fatalf("delta 不应落库: %+v err=%v", rows, err)
	}
	ext.RecordRawEvent(&common.RawEvent{
		ThreadID: "th-1", TurnID: "turn-1", RunTurnID: "tu-1",
		Type: "notification", Method: string(rpcitem.ItemCompleted), RawData: completeRaw, ItemID: "item-1",
	})
	ext.RecordRawEvent(&common.RawEvent{
		ThreadID: "th-1", TurnID: "turn-1", RunTurnID: "tu-1",
		Type: "notification", Method: string(rpcitem.TurnCompleted), RawData: turnDoneRaw,
	})
	ext.RecordRawEvent(&common.RawEvent{
		Type: "", Method: string(rpcitem.NotificationMethodError), RawData: errorRaw,
	})

	rows, err := store.TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{"turn-1"}})
	if err != nil || len(rows) != 3 {
		t.Fatalf("原始事件落库不符: %+v err=%v", rows, err)
	}
	if rows[0].Method != string(rpcitem.ItemStarted) || rows[1].Method != string(rpcitem.ItemCompleted) ||
		rows[2].Method != string(rpcitem.TurnCompleted) {
		t.Fatalf("原始事件顺序/内容不符: %+v", rows)
	}
	if rows[0].ID != stableLifecycleEventID("tu-1", "item-1", string(rpcitem.ItemStarted)) ||
		rows[1].ID != stableLifecycleEventID("tu-1", "item-1", string(rpcitem.ItemCompleted)) ||
		rows[2].ID != stableRawEventID("tu-1", string(rpcitem.TurnCompleted), turnDoneRaw) {
		t.Fatalf("原始事件 ID 不符: %+v", rows)
	}
	if rows[2].ThreadID != "th-1" || rows[2].TurnID != "turn-1" || rows[2].RunTurnID != "tu-1" ||
		rows[2].Type != "notification" || rows[2].RawData != turnDoneRaw {
		t.Fatalf("turn/completed 原始记录不符: %+v", rows[2])
	}

	// error 通知没有 turn 归属，与旧版一致仍落库（TurnID 为空）
	errorRows, err := store.TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{""}})
	if err != nil || len(errorRows) != 1 || errorRows[0].Method != string(rpcitem.NotificationMethodError) ||
		errorRows[0].Type != "" || errorRows[0].RawData != errorRaw {
		t.Fatalf("error 通知原始记录不符: %+v err=%v", errorRows, err)
	}

	// 同一条 codex 事件再经 SupplementEvent 落库应幂等（事件 ID 相同）
	state := newTestState("req-1", "s-1", "你好")
	state.Input.Metadata.SetThreadID("th-1")
	state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	state.Input.Metadata.SetValue(messages.MetaDataTurnID, "tu-1")
	event := state.BuildEvent()
	event.EventID = "item-1"
	event.Metadata.SetValue(messages.MetaDataRawEventType, "notification")
	event.Metadata.SetValue(messages.MetaDataRawEventMethod, string(rpcitem.ItemCompleted))
	event.Metadata.SetValue(messages.MetaDataThreadID, "th-1")
	event.Metadata.SetValue(messages.MetaDataRawData, completeRaw)
	ext.SupplementEvent(ctx, state, &fakeAgent{id: "codex"}, event)

	rows, err = store.TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{"turn-1"}})
	if err != nil || len(rows) != 3 {
		t.Fatalf("原始落库与扩展落库应幂等: %+v err=%v", rows, err)
	}
}

func TestSessionExtensionFlushesPersistBeforeFinished(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer ext.Wait()

	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	state.Input.Metadata.SetThreadID("th-1")

	for _, itemID := range []string{"item-1", "item-2"} {
		event := state.BuildEvent()
		event.EventID = itemID
		event.Type = messages.EventMessageStart
		event.Message = &messages.Message{Role: messages.RoleAssistant}
		event.Metadata.SetValue(messages.MetaDataThreadID, "th-1")
		event.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
		event.Metadata.SetValue(messages.MetaDataTurnID, "run-1")
		event.Metadata.SetValue(messages.MetaDataRawEventType, "notification")
		event.Metadata.SetValue(messages.MetaDataRawEventMethod, "item/started")
		event.Metadata.SetValue(messages.MetaDataRawData,
			`{"threadId":"th-1","turnId":"run-1","item":{"id":"`+itemID+`","type":"agentMessage","text":""}}`)
		ext.SupplementEvent(ctx, state, agent, event)
	}

	finished := state.BuildEvent()
	finished.Type = messages.EventFinished
	ext.SupplementEvent(ctx, state, agent, finished)

	// 收尾帧返回时，本会话此前的落库必须已完成，历史查询才能读到完整轮次。
	rows, err := store.TurnEventList(ctx, db.TurnEventQuery{TurnIDs: []string{"turn-1"}})
	if err != nil {
		t.Fatalf("查询事件失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("收尾帧返回时应已落库 2 条事件，实际 %d", len(rows))
	}
}

func TestSessionExtensionScopesDelegatedThreadsByOrigin(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	agent := &fakeAgent{id: "codex"}

	fromA := newDelegatedState("req-a1", "twin-s", "查订单", "acc-a")
	fromB := newDelegatedState("req-b1", "twin-s", "查物流", "acc-b")

	// 首次委派都不应命中任何 thread。
	if err := ext.BeforePrompt(ctx, fromA, agent); err != nil {
		t.Fatalf("BeforePrompt A 失败: %v", err)
	}
	if got := fromA.Input.ThreadID(); got != "" {
		t.Fatalf("来源 A 首轮不应命中 thread，实际 %q", got)
	}
	fromA.Input.Metadata.SetThreadID("th-a")
	ext.AfterPrompt(ctx, fromA, agent, nil)

	if err := ext.BeforePrompt(ctx, fromB, agent); err != nil {
		t.Fatalf("BeforePrompt B 失败: %v", err)
	}
	if got := fromB.Input.ThreadID(); got != "" {
		t.Fatalf("来源 B 不应命中来源 A 的 thread，实际 %q", got)
	}
	fromB.Input.Metadata.SetThreadID("th-b")
	ext.AfterPrompt(ctx, fromB, agent, nil)

	// 同来源第二轮复用各自 thread。
	fromA2 := newDelegatedState("req-a2", "twin-s", "继续", "acc-a")
	if err := ext.BeforePrompt(ctx, fromA2, agent); err != nil {
		t.Fatalf("BeforePrompt A2 失败: %v", err)
	}
	if got := fromA2.Input.ThreadID(); got != "th-a" {
		t.Fatalf("来源 A 第二轮应复用 th-a，实际 %q", got)
	}
	fromB2 := newDelegatedState("req-b2", "twin-s", "继续", "acc-b")
	if err := ext.BeforePrompt(ctx, fromB2, agent); err != nil {
		t.Fatalf("BeforePrompt B2 失败: %v", err)
	}
	if got := fromB2.Input.ThreadID(); got != "th-b" {
		t.Fatalf("来源 B 第二轮应复用 th-b，实际 %q", got)
	}

	// 同 session 的普通消息使用 session 级作用域，不复用委派 thread。
	plain := newTestState("req-p", "twin-s", "普通消息")
	if err := ext.BeforePrompt(ctx, plain, agent); err != nil {
		t.Fatalf("BeforePrompt 普通消息失败: %v", err)
	}
	if got := plain.Input.ThreadID(); got != "" {
		t.Fatalf("普通消息不应复用委派 thread，实际 %q", got)
	}
}

func TestSessionExtensionThreadBoundSavesThreadImmediately(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	ext := NewSessionExtension(store)
	state := newTestState("req-1", "s-1", "你好")
	agent := &fakeAgent{id: "codex"}

	ext.ThreadBound(ctx, state, agent, "th-new")

	th := store.ThreadQueryByID(ctx, "th-new")
	if th == nil || th.SessionID != "s-1" || th.Agent != "codex" {
		t.Fatalf("ThreadBound 应立即可查到 thread: %+v", th)
	}
}
