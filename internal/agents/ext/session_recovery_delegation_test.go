package ext

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
	"github.com/kinwyb/buibuiCodex/internal/delegation"
)

type fakeDelegationRecovery struct {
	mu          sync.Mutex
	resumeReqs  []delegation.ResumeRequest
	replies     []string
	replyOrigin []messages.DelegationOrigin
	updated     messages.DelegationContext
	resumeErr   error
}

func (f *fakeDelegationRecovery) ResumeDelegation(_ context.Context, req delegation.ResumeRequest) (messages.DelegationContext, error) {
	f.mu.Lock()
	f.resumeReqs = append(f.resumeReqs, req)
	f.mu.Unlock()
	if f.resumeErr != nil {
		return messages.DelegationContext{}, f.resumeErr
	}
	return f.updated, nil
}

func (f *fakeDelegationRecovery) ReplyDelegation(_ context.Context, origin messages.DelegationOrigin, content string) error {
	f.mu.Lock()
	f.replyOrigin = append(f.replyOrigin, origin)
	f.replies = append(f.replies, content)
	f.mu.Unlock()
	return nil
}

func (f *fakeDelegationRecovery) recorded() ([]delegation.ResumeRequest, []messages.DelegationOrigin, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]delegation.ResumeRequest(nil), f.resumeReqs...),
		append([]messages.DelegationOrigin(nil), f.replyOrigin...),
		append([]string(nil), f.replies...)
}

type fakeTurnReconciler struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeTurnReconciler) ReconcileTurn(_ context.Context, agent common.IAgent, threadID, logicalTurnID, runTurnID string) {
	f.mu.Lock()
	f.calls = append(f.calls, agent.AgentID()+"/"+threadID+"/"+logicalTurnID+"/"+runTurnID)
	f.mu.Unlock()
}

func (f *fakeTurnReconciler) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func delegationContext() messages.DelegationContext {
	return messages.DelegationContext{
		TaskID:   "task-1",
		Executor: messages.ExecutorWeb,
		TargetID: "viewer-1",
		Mode:     messages.DelegationModeRead,
		Origin: &messages.DelegationOrigin{
			Channel:  "wxcom:work",
			ChatID:   "chat-1",
			SenderID: "u1",
		},
	}
}

func seedDelegationRecoverableTurn(t *testing.T, store db.ISession, reqID string) {
	t.Helper()
	ctx := context.Background()
	if err := store.SessionSave(ctx, &db.Session{
		SessionID: "s-1", Channel: "wxcom:work", AccountID: "web-u1", ChatID: "chat-1", UserID: "u1",
	}); err != nil {
		t.Fatalf("保存会话失败: %v", err)
	}
	raw, err := json.Marshal(delegationContext())
	if err != nil {
		t.Fatalf("序列化委派上下文失败: %v", err)
	}
	if err := store.RequestSave(ctx, "s-1", reqID, "查订单", "codex", "wxcom:work", "acc", string(raw)); err != nil {
		t.Fatalf("保存请求失败: %v", err)
	}
	if err := store.TurnSave(ctx, &db.SessionTurn{
		ReqID: reqID, TurnID: "turn-" + reqID, RunTurnID: "run-1", ThreadID: "th-1",
	}); err != nil {
		t.Fatalf("保存 turn 失败: %v", err)
	}
}

func TestSessionRecoveryResumesDelegationBeforeContinuation(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	seedDelegationRecoverableTurn(t, store, "req-1")

	agent := &inspectingAgent{fakeAgent: &fakeAgent{id: "codex"}}
	agent.inspect = func(context.Context, string, string) (*common.TurnState, error) {
		return &common.TurnState{Status: "interrupted"}, nil
	}
	var gotDelegation *messages.DelegationContext
	agent.promptFn = func(_ context.Context, state *common.AgentMessage) error {
		gotDelegation = state.Input.Delegation
		state.AddNewMessage(&messages.Message{Role: messages.RoleAssistant, Content: "恢复完成"})
		return nil
	}
	rec := &fakeDelegationRecovery{updated: messages.DelegationContext{
		TaskID:   "task-1",
		Executor: messages.ExecutorWeb,
		TargetID: "viewer-2",
		Mode:     messages.DelegationModeRead,
		Origin:   &messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "chat-1", SenderID: "u1"},
	}}
	ext := NewSessionRecoveryExtension(store, &recoveryHost{agents: []common.IAgent{agent}},
		WithDelegationRecovery(rec))
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ext.Wait()

	resumeReqs, _, replies := rec.recorded()
	if len(resumeReqs) != 1 {
		t.Fatalf("恢复续跑前应恢复数字分身执行器，实际调用 %d 次", len(resumeReqs))
	}
	req := resumeReqs[0]
	if req.ReqID != "req-1" || req.SessionID != "s-1" || req.UserID != "web-u1" ||
		req.Delegation.TargetID != "viewer-1" {
		t.Fatalf("恢复请求参数不符: %+v", req)
	}
	if gotDelegation == nil || gotDelegation.TargetID != "viewer-2" {
		t.Fatalf("恢复续跑应使用执行器更新后的目标: %+v", gotDelegation)
	}
	if len(replies) != 0 {
		t.Fatalf("续跑成功由 finished 事件驱动回发，不应直接回复: %v", replies)
	}
	turn := store.TurnQueryByID(ctx, "turn-req-1")
	if turn == nil || !turn.IsCompleted || turn.Answer != "恢复完成" ||
		turn.RecoveryStatus != db.RecoveryStatusCompleted {
		t.Fatalf("恢复后 turn 不符: %+v", turn)
	}
}

func TestSessionRecoveryFinalizesCompletedDelegationReply(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	seedDelegationRecoverableTurn(t, store, "req-1")

	agent := &inspectingAgent{fakeAgent: &fakeAgent{id: "codex"}}
	agent.inspect = func(context.Context, string, string) (*common.TurnState, error) {
		return &common.TurnState{Status: "completed", Answer: "已查到订单"}, nil
	}
	prompted := false
	agent.promptFn = func(context.Context, *common.AgentMessage) error {
		prompted = true
		return nil
	}
	rec := &fakeDelegationRecovery{}
	ext := NewSessionRecoveryExtension(store, &recoveryHost{agents: []common.IAgent{agent}},
		WithDelegationRecovery(rec))
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ext.Wait()

	if prompted {
		t.Fatal("app-server 已完成的 turn 不应续跑")
	}
	_, origins, replies := rec.recorded()
	if len(replies) != 1 || replies[0] != "已查到订单" || origins[0].Channel != "wxcom:work" {
		t.Fatalf("已完成委派任务应补发答案: origins=%+v replies=%v", origins, replies)
	}
}

func TestSessionRecoveryFailedDelegationReplies(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	seedDelegationRecoverableTurn(t, store, "req-1")

	agent := &inspectingAgent{fakeAgent: &fakeAgent{id: "codex"}}
	agent.inspect = func(context.Context, string, string) (*common.TurnState, error) {
		return &common.TurnState{Status: "failed", Error: "模型出错"}, nil
	}
	rec := &fakeDelegationRecovery{}
	ext := NewSessionRecoveryExtension(store, &recoveryHost{agents: []common.IAgent{agent}},
		WithDelegationRecovery(rec))
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ext.Wait()

	_, _, replies := rec.recorded()
	if len(replies) != 1 || replies[0] != "数字分身任务恢复失败：模型出错" {
		t.Fatalf("恢复失败应回发失败原因: %v", replies)
	}
}

func TestSessionRecoveryResumeDelegationErrorFails(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	seedDelegationRecoverableTurn(t, store, "req-1")

	agent := &inspectingAgent{fakeAgent: &fakeAgent{id: "codex"}}
	agent.inspect = func(context.Context, string, string) (*common.TurnState, error) {
		return &common.TurnState{Status: "interrupted"}, nil
	}
	prompted := false
	agent.promptFn = func(context.Context, *common.AgentMessage) error {
		prompted = true
		return nil
	}
	rec := &fakeDelegationRecovery{resumeErr: errors.New("runner down")}
	ext := NewSessionRecoveryExtension(store, &recoveryHost{agents: []common.IAgent{agent}},
		WithDelegationRecovery(rec))
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ext.Wait()

	if prompted {
		t.Fatal("数字分身执行器恢复失败时不应继续执行 turn")
	}
	turn := store.TurnQueryByID(ctx, "turn-req-1")
	if turn == nil || turn.RecoveryStatus != db.RecoveryStatusFailed ||
		!strings.Contains(turn.RecoveryError, "runner down") {
		t.Fatalf("执行器恢复失败应标记失败: %+v", turn)
	}
	_, _, replies := rec.recorded()
	if len(replies) != 1 || !strings.Contains(replies[0], "恢复数字分身执行器失败") {
		t.Fatalf("执行器恢复失败应回发原因: %v", replies)
	}
}

func TestSessionRecoveryReconcilesBeforeContinue(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	seedRecoverableTurn(t, store, "req-1")

	agent := &inspectingAgent{fakeAgent: &fakeAgent{id: "codex"}}
	agent.inspect = func(context.Context, string, string) (*common.TurnState, error) {
		return &common.TurnState{Status: "interrupted"}, nil
	}
	reconciler := &fakeTurnReconciler{}
	agent.promptFn = func(context.Context, *common.AgentMessage) error {
		if calls := reconciler.recorded(); len(calls) != 1 {
			t.Fatalf("恢复续跑前应先对账旧 run 事件: %v", calls)
		}
		return nil
	}
	ext := NewSessionRecoveryExtension(store, &recoveryHost{agents: []common.IAgent{agent}},
		WithTurnReconciler(reconciler))
	if err := ext.Start(ctx); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ext.Wait()

	calls := reconciler.recorded()
	if len(calls) != 2 || calls[0] != "codex/th-1/turn-req-1/run-1" || calls[1] != "codex/th-1/turn-req-1/run-1" {
		t.Fatalf("续跑前后都应触发对账: %v", calls)
	}
}
