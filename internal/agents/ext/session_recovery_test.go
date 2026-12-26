package ext

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

type trackCall struct {
	sessionID string
	agentID   string
	threadKey string
}

type recoveryHost struct {
	agents []common.IAgent

	mu      sync.Mutex
	events  []*messages.Event
	tracked []trackCall
}

func (h *recoveryHost) Agents() []common.IAgent { return h.agents }

func (h *recoveryHost) EmitEvent(_ context.Context, _ *common.AgentMessage, _ common.IAgent, event *messages.Event) {
	h.mu.Lock()
	h.events = append(h.events, event)
	h.mu.Unlock()
}

func (h *recoveryHost) TrackSessionTurn(sessionID string, agent common.IAgent, threadKey string) {
	agentID := ""
	if agent != nil {
		agentID = agent.AgentID()
	}
	h.mu.Lock()
	h.tracked = append(h.tracked, trackCall{sessionID: sessionID, agentID: agentID, threadKey: threadKey})
	h.mu.Unlock()
}

func (h *recoveryHost) trackedCalls() []trackCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]trackCall(nil), h.tracked...)
}

func (h *recoveryHost) recordedEvents() []*messages.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*messages.Event(nil), h.events...)
}

type inspectingAgent struct {
	*fakeAgent
	inspect func(ctx context.Context, threadID, runTurnID string) (*common.TurnState, error)
}

func (a *inspectingAgent) InspectTurn(ctx context.Context, threadID, runTurnID string) (*common.TurnState, error) {
	return a.inspect(ctx, threadID, runTurnID)
}

func seedRecoverableTurn(t *testing.T, store db.ISession, reqID string) {
	t.Helper()
	ctx := context.Background()
	if err := store.SessionSave(ctx, &db.Session{
		SessionID: "s-1", Channel: "ws", AccountID: "acc", ChatID: "chat-1", UserID: "u-1",
	}); err != nil {
		t.Fatalf("保存会话失败: %v", err)
	}
	if err := store.RequestSave(ctx, "s-1", reqID, "你好", "codex", "", "", ""); err != nil {
		t.Fatalf("保存请求失败: %v", err)
	}
	if err := store.TurnSave(ctx, &db.SessionTurn{
		ReqID: reqID, TurnID: "turn-" + reqID, RunTurnID: "run-1", ThreadID: "th-1",
	}); err != nil {
		t.Fatalf("保存 turn 失败: %v", err)
	}
}

func TestSessionRecoveryContinuesInterruptedTurn(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	seedRecoverableTurn(t, store, "req-1")

	agent := &inspectingAgent{fakeAgent: &fakeAgent{id: "codex"}}
	agent.inspect = func(_ context.Context, threadID, runTurnID string) (*common.TurnState, error) {
		if threadID != "th-1" || runTurnID != "run-1" {
			t.Fatalf("InspectTurn 参数不符: %s %s", threadID, runTurnID)
		}
		return &common.TurnState{Status: "interrupted"}, nil
	}
	var gotState *common.AgentMessage
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		gotState = state
		// 模拟 codex 续跑：root 仍是首次问答的 TurnID，run 是新的执行 ID
		state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-req-1")
		state.Input.Metadata.SetValue(messages.MetaDataTurnID, "run-2")
		state.AddNewMessage(&messages.Message{Role: messages.RoleAssistant, Content: "恢复完成"})
		out := state.BuildEvent()
		out.Type = messages.EventMessageCompleted
		out.EventID = "item-1"
		out.Message = &messages.Message{Role: messages.RoleAssistant, Content: "恢复完成"}
		state.EventHandler(out)
		return nil
	}

	host := &recoveryHost{agents: []common.IAgent{agent}}
	ext := NewSessionRecoveryExtension(store, host)
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ext.Wait()

	turn := store.TurnQueryByID(ctx, "turn-req-1")
	if turn == nil || !turn.IsCompleted || turn.Answer != "恢复完成" ||
		turn.TurnID != "turn-req-1" || turn.RunTurnID != "run-2" ||
		turn.RecoveryStatus != db.RecoveryStatusCompleted {
		t.Fatalf("恢复后 turn 不符: %+v", turn)
	}
	if gotState == nil || gotState.Input.Content != recoveryPrompt {
		t.Fatalf("恢复续跑应使用恢复提示词: %+v", gotState)
	}
	if gotState.Input.ThreadID() != "th-1" ||
		gotState.Input.Metadata.GetString(messages.MetaDataRecoveryTurnID) != "turn-req-1" {
		t.Fatalf("恢复续跑应挂回原 thread/turn: %+v", gotState.Input.Metadata)
	}

	tracked := host.trackedCalls()
	if len(tracked) != 2 || tracked[0].sessionID != "s-1" || tracked[0].agentID != "codex" ||
		tracked[1].sessionID != "s-1" || tracked[1].agentID != "" {
		t.Fatalf("恢复续跑应登记并清理 session→agent: %+v", tracked)
	}

	events := host.recordedEvents()
	if len(events) != 2 || events[0].Type != messages.EventMessageCompleted ||
		events[1].Type != messages.EventFinished {
		t.Fatalf("恢复事件不符: %+v", events)
	}
	if events[0].ChunkIndex != 1 || events[1].ChunkIndex != 2 {
		t.Fatalf("恢复事件应连续编号: %d %d", events[0].ChunkIndex, events[1].ChunkIndex)
	}
}

func TestSessionRecoveryFinalizesCompletedTurn(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	seedRecoverableTurn(t, store, "req-1")

	agent := &inspectingAgent{fakeAgent: &fakeAgent{id: "codex"}}
	agent.inspect = func(context.Context, string, string) (*common.TurnState, error) {
		return &common.TurnState{Status: "completed", Answer: "已完成"}, nil
	}
	prompted := false
	agent.promptFn = func(context.Context, *common.AgentMessage) error {
		prompted = true
		return nil
	}
	ext := NewSessionRecoveryExtension(store, &recoveryHost{agents: []common.IAgent{agent}})
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ext.Wait()

	if prompted {
		t.Fatal("app-server 上已完成的 turn 不应再续跑")
	}
	turn := store.TurnQueryByID(ctx, "turn-req-1")
	if turn == nil || !turn.IsCompleted || turn.Answer != "已完成" ||
		turn.RecoveryStatus != db.RecoveryStatusCompleted {
		t.Fatalf("已完成 turn 收尾不符: %+v", turn)
	}
}

func TestSessionRecoveryMarksFailedTurn(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	seedRecoverableTurn(t, store, "req-1")

	agent := &inspectingAgent{fakeAgent: &fakeAgent{id: "codex"}}
	agent.inspect = func(context.Context, string, string) (*common.TurnState, error) {
		return &common.TurnState{Status: "failed", Error: "模型出错"}, nil
	}
	prompted := false
	agent.promptFn = func(context.Context, *common.AgentMessage) error {
		prompted = true
		return nil
	}
	ext := NewSessionRecoveryExtension(store, &recoveryHost{agents: []common.IAgent{agent}})
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ext.Wait()

	if prompted {
		t.Fatal("失败的 turn 不应续跑")
	}
	turn := store.TurnQueryByID(ctx, "turn-req-1")
	if turn == nil || turn.RecoveryStatus != db.RecoveryStatusFailed || turn.RecoveryError != "模型出错" {
		t.Fatalf("失败 turn 记录不符: %+v", turn)
	}
}

func TestSessionRecoverySkipsActiveThread(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	seedRecoverableTurn(t, store, "req-1")

	agent := &inspectingAgent{fakeAgent: &fakeAgent{id: "codex"}}
	agent.inspect = func(context.Context, string, string) (*common.TurnState, error) {
		return &common.TurnState{Status: "inProgress", Active: true}, nil
	}
	prompted := false
	agent.promptFn = func(context.Context, *common.AgentMessage) error {
		prompted = true
		return nil
	}
	ext := NewSessionRecoveryExtension(store, &recoveryHost{agents: []common.IAgent{agent}})
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ext.Wait()

	if prompted {
		t.Fatal("仍在执行的 thread 不应自动续跑")
	}
	turn := store.TurnQueryByID(ctx, "turn-req-1")
	if turn == nil || turn.RecoveryStatus != db.RecoveryStatusRecovering ||
		!strings.Contains(turn.RecoveryError, "still active") {
		t.Fatalf("活跃 thread 应保持 recovering: %+v", turn)
	}
}

func TestSessionRecoveryExceededAttempts(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	seedRecoverableTurn(t, store, "req-1")
	if err := store.TurnRecoveryUpdate(ctx, "req-1", "run-1", db.RecoveryStatusRunning, "", 3); err != nil {
		t.Fatalf("准备 attempt 失败: %v", err)
	}

	agent := &inspectingAgent{fakeAgent: &fakeAgent{id: "codex"}}
	inspected := false
	agent.inspect = func(context.Context, string, string) (*common.TurnState, error) {
		inspected = true
		return &common.TurnState{Status: "interrupted"}, nil
	}
	ext := NewSessionRecoveryExtension(store, &recoveryHost{agents: []common.IAgent{agent}}, WithRecoveryMaxAttempts(3))
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ext.Wait()

	if inspected {
		t.Fatal("超过重试次数不应再检查/续跑")
	}
	turn := store.TurnQueryByID(ctx, "turn-req-1")
	if turn == nil || turn.RecoveryStatus != db.RecoveryStatusFailed ||
		!strings.Contains(turn.RecoveryError, "recovery attempts exceeded") {
		t.Fatalf("超限应标记失败: %+v", turn)
	}
}

func TestSessionRecoveryWaitSessionBlocksUntilDone(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	seedRecoverableTurn(t, store, "req-1")

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	releaseFn := func() { once.Do(func() { close(release) }) }
	defer releaseFn()

	agent := &inspectingAgent{fakeAgent: &fakeAgent{id: "codex"}}
	agent.inspect = func(context.Context, string, string) (*common.TurnState, error) {
		return &common.TurnState{Status: "interrupted"}, nil
	}
	agent.promptFn = func(context.Context, *common.AgentMessage) error {
		close(started)
		<-release
		return nil
	}
	ext := NewSessionRecoveryExtension(store, &recoveryHost{agents: []common.IAgent{agent}})
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("恢复续跑未开始")
	}

	// 同一 session 的普通消息应等恢复结束
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- ext.BeforePrompt(ctx, newTestState("req-2", "s-1", "新消息"), agent)
	}()
	select {
	case err := <-waitDone:
		t.Fatalf("恢复未结束时 BeforePrompt 不应返回: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	releaseFn()
	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatalf("恢复结束后 BeforePrompt 应成功: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("恢复结束后 BeforePrompt 未返回")
	}
	ext.Wait()
}
