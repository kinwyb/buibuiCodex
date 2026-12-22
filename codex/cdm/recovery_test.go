package cdm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/codex"
	"github.com/kinwyb/buibuiCodex/codex/jsonRpc"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
	delegationtypes "github.com/kinwyb/buibuiCodex/internal/delegation"
)

const testDelegationJSON = `{"taskID":"r1","executor":"web","targetID":"twin-u1","mode":"action","origin":{"channel":"wxcom:bot","chatID":"wx-u1","senderID":"u1"}}`

type fakeDelegationRecovery struct {
	resumed        []delegationtypes.ResumeRequest
	replies        []delegationReplyRecord
	resumeErr      error
	targetOverride string
}

type delegationReplyRecord struct {
	origin  messages.DelegationOrigin
	content string
}

func (f *fakeDelegationRecovery) ResumeDelegation(_ context.Context, req delegationtypes.ResumeRequest) (messages.DelegationContext, error) {
	f.resumed = append(f.resumed, req)
	if f.resumeErr != nil {
		return messages.DelegationContext{}, f.resumeErr
	}
	d := req.Delegation
	if f.targetOverride != "" {
		d.TargetID = f.targetOverride
	}
	return d, nil
}

func (f *fakeDelegationRecovery) ReplyDelegation(_ context.Context, origin messages.DelegationOrigin, content string) error {
	f.replies = append(f.replies, delegationReplyRecord{origin: origin, content: content})
	return nil
}

func seedDelegationRecoveryTurn(t *testing.T, store db.ISession, delegation string) db.SessionTurn {
	t.Helper()
	ctx := context.Background()
	if err := store.SessionSave(ctx, &db.Session{SessionID: "s1", Channel: "ws", AccountID: "u1", ChatID: "twin-twin-u1", UserID: "u1"}); err != nil {
		t.Fatalf("保存 session 失败: %v", err)
	}
	if err := store.ThreadSave(ctx, &db.SessionThread{ThreadID: "t1", SessionID: "s1", Agent: "codex"}); err != nil {
		t.Fatalf("保存 thread 失败: %v", err)
	}
	if err := store.RequestSave(ctx, "s1", "r1", "原始问题", "codex", "wxcom:bot", "bot", delegation); err != nil {
		t.Fatalf("保存请求失败: %v", err)
	}
	row := db.SessionTurn{
		ReqID:          "r1",
		TurnID:         "logical-1",
		RunTurnID:      "run-1",
		ThreadID:       "t1",
		SessionID:      "s1",
		Agent:          "codex",
		RecoveryStatus: db.RecoveryStatusRunning,
	}
	if err := store.TurnSave(ctx, &row); err != nil {
		t.Fatalf("保存 turn 失败: %v", err)
	}
	list, err := store.TurnList(ctx, db.TurnQuery{SessionID: "s1"})
	if err != nil || len(list) != 1 {
		t.Fatalf("查询恢复 turn 失败: %v %+v", err, list)
	}
	return list[0]
}

func seedRecoveryTurn(t *testing.T, store db.ISession) db.SessionTurn {
	t.Helper()
	ctx := context.Background()
	if err := store.SessionSave(ctx, &db.Session{SessionID: "s1", Channel: "ws", ChatID: "chat"}); err != nil {
		t.Fatalf("保存 session 失败: %v", err)
	}
	if err := store.ThreadSave(ctx, &db.SessionThread{ThreadID: "t1", SessionID: "s1", Agent: "codex"}); err != nil {
		t.Fatalf("保存 thread 失败: %v", err)
	}
	if err := store.RequestSave(ctx, "s1", "r1", "原始问题", "codex", "", "", ""); err != nil {
		t.Fatalf("保存请求失败: %v", err)
	}
	row := db.SessionTurn{
		ReqID:          "r1",
		TurnID:         "logical-1",
		RunTurnID:      "run-1",
		ThreadID:       "t1",
		SessionID:      "s1",
		Agent:          "codex",
		RecoveryStatus: db.RecoveryStatusRunning,
	}
	if err := store.TurnSave(ctx, &row); err != nil {
		t.Fatalf("保存 turn 失败: %v", err)
	}
	return row
}

func TestTurnRecoveryFinalizesCompletedRunWithoutContinuation(t *testing.T) {
	store := newReconcileTestStore(t)
	row := seedRecoveryTurn(t, store)
	agent := NewAgent(nil, 0)
	agent.cfg = nil
	r := newTurnRecovery(agent, store)
	r.resumeThread = func(context.Context, string) (*codex.Thread, *jsonRpc.Thread, error) {
		return nil, &jsonRpc.Thread{
			ID: "t1",
			Turns: []jsonRpc.Turn{{
				TurnID: "run-1",
				Status: "completed",
				Items: []jsonRpc.ThreadItem{
					json.RawMessage(`{"type":"agentMessage","text":"已完成回答"}`),
				},
			}},
		}, nil
	}
	r.reconcileRun = func(context.Context, string, string, string) (bool, error) { return true, nil }

	r.recoverOne(row)

	got := store.TurnQueryByID(context.Background(), "logical-1")
	if got == nil || !got.IsCompleted || got.Answer != "已完成回答" || got.RecoveryStatus != db.RecoveryStatusCompleted {
		t.Fatalf("已完成 run 应直接收敛，不应继续执行: %+v", got)
	}
}

func TestTurnRecoveryMarksFailedRunWithoutContinuation(t *testing.T) {
	store := newReconcileTestStore(t)
	row := seedRecoveryTurn(t, store)
	agent := NewAgent(nil, 0)
	r := newTurnRecovery(agent, store)
	r.resumeThread = func(context.Context, string) (*codex.Thread, *jsonRpc.Thread, error) {
		return nil, &jsonRpc.Thread{
			ID: "t1",
			Turns: []jsonRpc.Turn{{
				TurnID: "run-1",
				Status: "failed",
				Error:  &jsonRpc.CodexError{Message: "模型失败"},
			}},
		}, nil
	}
	r.reconcileRun = func(context.Context, string, string, string) (bool, error) { return true, nil }

	r.recoverOne(row)

	got := store.TurnQueryByID(context.Background(), "logical-1")
	if got == nil {
		t.Fatal("应保留原逻辑 turn")
	}
	if got.RecoveryStatus != db.RecoveryStatusFailed || got.RecoveryError != "模型失败" {
		t.Fatalf("失败 run 不应自动重跑: %+v", got)
	}
}

func TestTurnRecoveryStartsContinuationForInterruptedRun(t *testing.T) {
	store := newReconcileTestStore(t)
	row := seedRecoveryTurn(t, store)
	agent := NewAgent(nil, 0)
	r := newTurnRecovery(agent, store)
	r.resumeThread = func(context.Context, string) (*codex.Thread, *jsonRpc.Thread, error) {
		return nil, &jsonRpc.Thread{
			ID: "t1",
			Turns: []jsonRpc.Turn{{
				TurnID: "run-1",
				Status: "interrupted",
			}},
		}, nil
	}
	reconciled := false
	r.reconcileRun = func(_ context.Context, threadID, logicalTurnID, runTurnID string) (bool, error) {
		reconciled = true
		if threadID != "t1" || logicalTurnID != "logical-1" || runTurnID != "run-1" {
			t.Fatalf("旧 run 补全参数不符: %s %s %s", threadID, logicalTurnID, runTurnID)
		}
		return true, nil
	}
	continued := false
	r.continueTurn = func(got db.SessionTurn, _ *codex.Thread, attempt int) {
		continued = true
		if got.TurnID != "logical-1" || attempt != 1 {
			t.Fatalf("恢复 continuation 参数不符: %+v attempt=%d", got, attempt)
		}
	}

	r.recoverOne(row)

	if !reconciled || !continued {
		t.Fatalf("interrupted run 应先补全旧事件再启动 continuation: reconciled=%v continued=%v", reconciled, continued)
	}
}

func TestTurnRecoverySessionWaitIsReleased(t *testing.T) {
	r := newTurnRecovery(&Agent{}, nil)
	ch := r.markSession("s1")
	waitDone := make(chan struct{})
	go func() {
		_ = r.WaitSession(context.Background(), "s1")
		close(waitDone)
	}()
	select {
	case <-waitDone:
		t.Fatal("恢复未完成时不应放行")
	case <-time.After(20 * time.Millisecond):
	}
	r.clearSession("s1", ch)
	select {
	case <-waitDone:
	case <-time.After(time.Second):
		t.Fatal("恢复完成后应放行")
	}
}

func TestTurnRecoveryRestoresDelegationContext(t *testing.T) {
	store := newReconcileTestStore(t)
	row := seedDelegationRecoveryTurn(t, store, testDelegationJSON)
	agent := NewAgent(&config.AgentConfig{Name: "codex"}, 0)
	r := newTurnRecovery(agent, store)

	state := r.buildState(row)
	d := state.Input.Delegation
	if d == nil {
		t.Fatal("恢复时应还原数字分身委派上下文")
	}
	if d.TaskID != "r1" || d.TargetID != "twin-u1" || d.Mode != messages.DelegationModeAction {
		t.Fatalf("委派上下文还原不正确: %+v", d)
	}
	if d.Origin.Channel != "wxcom:bot" || d.Origin.ChatID != "wx-u1" || state.Input.Sender.AccountID != "u1" {
		t.Fatalf("来源或用户还原不正确: delegation=%+v account=%q", d.Origin, state.Input.Sender.AccountID)
	}
}

func TestTurnRecoveryResumesDelegation(t *testing.T) {
	store := newReconcileTestStore(t)
	row := seedDelegationRecoveryTurn(t, store, testDelegationJSON)
	agent := NewAgent(&config.AgentConfig{Name: "codex"}, 0)
	r := newTurnRecovery(agent, store)
	rec := &fakeDelegationRecovery{targetOverride: "viewer-employee"}
	r.SetDelegationRecovery(rec)

	state := r.buildState(row)
	if err := r.resumeDelegation(state, row); err != nil {
		t.Fatalf("resumeDelegation error = %v", err)
	}
	if len(rec.resumed) != 1 {
		t.Fatalf("ResumeDelegation calls = %d, want 1", len(rec.resumed))
	}
	got := rec.resumed[0]
	if got.ReqID != "r1" || got.SessionID != "s1" || got.UserID != "u1" || got.Delegation.TargetID != "twin-u1" {
		t.Fatalf("ResumeDelegation 参数不正确: %+v", got)
	}
	if state.Input.Delegation == nil || state.Input.Delegation.TargetID != "viewer-employee" {
		t.Fatalf("应使用恢复返回的实际执行器目标: %+v", state.Input.Delegation)
	}
}

func TestTurnRecoveryDelegationResumeFailureReplies(t *testing.T) {
	store := newReconcileTestStore(t)
	row := seedDelegationRecoveryTurn(t, store, testDelegationJSON)
	agent := NewAgent(&config.AgentConfig{Name: "codex"}, 0)
	r := newTurnRecovery(agent, store)
	rec := &fakeDelegationRecovery{resumeErr: errors.New("runner down")}
	r.SetDelegationRecovery(rec)

	state := r.buildState(row)
	err := r.resumeDelegation(state, row)
	if err == nil {
		t.Fatal("ResumeDelegation 失败应返回错误")
	}
	r.failRecovery(row, err, 1)

	got := store.TurnQueryByID(context.Background(), "logical-1")
	if got == nil || got.RecoveryStatus != db.RecoveryStatusFailed {
		t.Fatalf("恢复失败状态未写入: %+v", got)
	}
	if len(rec.replies) != 1 {
		t.Fatalf("应回发一次失败消息，实际 %d", len(rec.replies))
	}
	if rec.replies[0].origin.Channel != "wxcom:bot" || rec.replies[0].origin.ChatID != "wx-u1" || !strings.Contains(rec.replies[0].content, "runner down") {
		t.Fatalf("失败回发不正确: %+v", rec.replies[0])
	}
}

func TestTurnRecoveryFinalizeCompletedDelegationReplies(t *testing.T) {
	store := newReconcileTestStore(t)
	row := seedDelegationRecoveryTurn(t, store, testDelegationJSON)
	agent := NewAgent(&config.AgentConfig{Name: "codex"}, 0)
	r := newTurnRecovery(agent, store)
	rec := &fakeDelegationRecovery{}
	r.SetDelegationRecovery(rec)
	r.reconcileRun = func(context.Context, string, string, string) (bool, error) { return true, nil }

	turn := &jsonRpc.Turn{
		TurnID: "run-1",
		Status: "completed",
		Items:  []jsonRpc.ThreadItem{json.RawMessage(`{"type":"agentMessage","text":"已完成回答"}`)},
	}
	r.finalizeWithoutContinuation(row, "logical-1", "run-1", turn)

	if len(rec.replies) != 1 || rec.replies[0].content != "已完成回答" {
		t.Fatalf("已完成但未回发的数字分身任务应补发答案: %+v", rec.replies)
	}
	if rec.replies[0].origin.ChatID != "wx-u1" {
		t.Fatalf("补发渠道不正确: %+v", rec.replies[0].origin)
	}
}

func TestTurnRecoveryGateBlocksScan(t *testing.T) {
	store := newReconcileTestStore(t)
	agent := NewAgent(&config.AgentConfig{Name: "codex"}, 0)
	r := newTurnRecovery(agent, store)
	gate := make(chan struct{})
	r.SetGate(gate)
	r.Start()
	defer r.Stop()

	waitDone := make(chan struct{})
	go func() {
		_ = r.WaitSession(context.Background(), "s1")
		close(waitDone)
	}()
	select {
	case <-waitDone:
		t.Fatal("gate 未放行前不应开始恢复扫描")
	case <-time.After(30 * time.Millisecond):
	}
	close(gate)
	select {
	case <-waitDone:
	case <-time.After(time.Second):
		t.Fatal("gate 放行后应完成扫描并放行等待")
	}
}
