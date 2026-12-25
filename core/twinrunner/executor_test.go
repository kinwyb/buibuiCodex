package twinrunner

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/core/ws/server"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	delegationtypes "github.com/kinwyb/buibuiCodex/internal/delegation"
)

// fakeRunner 模拟本机 runner 控制面，记录 open/close/sessions 调用。
type fakeRunner struct {
	mu         sync.Mutex
	available  bool
	localAgent string
	sessions   []SessionInfo
	openFn     func(userID, mode string) error
	closeFn    func(userID, reason string)
	openCalls  int
	closeCalls []closeCall
}

type closeCall struct {
	userID string
	reason string
}

func (f *fakeRunner) Available(string) bool { return f.available }
func (f *fakeRunner) LocalAgentID(string) string {
	return f.localAgent
}
func (f *fakeRunner) Open(_ context.Context, userID, mode string) error {
	f.mu.Lock()
	f.openCalls++
	fn := f.openFn
	f.mu.Unlock()
	if fn != nil {
		return fn(userID, mode)
	}
	return nil
}
func (f *fakeRunner) Close(_ context.Context, userID, reason string) error {
	f.mu.Lock()
	f.closeCalls = append(f.closeCalls, closeCall{userID: userID, reason: reason})
	fn := f.closeFn
	f.mu.Unlock()
	if fn != nil {
		fn(userID, reason)
	}
	return nil
}
func (f *fakeRunner) Sessions(context.Context, string) ([]SessionInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SessionInfo(nil), f.sessions...), nil
}

func (f *fakeRunner) openCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.openCalls
}

func (f *fakeRunner) lastCloseReason() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.closeCalls) == 0 {
		return ""
	}
	return f.closeCalls[len(f.closeCalls)-1].reason
}

func TestExecutorUsesActiveExecutorWithoutCallingRunner(t *testing.T) {
	wsServer, port, msgBus := startTwinRunnerWSServer(t, true)
	dialExecutorPage(t, port, "viewer-employee", "read")

	runner := &fakeRunner{available: true, localAgent: "local:u1:twin"}
	sub, err := msgBus.SubInputMessage()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	exec := NewExecutor(ExecutorOptions{
		Web:            wsServer,
		Runner:         runner,
		ReadyTimeout:   time.Second,
		RequestTimeout: time.Second,
	})
	result, err := exec.Delegate(context.Background(), &messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询今天的订单",
		Mode:    messages.DelegationModeRead,
		Origin:  messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
	})
	if err != nil {
		t.Fatalf("Delegate error = %v", err)
	}
	if result == nil || result.SessionID != "ws_u1_twin_viewer-employee" {
		t.Fatalf("Delegate result = %+v", result)
	}
	if runner.openCount() != 0 {
		t.Fatalf("有在线执行器时不应调用本机 runner，open calls = %d", runner.openCount())
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	msg, ok := sub.Consume(ctx)
	if !ok || msg == nil {
		t.Fatal("未发布委派任务")
	}
	if msg.Delegation == nil || msg.Delegation.TargetID != "viewer-employee" {
		t.Fatalf("委派目标不正确: %+v", msg.Delegation)
	}
	if msg.AgentName != "local:u1:twin" {
		t.Fatalf("Web 执行器在线且本机 profile 在线时应优先本地 agent，实际 %q", msg.AgentName)
	}
}

// TestExecutorLocalAgentOverridesChannelDefault 本地 agent 在线即优先本地执行：
// 渠道账号的 default_agent 会随消息带进来，不能挡住本地 agent；与是否启用 runner 无关。
func TestExecutorLocalAgentOverridesChannelDefault(t *testing.T) {
	wsServer, port, msgBus := startTwinRunnerWSServer(t, true)
	dialExecutorPage(t, port, "viewer-employee", "read")

	sub, err := msgBus.SubInputMessage()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	exec := NewExecutor(ExecutorOptions{
		Web:            wsServer,
		Runner:         &fakeRunner{available: false, localAgent: "local:u1:codex"},
		ReadyTimeout:   time.Second,
		RequestTimeout: time.Second,
	})
	if _, err := exec.Delegate(context.Background(), &messages.DelegationRequest{
		UserID:    "u1",
		Content:   "我桌面有哪些文件",
		Mode:      messages.DelegationModeRead,
		AgentName: "codex",
		Origin:    messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "1", SenderID: "wx-u1"},
	}); err != nil {
		t.Fatalf("Delegate error = %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	msg, ok := sub.Consume(ctx)
	if !ok || msg == nil {
		t.Fatal("未发布委派任务")
	}
	if msg.AgentName != "local:u1:codex" {
		t.Fatalf("本地 agent 在线时应覆盖渠道默认 agent，实际 %q", msg.AgentName)
	}
}

// TestExecutorKeepsChannelDefaultWhenLocalOffline 本地 agent 不在线时保留渠道默认 agent 走服务端。
func TestExecutorKeepsChannelDefaultWhenLocalOffline(t *testing.T) {
	wsServer, port, msgBus := startTwinRunnerWSServer(t, true)
	dialExecutorPage(t, port, "viewer-employee", "read")

	sub, err := msgBus.SubInputMessage()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	exec := NewExecutor(ExecutorOptions{
		Web:            wsServer,
		Runner:         &fakeRunner{available: false},
		ReadyTimeout:   time.Second,
		RequestTimeout: time.Second,
	})
	if _, err := exec.Delegate(context.Background(), &messages.DelegationRequest{
		UserID:    "u1",
		Content:   "查询今天的订单",
		Mode:      messages.DelegationModeRead,
		AgentName: "codex",
	}); err != nil {
		t.Fatalf("Delegate error = %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	msg, ok := sub.Consume(ctx)
	if !ok || msg == nil {
		t.Fatal("未发布委派任务")
	}
	if msg.AgentName != "codex" {
		t.Fatalf("本地 agent 不在线时应保留渠道默认 agent，实际 %q", msg.AgentName)
	}
}

func TestExecutorOpensRunnerAndDelegates(t *testing.T) {
	wsServer, port, msgBus := startTwinRunnerWSServer(t, true)
	sub, err := msgBus.SubInputMessage()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	openCalled := make(chan string, 1)
	dialDone := make(chan struct{})
	runner := &fakeRunner{
		available:  true,
		localAgent: "local:u1:twin",
		openFn: func(_, mode string) error {
			openCalled <- mode
			go func() {
				defer close(dialDone)
				dialExecutorPage(t, port, common.ViewerID("u1"), "read")
			}()
			return nil
		},
	}
	exec := NewExecutor(ExecutorOptions{
		Web:            wsServer,
		Runner:         runner,
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})

	result, err := exec.Delegate(context.Background(), &messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询今天的订单",
		Mode:    messages.DelegationModeRead,
		Origin:  messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
	})
	if err != nil {
		t.Fatalf("Delegate error = %v", err)
	}
	<-dialDone
	viewerID := common.ViewerID("u1")
	if result == nil || result.SessionID != "ws_u1_twin_"+viewerID {
		t.Fatalf("Delegate result = %+v", result)
	}
	if mode := <-openCalled; mode != "read" {
		t.Fatalf("open mode = %q, want read", mode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	msg, ok := sub.Consume(ctx)
	if !ok || msg == nil {
		t.Fatal("未发布委派任务")
	}
	if msg.Delegation == nil || msg.Delegation.TargetID != viewerID {
		t.Fatalf("委派目标不正确: %+v", msg.Delegation)
	}
	if msg.AgentName != "local:u1:twin" {
		t.Fatalf("委派应使用本机数字分身 profile，实际 %q", msg.AgentName)
	}
}

func TestExecutorOfflineOrNoRunnerReturnsTwinOffline(t *testing.T) {
	wsServer, _, _ := startTwinRunnerWSServer(t, true)
	cases := []struct {
		name   string
		runner LocalRunner
	}{
		{"runner offline", &fakeRunner{available: false}},
		{"runner missing", nil},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			exec := NewExecutor(ExecutorOptions{
				Web:            wsServer,
				Runner:         tt.runner,
				ReadyTimeout:   time.Second,
				RequestTimeout: time.Second,
			})
			_, err := exec.Delegate(context.Background(), &messages.DelegationRequest{
				UserID:  "u1",
				Content: "查询订单",
				Mode:    messages.DelegationModeRead,
			})
			if !errors.Is(err, ErrTwinOffline) {
				t.Fatalf("Delegate error = %v, want ErrTwinOffline", err)
			}
		})
	}
}

func TestExecutorRejectsDisabledAndInvalidRequests(t *testing.T) {
	disabled := server.New(server.Options{
		Config:     &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Delegation: &config.DelegationConfig{Enabled: false},
	})
	runner := &fakeRunner{available: true}
	exec := NewExecutor(ExecutorOptions{
		Web:            disabled,
		Runner:         runner,
		ReadyTimeout:   time.Second,
		RequestTimeout: time.Second,
	})
	validReq := messages.DelegationRequest{UserID: "u1", Content: "q", Mode: messages.DelegationModeRead}
	if _, err := exec.Delegate(context.Background(), &validReq); !errors.Is(err, messages.ErrDelegationDisabled) {
		t.Fatalf("disabled error = %v, want ErrDelegationDisabled", err)
	}

	enabled := server.New(server.Options{
		Config:     &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Delegation: &config.DelegationConfig{Enabled: true},
	})
	exec = NewExecutor(ExecutorOptions{
		Web:            enabled,
		Runner:         runner,
		ReadyTimeout:   time.Second,
		RequestTimeout: time.Second,
	})
	tests := []struct {
		name string
		req  messages.DelegationRequest
		want error
	}{
		{"empty user", messages.DelegationRequest{Content: "q"}, messages.ErrIdentityInvalid},
		{"empty content", messages.DelegationRequest{UserID: "u1"}, messages.ErrContentRequired},
		{"invalid mode", messages.DelegationRequest{UserID: "u1", Content: "q", Mode: "write"}, messages.ErrExecutorModeUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := exec.Delegate(context.Background(), &tt.req); !errors.Is(err, tt.want) {
				t.Fatalf("Delegate error = %v, want %v", err, tt.want)
			}
		})
	}
	if runner.openCount() != 0 {
		t.Fatalf("invalid/disabled paths called runner %d times", runner.openCount())
	}
}

func TestExecutorReadyTimeoutClosesRunnerPage(t *testing.T) {
	wsServer, _, _ := startTwinRunnerWSServer(t, true)
	runner := &fakeRunner{available: true, localAgent: "local:u1:twin"}
	exec := NewExecutor(ExecutorOptions{
		Web:            wsServer,
		Runner:         runner,
		ReadyTimeout:   30 * time.Millisecond,
		RequestTimeout: time.Second,
	})
	_, err := exec.Delegate(context.Background(), &messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询订单",
		Mode:    messages.DelegationModeRead,
	})
	if !errors.Is(err, ErrRunnerReadyTimeout) {
		t.Fatalf("Delegate error = %v, want ErrRunnerReadyTimeout", err)
	}
	if !errors.Is(err, server.ErrWaitExecutorTimeout) {
		t.Fatalf("Delegate error = %v, want wrapped ErrWaitExecutorTimeout", err)
	}
	waitFor(t, func() bool { return runner.lastCloseReason() == "ready_timeout" })
}

func TestExecutorSingleFlightForSameUser(t *testing.T) {
	wsServer, port, msgBus := startTwinRunnerWSServer(t, true)
	sub, err := msgBus.SubInputMessage()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	var openCalls atomic.Int32
	releaseOpen := make(chan struct{})
	openStarted := make(chan struct{}, 2)
	runner := &fakeRunner{
		available:  true,
		localAgent: "local:u1:twin",
		openFn: func(_, _ string) error {
			openCalls.Add(1)
			openStarted <- struct{}{}
			<-releaseOpen
			return nil
		},
	}
	exec := NewExecutor(ExecutorOptions{
		Web:            wsServer,
		Runner:         runner,
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})

	type delegateResult struct {
		result *messages.DelegationResult
		err    error
	}
	results := make(chan delegateResult, 2)
	delegate := func() {
		result, err := exec.Delegate(context.Background(), &messages.DelegationRequest{
			UserID:  "u1",
			Content: "查询今天的订单",
			Mode:    messages.DelegationModeRead,
			Origin:  messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
		})
		results <- delegateResult{result: result, err: err}
	}
	go delegate()
	<-openStarted
	go delegate()
	time.Sleep(20 * time.Millisecond)
	close(releaseOpen)

	viewerID := common.ViewerID("u1")
	dialExecutorPage(t, port, viewerID, "read")
	for i := 0; i < 2; i++ {
		select {
		case res := <-results:
			if res.err != nil {
				t.Fatalf("Delegate #%d error = %v", i+1, res.err)
			}
			if res.result == nil || res.result.SessionID != "ws_u1_twin_"+viewerID {
				t.Fatalf("Delegate #%d result = %+v", i+1, res.result)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("Delegate #%d 未返回", i+1)
		}
	}
	if openCalls.Load() != 1 {
		t.Fatalf("同用户并发应只 open 一次，实际 %d", openCalls.Load())
	}
}

func TestExecutorSupersededByEmployeeBrowser(t *testing.T) {
	wsServer, port, _ := startTwinRunnerWSServer(t, true)
	openCalled := make(chan struct{}, 1)
	runner := &fakeRunner{
		available:  true,
		localAgent: "local:u1:twin",
		openFn: func(_, _ string) error {
			openCalled <- struct{}{}
			return nil
		},
	}
	exec := NewExecutor(ExecutorOptions{
		Web:            wsServer,
		Runner:         runner,
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})

	type delegateResult struct {
		result *messages.DelegationResult
		err    error
	}
	resultCh := make(chan delegateResult, 1)
	go func() {
		result, err := exec.Delegate(context.Background(), &messages.DelegationRequest{
			UserID:  "u1",
			Content: "查询今天的订单",
			Mode:    messages.DelegationModeRead,
			Origin:  messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
		})
		resultCh <- delegateResult{result: result, err: err}
	}()
	<-openCalled
	dialExecutorPage(t, port, "viewer-employee", "read")

	select {
	case res := <-resultCh:
		if res.err != nil {
			t.Fatalf("Delegate error = %v", res.err)
		}
		if res.result == nil || res.result.SessionID != "ws_u1_twin_viewer-employee" {
			t.Fatalf("Delegate result = %+v", res.result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("员工浏览器上线后 Delegate 未返回")
	}
	waitFor(t, func() bool { return runner.lastCloseReason() == "superseded" })
}

func TestResumeDelegationReusesRunnerSession(t *testing.T) {
	wsServer, port, _ := startTwinRunnerWSServer(t, true)
	runner := &fakeRunner{
		available:  true,
		localAgent: "local:u1:twin",
		sessions:   []SessionInfo{{UserID: "u1", ViewerID: common.ViewerID("u1"), State: "open"}},
	}
	exec := NewExecutor(ExecutorOptions{
		Web:            wsServer,
		Runner:         runner,
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})

	dialDone := make(chan struct{})
	go func() {
		defer close(dialDone)
		dialExecutorPage(t, port, common.ViewerID("u1"), "read")
	}()
	d, err := exec.ResumeDelegation(context.Background(), delegationtypes.ResumeRequest{
		UserID:     "u1",
		Delegation: messages.DelegationContext{TaskID: "t1", Mode: messages.DelegationModeRead},
	})
	if err != nil {
		t.Fatalf("ResumeDelegation error = %v", err)
	}
	<-dialDone
	if d.TargetID != common.ViewerID("u1") {
		t.Fatalf("resume target = %q", d.TargetID)
	}
	if runner.openCount() != 0 {
		t.Fatalf("已有本机页面不应再次 open，open calls = %d", runner.openCount())
	}
}

func TestEnsureReusesActiveExecutorInsideSingleflight(t *testing.T) {
	wsServer, port, _ := startTwinRunnerWSServer(t, true)
	dialExecutorPage(t, port, "viewer-employee", "read")

	runner := &fakeRunner{available: true, localAgent: "local:u1:twin"}
	exec := NewExecutor(ExecutorOptions{
		Web:            wsServer,
		Runner:         runner,
		ReadyTimeout:   time.Second,
		RequestTimeout: time.Second,
	})
	_, err := exec.ensure(context.Background(), "u1", messages.DelegationModeRead, false)
	if !errors.Is(err, errActiveExecutor) {
		t.Fatalf("ensure error = %v, want errActiveExecutor", err)
	}
	if runner.openCount() != 0 {
		t.Fatalf("active executor re-check called runner %d times", runner.openCount())
	}
}

// ---- ws 测试辅助 ----

func startTwinRunnerWSServer(t *testing.T, delegationEnabled bool) (*server.Server, int, *common.MessageBus) {
	t.Helper()
	msgBus := common.NewMessageBus(16)
	t.Cleanup(func() { _ = msgBus.Close() })
	port := freeTCPPort(t)
	wsServer := server.New(server.Options{
		Config: &config.WebSocketConfig{
			Enabled:    true,
			Host:       "127.0.0.1",
			Port:       port,
			Path:       "/ws",
			SendBuffer: 16,
		},
		Delegation: &config.DelegationConfig{Enabled: delegationEnabled},
		Bus:        msgBus,
		Channel:    "ws",
		Authenticator: func(string) (string, string, bool) {
			return "u1", "", true
		},
	})
	if err := wsServer.Start(context.Background()); err != nil {
		t.Fatalf("start ws server: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = wsServer.Stop(ctx)
	})
	waitTCP(t, port)
	return wsServer, port, msgBus
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func waitTCP(t *testing.T, port int) {
	t.Helper()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(3 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("ws server not ready at %s: %v", addr, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func dialExecutorPage(t *testing.T, port int, viewerID, mode string) *websocket.Conn {
	t.Helper()
	url := fmt.Sprintf("ws://127.0.0.1:%d/ws?token=tk&viewerID=%s", port, viewerID)
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read hello: %v", err)
	}
	env, body := protocol.DecodeEnvelope(raw)
	if body != nil || env.Type != protocol.TypeHello {
		t.Fatalf("hello envelope = %+v body=%+v", env, body)
	}

	ready := protocol.NewEnvelope(protocol.KindClient, protocol.TypeExecutorReady).WithData(&protocol.ExecutorReadyData{
		TargetID:      viewerID,
		Mode:          mode,
		UIReady:       true,
		BridgeVersion: 1,
	})
	if err := conn.WriteJSON(ready); err != nil {
		t.Fatalf("write executor.ready: %v", err)
	}
	_, raw, err = conn.ReadMessage()
	if err != nil {
		t.Fatalf("read ack: %v", err)
	}
	env, body = protocol.DecodeEnvelope(raw)
	if body != nil || env.Type != protocol.TypeAck {
		t.Fatalf("ack envelope = %+v body=%+v", env, body)
	}
	var ack protocol.AckData
	if err := env.DecodeData(&ack); err != nil || !ack.OK {
		t.Fatalf("ack data = %+v err=%v", ack, err)
	}
	return conn
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("等待条件超时")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
