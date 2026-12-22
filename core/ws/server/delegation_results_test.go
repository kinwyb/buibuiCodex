package server

import (
	"context"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type delegatedReply struct {
	channel string
	chatID  string
	text    string
}

type fakeDelegationReplies struct {
	items chan delegatedReply
	err   error
}

type fakeDelegationCanceller struct {
	sessions []string
}

func (f *fakeDelegationCanceller) Cancel(sessionID string) {
	f.sessions = append(f.sessions, sessionID)
}

func (f *fakeDelegationReplies) SendDelegatedText(_ context.Context, channel, chatID, text string) error {
	f.items <- delegatedReply{channel: channel, chatID: chatID, text: text}
	return f.err
}

func resultTestServer(t *testing.T, replies *fakeDelegationReplies) *Server {
	t.Helper()
	msgBus := bus.NewMessageBus(8)
	t.Cleanup(func() { msgBus.Close() })
	return New(Options{
		Config:            &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Delegation:        &config.DelegationConfig{Enabled: true},
		Bus:               msgBus,
		Agents:            fakeAgents{"codex"},
		Channel:           "ws",
		DelegationReplies: replies,
		Authenticator: func(string) (string, string, bool) {
			return "u1", "c1", true
		},
	})
}

func TestDelegationResultSendsLastTextOnce(t *testing.T) {
	replies := &fakeDelegationReplies{items: make(chan delegatedReply, 2)}
	s := resultTestServer(t, replies)
	s.trackDelegatedTask(&delegatedTask{
		ReqID:    "req-1",
		UserID:   "u1",
		TargetID: "viewer-a",
		Origin:   messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1"},
	})
	s.handleDelegationResult(&messages.Event{
		ReqID:   "req-1",
		Type:    messages.EventMessageCompleted,
		Message: &messages.Message{Content: "第一版结果"},
	})
	s.handleDelegationResult(&messages.Event{
		ReqID:    "req-1",
		Type:     messages.EventError,
		Terminal: false,
		Message:  &messages.Message{Content: "已排队"},
	})
	s.handleDelegationResult(&messages.Event{
		ReqID:   "req-1",
		Type:    messages.EventMessageCompleted,
		Message: &messages.Message{Content: "最终结果"},
	})
	s.handleDelegationResult(&messages.Event{ReqID: "req-1", Type: messages.EventFinished})
	s.handleDelegationResult(&messages.Event{ReqID: "req-1", Type: messages.EventFinished})

	select {
	case got := <-replies.items:
		if got.channel != "wxcom:bot" || got.chatID != "wx-u1" || got.text != "最终结果" {
			t.Fatalf("最终结果不正确: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("未发送最终结果")
	}
	select {
	case got := <-replies.items:
		t.Fatalf("重复 finished 不应再次发送: %+v", got)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestRestoreDelegatedTaskDeliversResult(t *testing.T) {
	replies := &fakeDelegationReplies{items: make(chan delegatedReply, 2)}
	observer := &recordingDelegationObserver{}
	s := resultTestServer(t, replies)
	s.opts.DelegationObserver = observer
	origin := messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1"}

	s.RestoreDelegatedTask("req-restored", "u1", "ws_u1_twin_twin-u1", "twin-u1", &origin, time.Now())
	if !s.HasActiveDelegatedTask("u1") {
		t.Fatal("恢复后应视为活动任务")
	}
	if started, _ := observer.counts(); started != 1 {
		t.Fatalf("恢复任务应触发 TaskStarted 一次，实际 %d", started)
	}

	s.handleDelegationResult(&messages.Event{
		ReqID:   "req-restored",
		Type:    messages.EventMessageCompleted,
		Message: &messages.Message{Content: "恢复结果"},
	})
	s.handleDelegationResult(&messages.Event{ReqID: "req-restored", Type: messages.EventFinished})

	select {
	case got := <-replies.items:
		if got.channel != "wxcom:bot" || got.chatID != "wx-u1" || got.text != "恢复结果" {
			t.Fatalf("恢复任务结果回发不正确: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("恢复任务结果未回发")
	}
	if s.HasActiveDelegatedTask("u1") {
		t.Fatal("结果回发后任务应结束")
	}
}

func TestSendDelegationReplyDirect(t *testing.T) {
	replies := &fakeDelegationReplies{items: make(chan delegatedReply, 1)}
	s := resultTestServer(t, replies)
	origin := messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1"}
	if err := s.SendDelegationReply(context.Background(), origin, "数字分身任务恢复失败：boom"); err != nil {
		t.Fatalf("SendDelegationReply error = %v", err)
	}
	select {
	case got := <-replies.items:
		if got.channel != "wxcom:bot" || got.chatID != "wx-u1" || got.text != "数字分身任务恢复失败：boom" {
			t.Fatalf("直接回发不正确: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("直接回发未发送")
	}
}

func TestDelegationResultTerminalErrorAndEmptyFallback(t *testing.T) {
	replies := &fakeDelegationReplies{items: make(chan delegatedReply, 2)}
	s := resultTestServer(t, replies)
	s.trackDelegatedTask(&delegatedTask{
		ReqID:  "req-error",
		UserID: "u1",
		Origin: messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1"},
	})
	s.handleDelegationResult(&messages.Event{
		ReqID:    "req-error",
		Type:     messages.EventError,
		Terminal: true,
		Message:  &messages.Message{Content: "boom"},
	})
	select {
	case got := <-replies.items:
		if got.text != "分身执行失败：boom" {
			t.Fatalf("终态错误文本不正确: %q", got.text)
		}
	case <-time.After(time.Second):
		t.Fatal("终态错误未发送")
	}

	s.trackDelegatedTask(&delegatedTask{
		ReqID:  "req-empty",
		UserID: "u1",
		Origin: messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1"},
	})
	s.handleDelegationResult(&messages.Event{ReqID: "req-empty", Type: messages.EventFinished})
	select {
	case got := <-replies.items:
		if got.text != "任务已完成，但系统未返回文本结果" {
			t.Fatalf("空结果兜底不正确: %q", got.text)
		}
	case <-time.After(time.Second):
		t.Fatal("空结果兜底未发送")
	}
}

func TestDelegatedUserInputNeedsWebHandling(t *testing.T) {
	replies := &fakeDelegationReplies{items: make(chan delegatedReply, 2)}
	s := resultTestServer(t, replies)
	canceller := &fakeDelegationCanceller{}
	s.opts.Canceller = canceller
	s.trackDelegatedTask(&delegatedTask{
		ReqID:     "req-input",
		UserID:    "u1",
		SessionID: "ws_u1_twin_viewer-a",
		Origin:    messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1"},
	})

	s.handleDelegationResult(&messages.Event{ReqID: "req-input", Type: messages.EventUserInput})
	select {
	case got := <-replies.items:
		if got.text != "当前任务需要人工确认，请在 Web 页面处理后重新发起" {
			t.Fatalf("人工确认提示不正确: %q", got.text)
		}
	case <-time.After(time.Second):
		t.Fatal("未发送人工确认提示")
	}
	if len(canceller.sessions) != 1 || canceller.sessions[0] != "ws_u1_twin_viewer-a" {
		t.Fatalf("应取消目标执行会话: %v", canceller.sessions)
	}
	s.handleDelegationResult(&messages.Event{ReqID: "req-input", Type: messages.EventFinished})
	select {
	case got := <-replies.items:
		t.Fatalf("人工确认兜底后不应重复发送结果: %+v", got)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestCancelLatestSelectsNewestMatchingOrigin(t *testing.T) {
	s := resultTestServer(t, &fakeDelegationReplies{items: make(chan delegatedReply, 1)})
	canceller := &fakeDelegationCanceller{}
	s.opts.Canceller = canceller
	origin := messages.DelegationOrigin{Channel: "wxcom:bot", AccountID: "bot", ChatID: "wx-u1", SenderID: "wx-u1"}
	s.trackDelegatedTask(&delegatedTask{
		ReqID: "old", SessionID: "session-old", Origin: origin, CreatedAt: time.Now().Add(-time.Minute),
	})
	s.trackDelegatedTask(&delegatedTask{
		ReqID: "new", SessionID: "session-new", Origin: origin, CreatedAt: time.Now(),
	})
	s.trackDelegatedTask(&delegatedTask{
		ReqID: "other", SessionID: "session-other", CreatedAt: time.Now().Add(time.Hour),
		Origin: messages.DelegationOrigin{Channel: "wxcom:bot", AccountID: "bot", ChatID: "wx-u2", SenderID: "wx-u2"},
	})

	handled, err := s.CancelLatest(context.Background(), origin)
	if err != nil || !handled {
		t.Fatalf("应找到并取消委派任务: handled=%v err=%v", handled, err)
	}
	if len(canceller.sessions) != 1 || canceller.sessions[0] != "session-new" {
		t.Fatalf("应取消同来源最新任务: %v", canceller.sessions)
	}
	s.delegationMu.Lock()
	_, oldStillThere := s.delegatedTasks["old"]
	_, otherStillThere := s.delegatedTasks["other"]
	_, newStillThere := s.delegatedTasks["new"]
	s.delegationMu.Unlock()
	if !oldStillThere || !otherStillThere || newStillThere {
		t.Fatalf("取消任务范围不正确: old=%v other=%v new=%v", oldStillThere, otherStillThere, newStillThere)
	}
}

func TestExecutorBusyWhileTaskActive(t *testing.T) {
	s := executorTestServer(t)
	first := dial(t, s, "?token=tk&viewerID=viewer-a")
	second := dial(t, s, "?token=tk&viewerID=viewer-b")
	_ = readHello(t, first)
	_ = readHello(t, second)
	_ = sendExecutorReady(t, first, protocol.ExecutorReadyData{
		TargetID: "viewer-a", Mode: "read", UIReady: true, BridgeVersion: 1,
	})
	result, err := s.Delegate(context.Background(), messages.DelegationRequest{
		UserID:   "u1",
		Executor: messages.ExecutorWeb,
		Content:  "查询订单",
		Origin:   messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
	})
	if err != nil {
		t.Fatalf("委派失败: %v", err)
	}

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

	s.handleDelegationResult(&messages.Event{ReqID: result.TaskID, Type: messages.EventFinished})
	if err := first.WriteJSON(protocol.NewEnvelope(protocol.KindClient, protocol.TypeExecutorUnready)); err != nil {
		t.Fatalf("任务结束后 unready 失败: %v", err)
	}
	if ack := readEnvelope(t, first); ack.Type != protocol.TypeAck {
		t.Fatalf("任务结束后应允许 unready，实际 %s", ack.Type)
	}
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
