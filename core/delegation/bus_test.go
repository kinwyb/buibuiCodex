package delegation

import (
	"context"
	"errors"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type fakeExecutor struct {
	kind      messages.ExecutorType
	cancel    bool
	delegated bool
}

func (e *fakeExecutor) Delegate(_ context.Context, req messages.DelegationRequest) (*messages.DelegationResult, error) {
	e.delegated = true
	e.kind = req.Executor
	return &messages.DelegationResult{TaskID: "task-1", SessionID: "session-1"}, nil
}

func (e *fakeExecutor) CancelLatest(context.Context, messages.DelegationOrigin) (bool, error) {
	e.cancel = true
	return true, nil
}

func TestBusRoutesDefaultWebExecutor(t *testing.T) {
	bus := NewBus()
	executor := &fakeExecutor{}
	if err := bus.Register(messages.ExecutorWeb, executor); err != nil {
		t.Fatalf("注册执行器失败: %v", err)
	}

	result, err := bus.Delegate(context.Background(), messages.DelegationRequest{UserID: "u1"})
	if err != nil {
		t.Fatalf("委派失败: %v", err)
	}
	if result.TaskID != "task-1" || executor.kind != messages.ExecutorWeb || !executor.delegated {
		t.Fatalf("未路由到默认 Web 执行器: result=%+v executor=%+v", result, executor)
	}

	ok, err := bus.CancelLatest(context.Background(), messages.ExecutorWeb, messages.DelegationOrigin{ChatID: "c1"})
	if err != nil || !ok || !executor.cancel {
		t.Fatalf("取消未路由到 Web 执行器: ok=%v err=%v executor=%+v", ok, err, executor)
	}
}

func TestBusRejectsUnknownOrDuplicateExecutor(t *testing.T) {
	bus := NewBus()
	_, err := bus.Delegate(context.Background(), messages.DelegationRequest{})
	if !errors.Is(err, ErrExecutorUnavailable) {
		t.Fatalf("无执行器时应返回 ErrExecutorUnavailable: %v", err)
	}
	executor := &fakeExecutor{}
	if err := bus.Register(messages.ExecutorWeb, executor); err != nil {
		t.Fatalf("首次注册失败: %v", err)
	}
	if err := bus.Register(messages.ExecutorWeb, executor); err == nil {
		t.Fatal("重复注册应失败")
	}
}
