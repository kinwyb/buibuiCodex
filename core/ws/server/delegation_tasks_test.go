package server

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type fakeDelegationTasks struct {
	active map[string]bool
}

func (f *fakeDelegationTasks) HasActiveTask(userID string) bool {
	return f.active[userID]
}

func (f *fakeDelegationTasks) CancelLatest(context.Context, messages.DelegationOrigin) (bool, error) {
	return false, nil
}

func assertErrorCode(t *testing.T, env *protocol.Envelope, code string) {
	t.Helper()
	var body protocol.ErrorBody
	if err := env.DecodeData(&body); err != nil {
		t.Fatalf("解析错误失败: %v", err)
	}
	if body.Code != code {
		t.Fatalf("错误码应为 %s，实际 %+v", code, body)
	}
}

func TestExecutorBusyWhileTaskActive(t *testing.T) {
	s := executorTestServer(t)
	tasks := &fakeDelegationTasks{active: map[string]bool{"u1": true}}
	s.opts.DelegationTasks = tasks

	first := dial(t, s, "?token=tk&viewerID=viewer-a")
	second := dial(t, s, "?token=tk&viewerID=viewer-b")
	_ = readHello(t, first)
	_ = readHello(t, second)
	_ = sendExecutorReady(t, first, protocol.ExecutorReadyData{
		TargetID: "viewer-a", Mode: "read", UIReady: true, BridgeVersion: 1,
	})

	if err := second.WriteJSON(protocol.NewEnvelope(protocol.KindClient, protocol.TypeExecutorReady).WithData(&protocol.ExecutorReadyData{
		TargetID: "viewer-b", Mode: "read", UIReady: true, BridgeVersion: 1,
	})); err != nil {
		t.Fatalf("第二执行器 ready 失败: %v", err)
	}
	assertErrorCode(t, readEnvelope(t, second), protocol.CodeExecutorBusy)

	if err := first.WriteJSON(protocol.NewEnvelope(protocol.KindClient, protocol.TypeExecutorUnready)); err != nil {
		t.Fatalf("执行器 unready 失败: %v", err)
	}
	assertErrorCode(t, readEnvelope(t, first), protocol.CodeExecutorBusy)

	tasks.active["u1"] = false
	if err := first.WriteJSON(protocol.NewEnvelope(protocol.KindClient, protocol.TypeExecutorUnready)); err != nil {
		t.Fatalf("任务结束后 unready 失败: %v", err)
	}
	if ack := readEnvelope(t, first); ack.Type != protocol.TypeAck {
		t.Fatalf("任务结束后应允许 unready，实际 %s", ack.Type)
	}
}
