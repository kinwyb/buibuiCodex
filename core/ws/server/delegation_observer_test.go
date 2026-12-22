package server

import (
	"sync"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common"
)

type revokedObserverCall struct {
	userID   string
	targetID string
}

type recordingDelegationObserver struct {
	mu      sync.Mutex
	revoked []revokedObserverCall
}

func (o *recordingDelegationObserver) ExecutorRevoked(userID, targetID string) {
	o.mu.Lock()
	o.revoked = append(o.revoked, revokedObserverCall{userID: userID, targetID: targetID})
	o.mu.Unlock()
}

func (o *recordingDelegationObserver) revokedCalls() []revokedObserverCall {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]revokedObserverCall(nil), o.revoked...)
}

func delegationObserverTestServer(t *testing.T, observer DelegationObserver) (*Server, *common.MessageBus) {
	t.Helper()
	msgBus := common.NewMessageBus(16)
	t.Cleanup(func() { _ = msgBus.Close() })
	return New(Options{
		Config:             &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Delegation:         &config.DelegationConfig{Enabled: true},
		Bus:                msgBus,
		Channel:            "ws",
		DelegationObserver: observer,
		Authenticator: func(string) (string, string, bool) {
			return "u1", "", true
		},
	}), msgBus
}

func TestDelegationObserverExecutorRevoked(t *testing.T) {
	obs := &recordingDelegationObserver{}
	s, _ := delegationObserverTestServer(t, obs)

	first := dial(t, s, "?token=tk&viewerID=viewer-a")
	_ = readHello(t, first)
	_ = sendExecutorReady(t, first, protocol.ExecutorReadyData{
		TargetID: "viewer-a", Mode: "read", UIReady: true, BridgeVersion: 1,
	})
	if calls := obs.revokedCalls(); len(calls) != 0 {
		t.Fatalf("首个执行器不应触发 ExecutorRevoked: %+v", calls)
	}

	second := dial(t, s, "?token=tk&viewerID=viewer-b")
	_ = readHello(t, second)
	_ = sendExecutorReady(t, second, protocol.ExecutorReadyData{
		TargetID: "viewer-b", Mode: "read", UIReady: true, BridgeVersion: 1,
	})
	calls := obs.revokedCalls()
	if len(calls) != 1 || calls[0].userID != "u1" || calls[0].targetID != "viewer-a" {
		t.Fatalf("ExecutorRevoked calls = %+v", calls)
	}

	_ = sendExecutorReady(t, second, protocol.ExecutorReadyData{
		TargetID: "viewer-b", Mode: "read", UIReady: true, BridgeVersion: 1,
	})
	if calls := obs.revokedCalls(); len(calls) != 1 {
		t.Fatalf("同连接重新 ready 不应触发 ExecutorRevoked: %+v", calls)
	}

	reconnected := dial(t, s, "?token=tk&viewerID=viewer-b")
	_ = readHello(t, reconnected)
	_ = sendExecutorReady(t, reconnected, protocol.ExecutorReadyData{
		TargetID: "viewer-b", Mode: "read", UIReady: true, BridgeVersion: 1,
	})
	if calls := obs.revokedCalls(); len(calls) != 1 {
		t.Fatalf("同一 target 重连不应触发 ExecutorRevoked: %+v", calls)
	}
}
