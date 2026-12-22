package server

import (
	"context"
	"sync"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/ws/conn"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type revokedObserverCall struct {
	userID   string
	targetID string
}

type recordingDelegationObserver struct {
	mu      sync.Mutex
	started []string
	ended   []string
	revoked []revokedObserverCall
}

func (o *recordingDelegationObserver) TaskStarted(userID string) {
	o.mu.Lock()
	o.started = append(o.started, userID)
	o.mu.Unlock()
}

func (o *recordingDelegationObserver) TaskEnded(userID string) {
	o.mu.Lock()
	o.ended = append(o.ended, userID)
	o.mu.Unlock()
}

func (o *recordingDelegationObserver) ExecutorRevoked(userID, targetID string) {
	o.mu.Lock()
	o.revoked = append(o.revoked, revokedObserverCall{userID: userID, targetID: targetID})
	o.mu.Unlock()
}

func (o *recordingDelegationObserver) counts() (started, ended int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.started), len(o.ended)
}

func (o *recordingDelegationObserver) revokedCalls() []revokedObserverCall {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]revokedObserverCall(nil), o.revoked...)
}

func delegationObserverTestServer(t *testing.T, observer DelegationObserver) (*Server, *bus.MessageBus) {
	t.Helper()
	msgBus := bus.NewMessageBus(16)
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

func addTestActiveExecutor(s *Server, userID, targetID string) {
	c := conn.NewClient(conn.Config{SendBuffer: 8}, nil, s.hub, nil, conn.Identity{UserID: userID, ViewerID: targetID})
	s.hub.Add(c)
	s.hub.SetExecutor(c, conn.ExecutorBinding{
		TargetID:  targetID,
		SessionID: "ws_" + userID + "_twin_" + targetID,
		Mode:      string(messages.DelegationModeRead),
	})
}

func TestDelegationObserverTaskStartedAndEndedPair(t *testing.T) {
	terminalEvents := []struct {
		name  string
		event func(taskID string) *messages.Event
	}{
		{"finished", func(taskID string) *messages.Event {
			return &messages.Event{ReqID: taskID, Type: messages.EventFinished}
		}},
		{"terminal error", func(taskID string) *messages.Event {
			return &messages.Event{ReqID: taskID, Type: messages.EventError, Terminal: true, Message: &messages.Message{Content: "boom"}}
		}},
		{"user input fallback", func(taskID string) *messages.Event {
			return &messages.Event{ReqID: taskID, Type: messages.EventUserInput}
		}},
		{"approval fallback", func(taskID string) *messages.Event {
			return &messages.Event{ReqID: taskID, Type: messages.EventApproval}
		}},
	}
	for _, tt := range terminalEvents {
		t.Run(tt.name, func(t *testing.T) {
			obs := &recordingDelegationObserver{}
			s, _ := delegationObserverTestServer(t, obs)
			addTestActiveExecutor(s, "u1", "viewer-a")

			result, err := s.Delegate(context.Background(), messages.DelegationRequest{
				UserID:  "u1",
				Content: "查询订单",
				Mode:    messages.DelegationModeRead,
				Origin:  messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
			})
			if err != nil {
				t.Fatalf("Delegate error = %v", err)
			}
			if !s.HasActiveDelegatedTask("u1") {
				t.Fatal("委派发布成功后 HasActiveDelegatedTask 应为 true")
			}
			started, ended := obs.counts()
			if started != 1 || ended != 0 {
				t.Fatalf("after start: started=%d ended=%d", started, ended)
			}

			s.handleDelegationResult(tt.event(result.TaskID))
			started, ended = obs.counts()
			if started != 1 || ended != 1 {
				t.Fatalf("after terminal: started=%d ended=%d", started, ended)
			}
			if s.HasActiveDelegatedTask("u1") {
				t.Fatal("任务结束后 HasActiveDelegatedTask 应为 false")
			}

			s.handleDelegationResult(tt.event(result.TaskID))
			started, ended = obs.counts()
			if started != 1 || ended != 1 {
				t.Fatalf("重复终态事件不应重复通知: started=%d ended=%d", started, ended)
			}
		})
	}
}

func TestDelegationObserverNonTerminalErrorKeepsTask(t *testing.T) {
	obs := &recordingDelegationObserver{}
	s, _ := delegationObserverTestServer(t, obs)
	addTestActiveExecutor(s, "u1", "viewer-a")
	result, err := s.Delegate(context.Background(), messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询订单",
		Mode:    messages.DelegationModeRead,
		Origin:  messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.handleDelegationResult(&messages.Event{ReqID: result.TaskID, Type: messages.EventError, Terminal: false})
	if started, ended := obs.counts(); started != 1 || ended != 0 {
		t.Fatalf("非终态错误不应结束任务: started=%d ended=%d", started, ended)
	}
	if !s.HasActiveDelegatedTask("u1") {
		t.Fatal("非终态错误后任务仍应保持活动")
	}
}

func TestDelegationObserverCancelLatestEndsOnce(t *testing.T) {
	obs := &recordingDelegationObserver{}
	s, _ := delegationObserverTestServer(t, obs)
	addTestActiveExecutor(s, "u1", "viewer-a")
	origin := messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"}
	if _, err := s.Delegate(context.Background(), messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询订单",
		Mode:    messages.DelegationModeRead,
		Origin:  origin,
	}); err != nil {
		t.Fatal(err)
	}

	ok, err := s.CancelLatest(context.Background(), origin)
	if err != nil || !ok {
		t.Fatalf("CancelLatest() = %v, %v; want true, nil", ok, err)
	}
	if started, ended := obs.counts(); started != 1 || ended != 1 {
		t.Fatalf("CancelLatest 后 started=%d ended=%d, want 1/1", started, ended)
	}
	if s.HasActiveDelegatedTask("u1") {
		t.Fatal("CancelLatest 后任务应结束")
	}

	ok, err = s.CancelLatest(context.Background(), origin)
	if err != nil || ok {
		t.Fatalf("second CancelLatest() = %v, %v; want false, nil", ok, err)
	}
	if started, ended := obs.counts(); started != 1 || ended != 1 {
		t.Fatalf("重复取消不应再次通知: started=%d ended=%d", started, ended)
	}
}

func TestDelegationObserverPublishFailureDoesNotNotify(t *testing.T) {
	obs := &recordingDelegationObserver{}
	s, msgBus := delegationObserverTestServer(t, obs)
	addTestActiveExecutor(s, "u1", "viewer-a")
	if err := msgBus.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delegate(context.Background(), messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询订单",
		Mode:    messages.DelegationModeRead,
	}); err == nil {
		t.Fatal("PublishInput 失败时 Delegate 应返回错误")
	}
	if started, ended := obs.counts(); started != 0 || ended != 0 {
		t.Fatalf("发布失败不应通知: started=%d ended=%d", started, ended)
	}
	if s.HasActiveDelegatedTask("u1") {
		t.Fatal("发布失败不应残留任务")
	}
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
