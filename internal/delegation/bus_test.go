package delegation

import (
	"context"
	"errors"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestBusRoutesByExecutorType(t *testing.T) {
	bus := NewBus()
	exec := &fakeExecutor{result: &messages.DelegationResult{TaskID: "task-1"}}
	if err := bus.Register(messages.ExecutorWeb, exec); err != nil {
		t.Fatalf("注册执行器失败: %v", err)
	}

	req := &messages.DelegationRequest{UserID: "u1", Content: "查订单"}
	got, err := bus.Delegate(context.Background(), req)
	if err != nil || got == nil || got.TaskID != "task-1" {
		t.Fatalf("委派路由失败: got=%+v err=%v", got, err)
	}
	if len(exec.reqs) != 1 || exec.reqs[0].Executor != messages.ExecutorWeb {
		t.Fatalf("未指定执行器时应默认路由到 web: %+v", exec.reqs)
	}

	exec.cancelHandled = true
	handled, err := bus.CancelLatest(context.Background(), "", messages.DelegationOrigin{ChatID: "chat-1"})
	if err != nil || !handled || len(exec.cancelOrigins) != 1 {
		t.Fatalf("取消路由失败: handled=%v err=%v origins=%+v", handled, err, exec.cancelOrigins)
	}
}

func TestBusRejectsDuplicateAndMissingExecutor(t *testing.T) {
	bus := NewBus()
	if err := bus.Register(messages.ExecutorWeb, &fakeExecutor{}); err != nil {
		t.Fatalf("首次注册失败: %v", err)
	}
	if err := bus.Register(messages.ExecutorWeb, &fakeExecutor{}); err == nil {
		t.Fatal("重复注册应失败")
	}

	_, err := bus.Delegate(context.Background(), &messages.DelegationRequest{
		Executor: messages.ExecutorType("rpa"),
		Content:  "x",
	})
	if !errors.Is(err, messages.ErrExecutorUnavailable) {
		t.Fatalf("未注册执行器应返回 ErrExecutorUnavailable，实际 %v", err)
	}
}
