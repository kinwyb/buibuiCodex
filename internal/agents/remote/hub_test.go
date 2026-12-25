package remote

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

type fakeRegistrar struct {
	mu           sync.Mutex
	registered   []string
	unregistered []string
}

func (r *fakeRegistrar) RegisterRemoteAgent(agent *Agent) {
	r.mu.Lock()
	r.registered = append(r.registered, agent.AgentID())
	r.mu.Unlock()
}

func (r *fakeRegistrar) UnregisterRemoteAgent(agentID string) {
	r.mu.Lock()
	r.unregistered = append(r.unregistered, agentID)
	r.mu.Unlock()
}

func (r *fakeRegistrar) snapshot() ([]string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.registered...), append([]string(nil), r.unregistered...)
}

func testHello() *protocol.Hello {
	return &protocol.Hello{
		Version: protocol.Version,
		Agents: []protocol.AgentProfile{
			{Profile: "codex", Name: "本机 Codex", Driver: "codex", Default: true},
			{Profile: "claude", Name: "本机 Claude", Driver: "claude"},
		},
		Runner: &protocol.RunnerState{Enabled: true, TwinProfile: "claude"},
	}
}

func TestHubAttachCreatesAgentsAndAck(t *testing.T) {
	reg := &fakeRegistrar{}
	hub := NewHub(reg, nil)
	conn := newFakeConn("conn-1")

	ack, err := hub.Attach(conn, "u1", testHello())
	if err != nil {
		t.Fatalf("Attach error = %v", err)
	}
	if ack.UserID != "u1" || ack.ViewerID != common.ViewerID("u1") {
		t.Fatalf("ack identity = %+v", ack)
	}
	if len(ack.Agents) != 2 ||
		ack.Agents[0].AgentID != "local:u1:claude" ||
		ack.Agents[1].AgentID != "local:u1:codex" {
		t.Fatalf("ack agents = %+v", ack.Agents)
	}
	registered, _ := reg.snapshot()
	if len(registered) != 2 {
		t.Fatalf("registered = %v", registered)
	}
	if hub.DefaultAgentID("u1") != "local:u1:codex" {
		t.Fatalf("default agent = %q", hub.DefaultAgentID("u1"))
	}
	if hub.LocalAgentID("u1") != "local:u1:claude" {
		t.Fatalf("local agent = %q", hub.LocalAgentID("u1"))
	}
	if !hub.RunnerAvailable("u1") {
		t.Fatal("启用 runner 且有 twin profile 时应可用")
	}

	// ping 应回 pong
	ping := protocol.NewEnvelope(protocol.TypePing)
	ping.WithData(&protocol.Ping{TS: 123})
	hub.HandleFrame("conn-1", ping)
	pong := conn.next(t)
	if pong.Type != protocol.TypePong {
		t.Fatalf("pong = %+v", pong)
	}
	var pd protocol.Pong
	if err := pong.DecodeData(&pd); err != nil || pd.ClientTS != 123 || pd.ServerTS == 0 {
		t.Fatalf("pong payload = %+v err=%v", pd, err)
	}

	hub.Detach("conn-1")
	_, unregistered := reg.snapshot()
	if len(unregistered) != 2 {
		t.Fatalf("unregistered = %v", unregistered)
	}
	if hub.RunnerAvailable("u1") || hub.DefaultAgentID("u1") != "" || hub.LocalAgentID("u1") != "" {
		t.Fatal("Detach 后不应再可用")
	}
}

func TestHubFileRPC(t *testing.T) {
	hub := NewHub(&fakeRegistrar{}, nil)
	conn := newFakeConn("conn-1")
	hello := &protocol.Hello{
		Version: protocol.Version,
		Agents: []protocol.AgentProfile{{
			Profile:      "codex",
			Name:         "本机 Codex",
			Capabilities: []string{protocol.CapTurn, protocol.CapFiles},
			Default:      true,
		}},
	}
	if _, err := hub.Attach(conn, "u1", hello); err != nil {
		t.Fatal(err)
	}
	if !hub.AgentFileCapable("u1", "local:u1:codex") {
		t.Fatal("声明 files.browse 的本机 agent 应支持文件浏览")
	}
	if hub.AgentFileCapable("u2", "local:u1:codex") {
		t.Fatal("其他用户不应能浏览本机 agent")
	}

	type listResult struct {
		roots []files.Root
		items []files.Entry
		err   error
	}
	done := make(chan listResult, 1)
	go func() {
		roots, items, err := hub.AgentFileList(context.Background(), "u1", "local:u1:codex", "/workspace")
		done <- listResult{roots: roots, items: items, err: err}
	}()
	req := conn.next(t)
	if req.Type != protocol.TypeFilesList || req.AgentID != "local:u1:codex" {
		t.Fatalf("files.list 请求 = %+v", req)
	}
	var reqData protocol.FilesListRequest
	if err := req.DecodeData(&reqData); err != nil || reqData.Path != "/workspace" {
		t.Fatalf("files.list payload = %+v err=%v", reqData, err)
	}
	resp := protocol.NewEnvelope(protocol.TypeFilesListResult)
	resp.ReplyTo = req.ID
	resp.AgentID = req.AgentID
	resp.WithData(&protocol.FilesListResult{
		Roots: []files.Root{{Container: "/workspace", Exists: true}},
		Path:  "/workspace",
		Items: []files.Entry{{Name: "a.txt", Path: "/workspace/a.txt"}},
	})
	hub.HandleFrame("conn-1", resp)
	got := <-done
	if got.err != nil || len(got.roots) != 1 || len(got.items) != 1 || got.items[0].Name != "a.txt" {
		t.Fatalf("AgentFileList = roots=%+v items=%+v err=%v", got.roots, got.items, got.err)
	}

	// 未声明 files.browse 的旧客户端不暴露文件浏览。
	legacy := NewHub(&fakeRegistrar{}, nil)
	if _, err := legacy.Attach(newFakeConn("conn-2"), "u1", testHello()); err != nil {
		t.Fatal(err)
	}
	if legacy.AgentFileCapable("u1", "local:u1:codex") {
		t.Fatal("旧客户端不应支持文件浏览")
	}
}

func TestHubRunnerDisabledKeepsLocalAgent(t *testing.T) {
	hub := NewHub(&fakeRegistrar{}, nil)
	hello := testHello()
	hello.Runner = &protocol.RunnerState{Enabled: false}
	if _, err := hub.Attach(newFakeConn("conn-1"), "u1", hello); err != nil {
		t.Fatal(err)
	}
	// 关闭数字分身只影响 runner 起页面，本地 agent 在线仍优先本地执行。
	if hub.LocalAgentID("u1") != "local:u1:codex" {
		t.Fatalf("runner 关闭时本地 agent 仍应优先执行，实际 %q", hub.LocalAgentID("u1"))
	}
	if hub.RunnerAvailable("u1") {
		t.Fatal("未启用 runner 时不应具备数字分身起页面能力")
	}
}

func TestHubReplacesExistingConnection(t *testing.T) {
	reg := &fakeRegistrar{}
	hub := NewHub(reg, nil)
	conn1 := newFakeConn("conn-1")
	if _, err := hub.Attach(conn1, "u1", testHello()); err != nil {
		t.Fatal(err)
	}
	conn2 := newFakeConn("conn-2")
	if _, err := hub.Attach(conn2, "u1", testHello()); err != nil {
		t.Fatal(err)
	}
	if conn1.closedCount() != 1 {
		t.Fatalf("旧连接应被关闭，close count = %d", conn1.closedCount())
	}
	registered, unregistered := reg.snapshot()
	if len(registered) != 4 || len(unregistered) != 2 {
		t.Fatalf("registered=%v unregistered=%v", registered, unregistered)
	}
	if hub.DefaultAgentID("u1") != "local:u1:codex" {
		t.Fatal("新连接应生效")
	}
}

func TestHubHandleFrameRoutesTurnEventAndCompletes(t *testing.T) {
	hub := NewHub(&fakeRegistrar{}, nil)
	conn := newFakeConn("conn-1")
	if _, err := hub.Attach(conn, "u1", testHello()); err != nil {
		t.Fatal(err)
	}
	state := newRemoteState("s-1", "req-1", "你好")
	events := make(chan *messages.Event, 2)
	state.EventHandler = func(ev *messages.Event) { events <- ev }

	agent := hub.connection("u1").agents["local:u1:codex"]
	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	_ = conn.next(t)

	ev := messages.NewEvent(messages.EventMessageCompleted)
	ev.Message = &messages.Message{Role: messages.RoleAssistant, Content: "好"}
	frame := protocol.NewEnvelope(protocol.TypeTurnEvent)
	frame.AgentID = "local:u1:codex"
	frame.ReqID = "req-1"
	frame.WithData(&protocol.TurnEvent{Event: ev})
	hub.HandleFrame("conn-1", frame)
	if got := <-events; got.Message == nil || got.Message.Content != "好" {
		t.Fatalf("事件 = %+v", got)
	}

	completed := protocol.NewEnvelope(protocol.TypeTurnCompleted)
	completed.AgentID = "local:u1:codex"
	completed.ReqID = "req-1"
	hub.HandleFrame("conn-1", completed)
	if err := <-done; err != nil {
		t.Fatalf("Prompt error = %v", err)
	}
}

func TestHubRunnerFrames(t *testing.T) {
	hub := NewHub(&fakeRegistrar{}, nil)
	conn := newFakeConn("conn-1")
	if _, err := hub.Attach(conn, "u1", testHello()); err != nil {
		t.Fatal(err)
	}

	if err := hub.OpenExecutor(context.Background(), "u1", "action"); err != nil {
		t.Fatalf("OpenExecutor error = %v", err)
	}
	open := conn.next(t)
	if open.Type != protocol.TypeExecutorOpen {
		t.Fatalf("executor.open 帧 = %+v", open)
	}
	var od protocol.ExecutorOpen
	if err := open.DecodeData(&od); err != nil || od.Mode != "action" || od.ViewerID != common.ViewerID("u1") {
		t.Fatalf("open payload = %+v err=%v", od, err)
	}

	if err := hub.CloseExecutor(context.Background(), "u1", "idle"); err != nil {
		t.Fatalf("CloseExecutor error = %v", err)
	}
	closeEnv := conn.next(t)
	if closeEnv.Type != protocol.TypeExecutorClose {
		t.Fatalf("executor.close 帧 = %+v", closeEnv)
	}
	var cd protocol.ExecutorClose
	if err := closeEnv.DecodeData(&cd); err != nil || cd.Reason != "idle" {
		t.Fatalf("close payload = %+v err=%v", cd, err)
	}

	// ExecutorSessions 发请求并等待带 ReplyTo 的结果帧
	done := make(chan []protocol.ExecutorSession, 1)
	go func() {
		sessions, _ := hub.ExecutorSessions(context.Background(), "u1")
		done <- sessions
	}()
	req := conn.next(t)
	if req.Type != protocol.TypeExecutorSessions {
		t.Fatalf("executor.sessions 帧 = %+v", req)
	}
	resp := protocol.NewEnvelope(protocol.TypeExecutorSessionsResult)
	resp.ReplyTo = req.ID
	resp.WithData(&protocol.ExecutorSessionsResult{Sessions: []protocol.ExecutorSession{{
		ViewerID: common.ViewerID("u1"), State: "open", Mode: "read",
	}}})
	hub.HandleFrame("conn-1", resp)
	select {
	case sessions := <-done:
		if len(sessions) != 1 || sessions[0].State != "open" {
			t.Fatalf("sessions = %+v", sessions)
		}
	case <-time.After(time.Second):
		t.Fatal("ExecutorSessions 未返回")
	}
}

func TestHubRejectsInvalidHello(t *testing.T) {
	hub := NewHub(&fakeRegistrar{}, nil)
	cases := []struct {
		name  string
		hello *protocol.Hello
	}{
		{"nil", nil},
		{"bad version", &protocol.Hello{Version: 99, Agents: []protocol.AgentProfile{{Profile: "codex"}}}},
		{"empty agents", &protocol.Hello{Version: protocol.Version}},
		{"duplicate profile", &protocol.Hello{Version: protocol.Version, Agents: []protocol.AgentProfile{{Profile: "codex"}, {Profile: "codex"}}}},
		{"bad profile", &protocol.Hello{Version: protocol.Version, Agents: []protocol.AgentProfile{{Profile: "bad:name"}}}},
		{"unknown twin profile", &protocol.Hello{
			Version: protocol.Version,
			Agents:  []protocol.AgentProfile{{Profile: "codex"}},
			Runner:  &protocol.RunnerState{Enabled: true, TwinProfile: "missing"},
		}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := hub.Attach(newFakeConn("conn-x"), "u1", tt.hello); err == nil {
				t.Fatal("非法 hello 应被拒绝")
			}
		})
	}
}

func TestHubDisconnectFailsPendingExecutorSessions(t *testing.T) {
	hub := NewHub(&fakeRegistrar{}, nil)
	conn := newFakeConn("conn-1")
	if _, err := hub.Attach(conn, "u1", testHello()); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := hub.ExecutorSessions(context.Background(), "u1")
		done <- err
	}()
	_ = conn.next(t)
	hub.Detach("conn-1")
	select {
	case err := <-done:
		if !errors.Is(err, ErrNotConnected) {
			t.Fatalf("error = %v, want ErrNotConnected", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Detach 后等待方未返回")
	}
}

func TestHubKeepsTurnInGraceAndResumesOnReconnect(t *testing.T) {
	reg := &fakeRegistrar{}
	hub := NewHub(reg, nil)
	hub.grace = time.Minute
	hello := testHello()
	hello.ClientID = "client-1"
	conn1 := newFakeConn("conn-1")
	if _, err := hub.Attach(conn1, "u1", hello); err != nil {
		t.Fatal(err)
	}
	agent := hub.connection("u1").agents["local:u1:codex"]
	state := newRemoteState("s-1", "req-1", "你好")
	events := make(chan *messages.Event, 4)
	state.EventHandler = func(ev *messages.Event) { events <- ev }
	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	_ = conn1.next(t) // turn.start

	ev1 := messages.NewEvent(messages.EventMessageDelta)
	ev1.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "在"}
	first := protocol.NewEnvelope(protocol.TypeTurnEvent)
	first.AgentID = "local:u1:codex"
	first.ReqID = "req-1"
	first.Seq = 1
	first.WithData(&protocol.TurnEvent{Event: ev1})
	hub.HandleFrame("conn-1", first)
	if got := <-events; got.Message == nil || got.Message.Content != "在" {
		t.Fatalf("事件 = %+v", got)
	}

	// 断线：宽限期内保留 turn，但不对外提供该 agent
	hub.Detach("conn-1")
	if hub.DefaultAgentID("u1") != "" || hub.RunnerAvailable("u1") {
		t.Fatal("断线宽限期内不应继续对外提供本机 agent")
	}

	// 同 ClientID 重连：复用原 agent 实例，重投的重复帧被忽略，新帧继续转发
	conn2 := newFakeConn("conn-2")
	if _, err := hub.Attach(conn2, "u1", hello); err != nil {
		t.Fatal(err)
	}
	if got := hub.connection("u1").agents["local:u1:codex"]; got != agent {
		t.Fatal("同 ClientID 重连应复用原 remote.Agent 实例")
	}
	if hub.DefaultAgentID("u1") != "local:u1:codex" || !hub.RunnerAvailable("u1") {
		t.Fatal("重连后本机 agent 应恢复可用")
	}
	hub.HandleFrame("conn-2", first) // 重投的重复帧
	ev2 := messages.NewEvent(messages.EventMessageDelta)
	ev2.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "线"}
	second := protocol.NewEnvelope(protocol.TypeTurnEvent)
	second.AgentID = "local:u1:codex"
	second.ReqID = "req-1"
	second.Seq = 2
	second.WithData(&protocol.TurnEvent{Event: ev2})
	hub.HandleFrame("conn-2", second)
	if got := <-events; got.Message == nil || got.Message.Content != "线" {
		t.Fatalf("重连后新事件 = %+v", got)
	}
	select {
	case extra := <-events:
		t.Fatalf("重复帧不应再次转发: %+v", extra)
	default:
	}

	completed := protocol.NewEnvelope(protocol.TypeTurnCompleted)
	completed.AgentID = "local:u1:codex"
	completed.ReqID = "req-1"
	completed.Seq = 3
	hub.HandleFrame("conn-2", completed)
	if err := <-done; err != nil {
		t.Fatalf("Prompt error = %v", err)
	}
	ack := conn2.next(t)
	if ack.Type != protocol.TypeTurnAck || ack.ReqID != "req-1" {
		t.Fatalf("turn.ack = %+v", ack)
	}
}

func TestHubExpiresTurnAfterGrace(t *testing.T) {
	hub := NewHub(&fakeRegistrar{}, nil)
	hub.grace = 30 * time.Millisecond
	hello := testHello()
	hello.ClientID = "client-1"
	conn := newFakeConn("conn-1")
	if _, err := hub.Attach(conn, "u1", hello); err != nil {
		t.Fatal(err)
	}
	agent := hub.connection("u1").agents["local:u1:codex"]
	state := newRemoteState("s-1", "req-1", "你好")
	state.EventHandler = func(*messages.Event) {}
	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	_ = conn.next(t)

	hub.Detach("conn-1")
	select {
	case err := <-done:
		if !errors.Is(err, errAgentDisconnect) {
			t.Fatalf("宽限过期 Prompt error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("宽限过期后 Prompt 未结束")
	}
	if hub.DefaultAgentID("u1") != "" {
		t.Fatal("宽限过期后不应保留连接状态")
	}
}

func TestHubReplacesConnectionWithDifferentClientID(t *testing.T) {
	hub := NewHub(&fakeRegistrar{}, nil)
	hello1 := testHello()
	hello1.ClientID = "client-1"
	conn1 := newFakeConn("conn-1")
	if _, err := hub.Attach(conn1, "u1", hello1); err != nil {
		t.Fatal(err)
	}
	agent := hub.connection("u1").agents["local:u1:codex"]
	state := newRemoteState("s-1", "req-1", "你好")
	state.EventHandler = func(*messages.Event) {}
	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	_ = conn1.next(t)

	hello2 := testHello()
	hello2.ClientID = "client-2"
	if _, err := hub.Attach(newFakeConn("conn-2"), "u1", hello2); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, errAgentReplaced) {
			t.Fatalf("异 ClientID 顶替 Prompt error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("异 ClientID 顶替后旧 turn 未失败")
	}
}

// managerRegistrar 把本机 agent 注册进真实的 agents.Manager，验证端到端调度。
type managerRegistrar struct {
	mgr *agents.Manager
}

func (r managerRegistrar) RegisterRemoteAgent(agent *Agent) {
	r.mgr.RegisterAgent(agent, false)
}

func (r managerRegistrar) UnregisterRemoteAgent(agentID string) {
	r.mgr.UnregisterAgent(agentID)
}

func TestHubDrivesRemoteAgentThroughAgentsManager(t *testing.T) {
	bus := common.NewMessageBus(16)
	defer bus.Close()
	mgr := agents.NewManager(bus)
	hub := NewHub(managerRegistrar{mgr: mgr}, nil)

	conn := newFakeConn("conn-1")
	hello := &protocol.Hello{
		Version: protocol.Version,
		Agents:  []protocol.AgentProfile{{Profile: "codex", Name: "本机 Codex", Default: true}},
	}
	if _, err := hub.Attach(conn, "u1", hello); err != nil {
		t.Fatalf("Attach error = %v", err)
	}
	sub, err := bus.SubEvent()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer mgr.Stop()

	input := &messages.InputMessage{
		ID:        "req-1",
		Sender:    &messages.Sender{Session: "s-1", Channel: "ws", AccountID: "u1", SenderID: "u1", ChatID: "c1"},
		Content:   "你好",
		AgentName: "local:u1:codex",
		Metadata:  messages.NewMetaData(),
	}
	if err := bus.PushInptMessage(context.Background(), input); err != nil {
		t.Fatal(err)
	}

	// 本机应收到 turn.start；服务端应把事件转发回总线
	start := conn.next(t)
	if start.Type != protocol.TypeTurnStart || start.ReqID != "req-1" {
		t.Fatalf("turn.start = %+v", start)
	}
	reply := messages.NewEvent(messages.EventMessageCompleted)
	reply.Message = &messages.Message{Role: messages.RoleAssistant, Content: "你好呀"}
	frame := protocol.NewEnvelope(protocol.TypeTurnEvent)
	frame.AgentID = "local:u1:codex"
	frame.ReqID = "req-1"
	frame.WithData(&protocol.TurnEvent{Event: reply})
	hub.HandleFrame("conn-1", frame)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ev, ok := sub.Consume(ctx)
	if !ok || ev == nil || ev.Type != messages.EventMessageCompleted || ev.Message.Content != "你好呀" {
		t.Fatalf("总线事件 = %+v", ev)
	}
	if ev.ReqID != "req-1" || ev.Sender == nil || ev.Sender.Session != "s-1" {
		t.Fatalf("总线事件上下文 = %+v", ev)
	}

	completed := protocol.NewEnvelope(protocol.TypeTurnCompleted)
	completed.AgentID = "local:u1:codex"
	completed.ReqID = "req-1"
	hub.HandleFrame("conn-1", completed)

	ev, ok = sub.Consume(ctx)
	if !ok || ev == nil || ev.Type != messages.EventFinished {
		t.Fatalf("应发布 finished 事件，实际 %+v", ev)
	}
}
