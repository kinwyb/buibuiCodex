package remote

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// fakeConn 记录服务端下发到本机的帧。
type fakeConn struct {
	id string

	mu       sync.Mutex
	sent     []*protocol.Envelope
	closed   bool
	closeCnt int
	notify   chan *protocol.Envelope
}

func newFakeConn(id string) *fakeConn {
	return &fakeConn{id: id, notify: make(chan *protocol.Envelope, 16)}
}

func (c *fakeConn) ID() string { return c.id }

func (c *fakeConn) Send(env *protocol.Envelope) error {
	if env == nil {
		return nil
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("conn closed")
	}
	c.sent = append(c.sent, env)
	c.mu.Unlock()
	select {
	case c.notify <- env:
	default:
	}
	return nil
}

func (c *fakeConn) Close() {
	c.mu.Lock()
	c.closed = true
	c.closeCnt++
	c.mu.Unlock()
}

func (c *fakeConn) closedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeCnt
}

func (c *fakeConn) next(t *testing.T) *protocol.Envelope {
	t.Helper()
	select {
	case env := <-c.notify:
		return env
	case <-time.After(time.Second):
		t.Fatal("等待下发帧超时")
		return nil
	}
}

func (c *fakeConn) framesOfType(typ protocol.Type) []*protocol.Envelope {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []*protocol.Envelope
	for _, env := range c.sent {
		if env.Type == typ {
			out = append(out, env)
		}
	}
	return out
}

func newTestRemoteAgent(conn Conn, caps ...string) *Agent {
	profile := protocol.AgentProfile{
		Profile:      "codex",
		Name:         "本机 Codex",
		Capabilities: caps,
	}
	return NewAgent(AgentID("u1", "codex"), "u1", profile, conn)
}

func newRemoteState(sessionID, reqID, content string) *common.AgentMessage {
	msg := &messages.InputMessage{
		ID:      reqID,
		Sender:  &messages.Sender{Session: sessionID, Channel: "ws", AccountID: "u1", SenderID: "u1", ChatID: "c1"},
		Content: content,
		Media: []messages.Media{{
			Type: messages.MediaTypeFile,
			Metadata: func() *messages.MediaMetaData {
				meta := messages.NewMediaMetaData()
				meta.SetFileName("report.pdf")
				meta.SetValue("fileID", "file-1")
				meta.SetValue("size", 12)
				return meta
			}(),
		}},
		Skills: []messages.Skill{{Name: "digital-twin-response"}},
	}
	meta := messages.NewMetaData()
	meta.SetThreadID("thread-1")
	msg.Metadata = meta
	return common.NewAgentMessage(msg)
}

func TestAgentPromptSendsTurnStartAndRoutesEvents(t *testing.T) {
	conn := newFakeConn("conn-1")
	agent := newTestRemoteAgent(conn)
	state := newRemoteState("s-1", "req-1", "你好")

	events := make(chan *messages.Event, 4)
	state.EventHandler = func(ev *messages.Event) { events <- ev }

	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()

	start := conn.next(t)
	if start.Type != protocol.TypeTurnStart || start.AgentID != "local:u1:codex" || start.ReqID != "req-1" {
		t.Fatalf("turn.start 帧 = %+v", start)
	}
	var data protocol.TurnStart
	if err := start.DecodeData(&data); err != nil {
		t.Fatalf("解析 turn.start 失败: %v", err)
	}
	if data.Content != "你好" || data.ThreadID != "thread-1" || len(data.Media) != 1 ||
		data.Media[0].FileID != "file-1" || data.Media[0].Name != "report.pdf" {
		t.Fatalf("turn.start 载荷 = %+v", data)
	}
	if len(data.Skills) != 1 || data.Skills[0] != "digital-twin-response" {
		t.Fatalf("skills = %+v", data.Skills)
	}

	ev := messages.NewEvent(messages.EventMessageDelta)
	ev.Type = messages.EventMessageDelta
	ev.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "在"}
	ev.Metadata = messages.NewMetaData()
	ev.Metadata.SetValue("thread_id", "thread-from-local")
	env := protocol.NewEnvelope(protocol.TypeTurnEvent)
	env.AgentID = "local:u1:codex"
	env.ReqID = "req-1"
	env.WithData(&protocol.TurnEvent{Event: ev})
	agent.onEvent(env)

	got := <-events
	if got.Type != messages.EventMessageDelta || got.Message == nil || got.Message.Content != "在" {
		t.Fatalf("转发事件 = %+v", got)
	}
	if got.ReqID != "req-1" || got.Sender == nil || got.Sender.Session != "s-1" {
		t.Fatalf("事件应保留服务端会话上下文: %+v", got)
	}
	if got.Metadata == nil || got.Metadata.ThreadID() != "thread-from-local" {
		t.Fatalf("事件 metadata 未合并: %+v", got.Metadata)
	}

	completed := protocol.NewEnvelope(protocol.TypeTurnCompleted)
	completed.AgentID = "local:u1:codex"
	completed.ReqID = "req-1"
	agent.onCompleted(completed)
	if err := <-done; err != nil {
		t.Fatalf("Prompt error = %v", err)
	}
}

func TestAgentDisconnectFailsRunningPrompt(t *testing.T) {
	conn := newFakeConn("conn-1")
	agent := newTestRemoteAgent(conn)
	state := newRemoteState("s-1", "req-1", "你好")
	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	_ = conn.next(t)

	agent.disconnect(errors.New("boom"))
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("断线后 Prompt error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("断线后 Prompt 未返回")
	}
}

func TestAgentRoutesApprovalAndUserInput(t *testing.T) {
	conn := newFakeConn("conn-1")
	agent := newTestRemoteAgent(conn)
	state := newRemoteState("s-1", "req-1", "你好")
	state.EventHandler = func(*messages.Event) {}
	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	_ = conn.next(t)

	approval := messages.NewEvent(messages.EventApproval)
	approval.Message = &messages.Message{Role: messages.RoleSystem, ApprovalID: "ap-1"}
	// onEvent 需要信封上的 AgentID / ReqID
	env := protocol.NewEnvelope(protocol.TypeTurnEvent)
	env.AgentID = "local:u1:codex"
	env.ReqID = "req-1"
	env.WithData(&protocol.TurnEvent{Event: approval})
	agent.onEvent(env)

	if err := agent.Approve("ap-1", messages.ApprovalAccept); err != nil {
		t.Fatalf("Approve error = %v", err)
	}
	resp := conn.next(t)
	if resp.Type != protocol.TypeApprovalRespond {
		t.Fatalf("approval frame = %+v", resp)
	}
	var rd protocol.ApprovalRespond
	if err := resp.DecodeData(&rd); err != nil || rd.RequestID != "ap-1" || rd.Decision != "accept" {
		t.Fatalf("approval payload = %+v err=%v", rd, err)
	}

	userInput := messages.NewEvent(messages.EventUserInput)
	userInput.Message = &messages.Message{Role: messages.RoleSystem, UserInput: &messages.UserInputRequest{ID: "q-1"}}
	env = protocol.NewEnvelope(protocol.TypeTurnEvent)
	env.AgentID = "local:u1:codex"
	env.ReqID = "req-1"
	env.WithData(&protocol.TurnEvent{Event: userInput})
	agent.onEvent(env)

	if err := agent.AnswerUserInput("q-1", map[string][]string{"id": {"A"}}); err != nil {
		t.Fatalf("AnswerUserInput error = %v", err)
	}
	resp = conn.next(t)
	if resp.Type != protocol.TypeUserInputRespond {
		t.Fatalf("user_input frame = %+v", resp)
	}
	var qd protocol.UserInputRespond
	if err := resp.DecodeData(&qd); err != nil || qd.RequestID != "q-1" || len(qd.Answers["id"]) != 1 {
		t.Fatalf("user_input payload = %+v err=%v", qd, err)
	}

	completed := protocol.NewEnvelope(protocol.TypeTurnCompleted)
	completed.AgentID = "local:u1:codex"
	completed.ReqID = "req-1"
	agent.onCompleted(completed)
	<-done
}

func TestAgentSteerCancelAndCapabilityCheck(t *testing.T) {
	conn := newFakeConn("conn-1")
	agent := newTestRemoteAgent(conn)
	state := newRemoteState("s-1", "req-1", "先做 A")
	state.EventHandler = func(*messages.Event) {}
	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	_ = conn.next(t)

	steerState := common.NewAgentMessage(&messages.InputMessage{
		ID:      "steer-1",
		Sender:  &messages.Sender{Session: "s-1", Channel: "ws", AccountID: "u1", SenderID: "u1"},
		Content: "改成 B",
	})
	if err := agent.Steer(context.Background(), steerState); err != nil {
		t.Fatalf("Steer error = %v", err)
	}
	steer := conn.next(t)
	if steer.Type != protocol.TypeTurnSteer || steer.ReqID != "req-1" {
		t.Fatalf("turn.steer 帧 = %+v", steer)
	}
	var sd protocol.TurnSteer
	if err := steer.DecodeData(&sd); err != nil || sd.Content != "改成 B" {
		t.Fatalf("steer payload = %+v err=%v", sd, err)
	}

	if err := agent.Cancel(context.Background(), "s-1"); err != nil {
		t.Fatalf("Cancel error = %v", err)
	}
	if cancelEnv := conn.next(t); cancelEnv.Type != protocol.TypeTurnCancel {
		t.Fatalf("turn.cancel 帧 = %+v", cancelEnv)
	}

	completed := protocol.NewEnvelope(protocol.TypeTurnCompleted)
	completed.AgentID = "local:u1:codex"
	completed.ReqID = "req-1"
	agent.onCompleted(completed)
	<-done

	noSteer := newTestRemoteAgent(newFakeConn("conn-2"), protocol.CapTurn)
	if err := noSteer.Steer(context.Background(), steerState); err == nil {
		t.Fatal("未声明 steer 能力的 profile 应拒绝 Steer")
	}
}

func TestAgentToolCallExecutesRegisteredTool(t *testing.T) {
	conn := newFakeConn("conn-1")
	agent := newTestRemoteAgent(conn)
	agent.RegisterToolGroup(&tools.ToolGroup{
		Namespace: "ui",
		Desc:      "操作 Web 界面",
		Tools: []tools.Tool{tools.NewBaseTool("ui_observe", "取快照", tools.ToolInput{}, func(context.Context, map[string]any) (string, error) {
			return "snapshot-ok", nil
		})},
	})
	if defs := agent.ToolDefinitions(); len(defs) != 1 || defs[0].Name != "ui_observe" || defs[0].NamespaceDesc != "操作 Web 界面" {
		t.Fatalf("tool definitions = %+v", defs)
	}

	state := newRemoteState("s-1", "req-1", "看页面")
	state.EventHandler = func(*messages.Event) {}
	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	_ = conn.next(t)

	call := protocol.NewEnvelope(protocol.TypeToolCall)
	call.AgentID = "local:u1:codex"
	call.ReqID = "req-1"
	call.WithData(&protocol.ToolCall{CallID: "call-1", Name: "ui_observe"})
	agent.onToolCall(call)

	result := conn.next(t)
	if result.Type != protocol.TypeToolResult {
		t.Fatalf("tool.result 帧 = %+v", result)
	}
	var rd protocol.ToolResult
	if err := result.DecodeData(&rd); err != nil || rd.CallID != "call-1" || rd.Result != "snapshot-ok" || rd.Error != "" {
		t.Fatalf("tool.result payload = %+v err=%v", rd, err)
	}

	completed := protocol.NewEnvelope(protocol.TypeTurnCompleted)
	completed.AgentID = "local:u1:codex"
	completed.ReqID = "req-1"
	agent.onCompleted(completed)
	<-done
}

func TestAgentSeqDedupAckAndAbortUnknownTurn(t *testing.T) {
	conn := newFakeConn("conn-1")
	agent := newTestRemoteAgent(conn)
	state := newRemoteState("s-1", "req-1", "你好")
	events := make(chan *messages.Event, 4)
	state.EventHandler = func(ev *messages.Event) { events <- ev }
	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	_ = conn.next(t)

	ev := messages.NewEvent(messages.EventMessageDelta)
	ev.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "在"}
	frame := protocol.NewEnvelope(protocol.TypeTurnEvent)
	frame.AgentID = "local:u1:codex"
	frame.ReqID = "req-1"
	frame.Seq = 1
	frame.WithData(&protocol.TurnEvent{Event: ev})
	agent.onEvent(frame)
	agent.onEvent(frame) // 重投的重复帧
	select {
	case got := <-events:
		if got.Message == nil || got.Message.Content != "在" {
			t.Fatalf("事件 = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("未收到事件")
	}
	select {
	case extra := <-events:
		t.Fatalf("重复帧不应再次转发: %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}

	completed := protocol.NewEnvelope(protocol.TypeTurnCompleted)
	completed.AgentID = "local:u1:codex"
	completed.ReqID = "req-1"
	completed.Seq = 2
	agent.onCompleted(completed)
	if err := <-done; err != nil {
		t.Fatalf("Prompt error = %v", err)
	}
	ack := conn.next(t)
	if ack.Type != protocol.TypeTurnAck || ack.ReqID != "req-1" {
		t.Fatalf("turn.ack = %+v", ack)
	}

	unknown := protocol.NewEnvelope(protocol.TypeTurnEvent)
	unknown.AgentID = "local:u1:codex"
	unknown.ReqID = "req-old"
	unknown.Seq = 1
	agent.onEvent(unknown)
	agent.onEvent(unknown)
	abort := conn.next(t)
	if abort.Type != protocol.TypeTurnAbort || abort.ReqID != "req-old" {
		t.Fatalf("turn.abort = %+v", abort)
	}
	select {
	case extra := <-conn.notify:
		t.Fatalf("同一未知 reqID 只应回一次 turn.abort: %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}
}
