package ext

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

type agentProvider []common.IAgent

func (p agentProvider) Agents() []common.IAgent { return p }

type snapshotAgent struct {
	*fakeAgent

	mu       sync.Mutex
	snapshot *common.TurnSnapshot
	err      error
	calls    []string
}

func (a *snapshotAgent) ReadTurnSnapshot(_ context.Context, threadID, turnID string) (*common.TurnSnapshot, error) {
	a.mu.Lock()
	a.calls = append(a.calls, threadID+"/"+turnID)
	a.mu.Unlock()
	return a.snapshot, a.err
}

func (a *snapshotAgent) snapshotCalls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.calls...)
}

func seedReconcileTurn(t *testing.T, store db.ISession, reqID, runTurnID string) {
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
		ReqID: reqID, TurnID: "turn-" + reqID, RunTurnID: runTurnID, ThreadID: "th-1", SessionID: "s-1", Agent: "codex",
	}); err != nil {
		t.Fatalf("保存 turn 失败: %v", err)
	}
}

func seedRawItemEvent(t *testing.T, store db.ISession, threadID, turnID, runTurnID, method, itemID, itemJSON string) {
	t.Helper()
	raw := fmt.Sprintf(`{"threadId":%q,"turnId":%q,"item":%s}`, threadID, runTurnID, itemJSON)
	if err := store.TurnEventUpsert(context.Background(), &db.TurnEvent{
		ID:         stableLifecycleEventID(runTurnID, itemID, method),
		ThreadID:   threadID,
		TurnID:     turnID,
		RunTurnID:  runTurnID,
		Type:       "notification",
		Method:     method,
		RawData:    raw,
		CreateTime: time.Now(),
	}); err != nil {
		t.Fatalf("保存事件失败: %v", err)
	}
}

func completedRows(t *testing.T, store db.ISession, runTurnID string) []db.TurnEvent {
	t.Helper()
	rows, err := store.TurnEventList(context.Background(), db.TurnEventQuery{
		RunTurnIDs: []string{runTurnID},
		Methods:    []string{"item/completed"},
		Limit:      -1,
	})
	if err != nil {
		t.Fatalf("查询事件失败: %v", err)
	}
	return rows
}

func itemOfRaw(t *testing.T, raw string) map[string]any {
	t.Helper()
	var payload struct {
		Item map[string]any `json:"item"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("解析原始 payload 失败: %v", err)
	}
	return payload.Item
}

func TestEventReconcileRepairsOpenItemFromAppServer(t *testing.T) {
	store := newTestSessionDB(t)
	seedReconcileTurn(t, store, "req-1", "tu-1")
	seedRawItemEvent(t, store, "th-1", "turn-req-1", "tu-1", "item/started", "item-1",
		`{"id":"item-1","type":"agentMessage","text":""}`)

	agent := &snapshotAgent{
		fakeAgent: &fakeAgent{id: "codex"},
		snapshot: &common.TurnSnapshot{
			Status: "completed",
			Items: []json.RawMessage{
				json.RawMessage(`{"id":"item-1","type":"agentMessage","text":"app-server 完整回答"}`),
			},
		},
	}
	ext := NewEventReconcileExtension(store, agentProvider{agent})
	ext.ReconcileTurn(context.Background(), agent, "th-1", "turn-req-1", "tu-1")

	calls := agent.snapshotCalls()
	if len(calls) != 1 || calls[0] != "th-1/tu-1" {
		t.Fatalf("应按实际 run turn 回读 app-server: %v", calls)
	}
	rows := completedRows(t, store, "tu-1")
	if len(rows) != 1 {
		t.Fatalf("应补写一条 completed 事件，实际 %d", len(rows))
	}
	row := rows[0]
	if row.Type != "notification" || row.Method != "item/completed" ||
		row.ThreadID != "th-1" || row.TurnID != "turn-req-1" || row.RunTurnID != "tu-1" {
		t.Fatalf("补写事件应保持旧链路语义: %+v", row)
	}
	if row.ID != stableLifecycleEventID("tu-1", "item-1", "item/completed") {
		t.Fatalf("completed 事件 ID 不符: %s", row.ID)
	}
	item := itemOfRaw(t, row.RawData)
	if item["id"] != "item-1" || item["text"] != "app-server 完整回答" {
		t.Fatalf("补写 item 载荷不符: %+v", item)
	}

	open, err := store.TurnEventOpenTurns(context.Background(), time.Now().Add(-time.Minute), 10)
	if err != nil || len(open) != 0 {
		t.Fatalf("补全后不应再有未收敛轮次: %+v err=%v", open, err)
	}
}

func TestEventReconcileSynthesizesReasoningWhenItemMissing(t *testing.T) {
	store := newTestSessionDB(t)
	seedReconcileTurn(t, store, "req-1", "tu-1")
	seedRawItemEvent(t, store, "th-1", "turn-req-1", "tu-1", "item/started", "reason-1",
		`{"id":"reason-1","type":"reasoning","startedAtMs":100}`)

	agent := &snapshotAgent{
		fakeAgent: &fakeAgent{id: "codex"},
		snapshot:  &common.TurnSnapshot{Status: "interrupted"},
	}
	ext := NewEventReconcileExtension(store, agentProvider{agent})
	ext.ReconcileTurn(context.Background(), agent, "th-1", "turn-req-1", "tu-1")

	rows := completedRows(t, store, "tu-1")
	if len(rows) != 1 {
		t.Fatalf("app-server 缺 reasoning 时应收尾补全: %+v", rows)
	}
	item := itemOfRaw(t, rows[0].RawData)
	if item["type"] != "reasoning" || item["completedAtMs"] == nil {
		t.Fatalf("reasoning 终态载荷不符: %+v", item)
	}
}

func TestEventReconcileWaitsWhileTurnInProgress(t *testing.T) {
	store := newTestSessionDB(t)
	seedReconcileTurn(t, store, "req-1", "tu-1")
	seedRawItemEvent(t, store, "th-1", "turn-req-1", "tu-1", "item/started", "item-1",
		`{"id":"item-1","type":"agentMessage","text":""}`)

	agent := &snapshotAgent{
		fakeAgent: &fakeAgent{id: "codex"},
		snapshot:  &common.TurnSnapshot{Status: "inProgress"},
	}
	ext := NewEventReconcileExtension(store, agentProvider{agent})
	outcomes := ext.processThreadJob(context.Background(), "th-1",
		[]string{"tu-1"}, map[string]string{"tu-1": "turn-req-1"})
	outcome := outcomes["tu-1"]
	if outcome.done || outcome.err != nil || outcome.open != 1 {
		t.Fatalf("运行中的 turn 应等待后续重试: %+v", outcome)
	}
	if rows := completedRows(t, store, "tu-1"); len(rows) != 0 {
		t.Fatalf("运行中的 turn 不应补写 completed: %+v", rows)
	}
}

func TestEventReconcileNormalizesFailedItem(t *testing.T) {
	store := newTestSessionDB(t)
	seedReconcileTurn(t, store, "req-1", "tu-1")
	seedRawItemEvent(t, store, "th-1", "turn-req-1", "tu-1", "item/started", "cmd-1",
		`{"id":"cmd-1","type":"commandExecution","command":"ls","status":"inProgress"}`)

	agent := &snapshotAgent{
		fakeAgent: &fakeAgent{id: "codex"},
		snapshot: &common.TurnSnapshot{
			Status: "failed",
			Items: []json.RawMessage{
				json.RawMessage(`{"id":"cmd-1","type":"commandExecution","command":"ls","status":"inProgress"}`),
			},
		},
	}
	ext := NewEventReconcileExtension(store, agentProvider{agent})
	ext.ReconcileTurn(context.Background(), agent, "th-1", "turn-req-1", "tu-1")

	rows := completedRows(t, store, "tu-1")
	if len(rows) != 1 {
		t.Fatalf("失败 turn 的 inProgress item 应收敛: %+v", rows)
	}
	if item := itemOfRaw(t, rows[0].RawData); item["status"] != "failed" {
		t.Fatalf("失败 turn 的 item 状态应归一为 failed: %+v", item)
	}
}

func TestEventReconcileScanRepairsOpenTurnOnStart(t *testing.T) {
	store := newTestSessionDB(t)
	seedReconcileTurn(t, store, "req-1", "tu-1")
	seedRawItemEvent(t, store, "th-1", "turn-req-1", "tu-1", "item/started", "item-1",
		`{"id":"item-1","type":"agentMessage","text":""}`)

	agent := &snapshotAgent{
		fakeAgent: &fakeAgent{id: "codex"},
		snapshot: &common.TurnSnapshot{
			Status: "completed",
			Items: []json.RawMessage{
				json.RawMessage(`{"id":"item-1","type":"agentMessage","text":"重启后补全"}`),
			},
		},
	}
	ext := NewEventReconcileExtension(store, agentProvider{agent})
	ext.interval = 5 * time.Millisecond
	ext.debounce = 0
	ext.maxAge = time.Second
	if err := ext.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer func() {
		ext.BeginStop()
		ext.Wait()
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		rows := completedRows(t, store, "tu-1")
		if len(rows) == 1 && strings.Contains(rows[0].RawData, "重启后补全") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("启动扫描未补全 open turn")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEventReconcileAfterPromptEnqueuesTurn(t *testing.T) {
	store := newTestSessionDB(t)
	agent := &snapshotAgent{fakeAgent: &fakeAgent{id: "codex"}}
	ext := NewEventReconcileExtension(store, agentProvider{agent})
	ext.interval = time.Hour
	ext.debounce = time.Hour
	if err := ext.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	defer func() {
		ext.BeginStop()
		ext.Wait()
	}()

	state := newTestState("req-1", "s-1", "你好")
	state.Input.Metadata.SetThreadID("th-1")
	state.Input.Metadata.SetValue(messages.MetaDataRootTurnID, "turn-1")
	state.Input.Metadata.SetValue(messages.MetaDataTurnID, "tu-1")
	ext.AfterPrompt(context.Background(), state, agent, nil)

	ext.mu.Lock()
	job := ext.jobs["th-1"]
	var got *reconcileTurnState
	if job != nil {
		got = job.turns["tu-1"]
	}
	ext.mu.Unlock()
	if got == nil || got.logicalTurnID != "turn-1" || got.runTurnID != "tu-1" {
		t.Fatalf("AfterPrompt 应把本轮加入对账队列: %+v", got)
	}
}
