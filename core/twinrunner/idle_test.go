package twinrunner

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/types"
	"github.com/kinwyb/buibuiCodex/core/ws/server"
)

func discardIdleLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func idleTracked(manager *IdleManager, userID string) bool {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	_, ok := manager.tracked[userID]
	return ok
}

func TestIdleManagerClosesIdleRunnerPage(t *testing.T) {
	var mu sync.Mutex
	var closes []CloseRequest
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions/close" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req CloseRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode close: %v", err)
		}
		mu.Lock()
		closes = append(closes, req)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	manager := NewIdleManager(IdleManagerOptions{
		Client:    NewClient(runner.URL, "secret", time.Second),
		IdleClose: 10 * time.Minute,
		Logger:    discardIdleLogger(),
	})
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	manager.now = func() time.Time { return base }
	manager.Track("u1")

	manager.scan(base.Add(9 * time.Minute))
	mu.Lock()
	if len(closes) != 0 {
		mu.Unlock()
		t.Fatalf("空闲未到不应关闭: %+v", closes)
	}
	mu.Unlock()

	manager.scan(base.Add(10 * time.Minute))
	mu.Lock()
	if len(closes) != 1 {
		mu.Unlock()
		t.Fatalf("空闲到期应关闭一次, got %+v", closes)
	}
	got := closes[0]
	mu.Unlock()
	if got.UserID != "u1" || got.Reason != "idle" {
		t.Fatalf("CloseRequest = %+v", got)
	}
	if idleTracked(manager, "u1") {
		t.Fatal("空闲关闭后应从跟踪表移除")
	}

	manager.scan(base.Add(20 * time.Minute))
	mu.Lock()
	defer mu.Unlock()
	if len(closes) != 1 {
		t.Fatalf("已关闭用户不应重复关闭: %+v", closes)
	}
}

func TestIdleManagerSkipsActiveTask(t *testing.T) {
	var calls atomic.Int32
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	var active atomic.Bool
	active.Store(true)
	manager := NewIdleManager(IdleManagerOptions{
		Client:    NewClient(runner.URL, "secret", time.Second),
		IdleClose: 10 * time.Minute,
		HasActiveTask: func(string) bool {
			return active.Load()
		},
		Logger: discardIdleLogger(),
	})
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	manager.now = func() time.Time { return base }
	manager.Track("u1")

	manager.scan(base.Add(time.Hour))
	if calls.Load() != 0 {
		t.Fatalf("活动任务期间不应关闭 runner 页面, close calls = %d", calls.Load())
	}
	if !idleTracked(manager, "u1") {
		t.Fatal("活动任务期间应保留跟踪")
	}

	active.Store(false)
	manager.scan(base.Add(time.Hour))
	if calls.Load() != 1 {
		t.Fatalf("任务结束后应关闭页面, close calls = %d", calls.Load())
	}
}

func TestIdleManagerRetriesCloseFailure(t *testing.T) {
	var attempts atomic.Int32
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"ok":false,"error":"open_failed"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	manager := NewIdleManager(IdleManagerOptions{
		Client:    NewClient(runner.URL, "secret", time.Second),
		IdleClose: 10 * time.Minute,
		Logger:    discardIdleLogger(),
	})
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	manager.now = func() time.Time { return base }
	manager.Track("u1")

	manager.scan(base.Add(time.Hour))
	if attempts.Load() != 1 {
		t.Fatalf("close attempts = %d, want 1", attempts.Load())
	}
	if !idleTracked(manager, "u1") {
		t.Fatal("关闭失败后应保留跟踪以便下轮重试")
	}

	manager.scan(base.Add(2 * time.Hour))
	if attempts.Load() != 2 {
		t.Fatalf("close attempts = %d, want 2", attempts.Load())
	}
	if idleTracked(manager, "u1") {
		t.Fatal("关闭成功后应移除跟踪")
	}
}

func TestIdleManagerTaskEventsRefreshActivity(t *testing.T) {
	var closes atomic.Int32
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		closes.Add(1)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	manager := NewIdleManager(IdleManagerOptions{
		Client:    NewClient(runner.URL, "secret", time.Second),
		IdleClose: 10 * time.Minute,
		Logger:    discardIdleLogger(),
	})
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	current := base
	manager.now = func() time.Time { return current }
	manager.Track("u1")
	current = base.Add(5 * time.Minute)
	manager.TaskStarted("u1")
	current = base.Add(8 * time.Minute)
	manager.TaskEnded("u1")
	manager.TaskStarted("nobody")
	if idleTracked(manager, "nobody") {
		t.Fatal("未跟踪用户不应被 TaskStarted 加入跟踪表")
	}

	manager.scan(base.Add(17 * time.Minute))
	if closes.Load() != 0 {
		t.Fatalf("活跃时间已刷新，不应在 9 分钟时关闭: closes=%d", closes.Load())
	}
	manager.scan(base.Add(18 * time.Minute))
	if closes.Load() != 1 {
		t.Fatalf("空闲满 10 分钟应关闭: closes=%d", closes.Load())
	}
}

func TestIdleManagerExecutorRevoked(t *testing.T) {
	closes := make(chan CloseRequest, 4)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CloseRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode close: %v", err)
		}
		closes <- req
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	manager := NewIdleManager(IdleManagerOptions{
		Client:    NewClient(runner.URL, "secret", time.Second),
		IdleClose: 10 * time.Minute,
		Logger:    discardIdleLogger(),
	})
	manager.Track("u1")
	manager.ExecutorRevoked("u1", ViewerID("u1"))
	select {
	case req := <-closes:
		if req.UserID != "u1" || req.Reason != "revoked" {
			t.Fatalf("CloseRequest = %+v", req)
		}
	case <-time.After(time.Second):
		t.Fatal("twin 执行器被接管后未调用 close(revoked)")
	}
	if idleTracked(manager, "u1") {
		t.Fatal("执行器被接管后应移除跟踪")
	}

	manager.Track("u2")
	manager.ExecutorRevoked("u2", "viewer-employee")
	select {
	case req := <-closes:
		t.Fatalf("非 twin 执行器接管不应关闭 runner: %+v", req)
	default:
	}
	if !idleTracked(manager, "u2") {
		t.Fatal("非 twin 执行器接管不应移除 runner 跟踪")
	}

	manager.ExecutorRevoked("u3", ViewerID("u3"))
	select {
	case req := <-closes:
		t.Fatalf("未跟踪用户不应关闭 runner: %+v", req)
	default:
	}
}

func TestIdleManagerRunScansAndStops(t *testing.T) {
	closes := make(chan CloseRequest, 1)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CloseRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode close: %v", err)
		}
		closes <- req
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	manager := NewIdleManager(IdleManagerOptions{
		Client:     NewClient(runner.URL, "secret", time.Second),
		IdleClose:  10 * time.Minute,
		ScanPeriod: 5 * time.Millisecond,
		Logger:     discardIdleLogger(),
	})
	base := time.Now()
	manager.now = func() time.Time { return base }
	manager.Track("u1")
	manager.now = func() time.Time { return base.Add(time.Hour) }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		manager.Run(ctx)
		close(done)
	}()
	select {
	case req := <-closes:
		if req.UserID != "u1" || req.Reason != "idle" {
			t.Fatalf("CloseRequest = %+v", req)
		}
	case <-time.After(time.Second):
		t.Fatal("Run 未执行空闲回收")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run 未随 ctx 退出")
	}
}

func TestIdleManagerWithWSServerClosesAfterTaskEnds(t *testing.T) {
	msgBus := bus.NewMessageBus(16)
	t.Cleanup(func() { _ = msgBus.Close() })

	openCalled := make(chan struct{}, 1)
	closes := make(chan CloseRequest, 1)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions/open":
			openCalled <- struct{}{}
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/sessions/close":
			var req CloseRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode close: %v", err)
			}
			closes <- req
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			t.Errorf("unexpected runner path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(runner.Close)

	client := NewClient(runner.URL, "secret", time.Second)
	var wsServer *server.Server
	manager := NewIdleManager(IdleManagerOptions{
		Client:    client,
		IdleClose: 10 * time.Minute,
		HasActiveTask: func(userID string) bool {
			return wsServer != nil && wsServer.HasActiveDelegatedTask(userID)
		},
		Logger: discardIdleLogger(),
	})
	base := time.Now()
	manager.now = func() time.Time { return base }
	wsServer, port := startIdleWSServer(t, msgBus, manager)

	exec := NewExecutor(ExecutorOptions{
		Web:            wsServer,
		Client:         client,
		Tokens:         TokenProviderFunc(func(context.Context, string) (string, error) { return "token-u1", nil }),
		Idle:           manager,
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})
	type delegateResult struct {
		result *types.DelegationResult
		err    error
	}
	resultCh := make(chan delegateResult, 1)
	go func() {
		result, err := exec.Delegate(context.Background(), types.DelegationRequest{
			UserID:  "u1",
			Content: "查询今天的订单",
			Mode:    types.DelegationModeRead,
			Origin:  types.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
		})
		resultCh <- delegateResult{result: result, err: err}
	}()
	select {
	case <-openCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("runner open 未被调用")
	}
	_ = dialExecutorPage(t, port, ViewerID("u1"), "read")
	var res delegateResult
	select {
	case res = <-resultCh:
	case <-time.After(3 * time.Second):
		t.Fatal("Delegate 未返回")
	}
	if res.err != nil {
		t.Fatalf("Delegate error = %v", res.err)
	}
	if !idleTracked(manager, "u1") {
		t.Fatal("runner 页面打开后应被 IdleManager 跟踪")
	}
	if !wsServer.HasActiveDelegatedTask("u1") {
		t.Fatal("任务运行中 HasActiveDelegatedTask 应为 true")
	}

	manager.scan(base.Add(20 * time.Minute))
	select {
	case req := <-closes:
		t.Fatalf("任务运行中不应关闭 runner 页面: %+v", req)
	default:
	}

	if err := msgBus.PublishEvent(context.Background(), &types.Event{
		ReqID: res.result.TaskID,
		Type:  types.EventFinished,
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for wsServer.HasActiveDelegatedTask("u1") {
		if time.Now().After(deadline) {
			t.Fatal("EventFinished 后任务仍处于活动状态")
		}
		time.Sleep(10 * time.Millisecond)
	}

	manager.scan(base.Add(20 * time.Minute))
	select {
	case req := <-closes:
		if req.UserID != "u1" || req.Reason != "idle" {
			t.Fatalf("CloseRequest = %+v", req)
		}
	case <-time.After(time.Second):
		t.Fatal("任务结束后未按 idle 关闭 runner 页面")
	}
}

func TestIdleManagerWithWSServerClosesOnExecutorRevoked(t *testing.T) {
	msgBus := bus.NewMessageBus(16)
	t.Cleanup(func() { _ = msgBus.Close() })

	closes := make(chan CloseRequest, 1)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CloseRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode close: %v", err)
		}
		closes <- req
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	manager := NewIdleManager(IdleManagerOptions{
		Client:    NewClient(runner.URL, "secret", time.Second),
		IdleClose: 10 * time.Minute,
		Logger:    discardIdleLogger(),
	})
	_, port := startIdleWSServer(t, msgBus, manager)
	manager.Track("u1")

	_ = dialExecutorPage(t, port, ViewerID("u1"), "read")
	_ = dialExecutorPage(t, port, "viewer-employee", "read")

	select {
	case req := <-closes:
		if req.UserID != "u1" || req.Reason != "revoked" {
			t.Fatalf("CloseRequest = %+v", req)
		}
	case <-time.After(time.Second):
		t.Fatal("员工浏览器接管 twin 执行器后未调用 close(revoked)")
	}
	if idleTracked(manager, "u1") {
		t.Fatal("执行器被接管后应移除跟踪")
	}
}

func startIdleWSServer(t *testing.T, msgBus *bus.MessageBus, observer server.DelegationObserver) (*server.Server, int) {
	t.Helper()
	port := freeTCPPort(t)
	wsServer := server.New(server.Options{
		Config: &config.WebSocketConfig{
			Enabled:    true,
			Host:       "127.0.0.1",
			Port:       port,
			Path:       "/ws",
			SendBuffer: 16,
		},
		Delegation:         &config.DelegationConfig{Enabled: true},
		Bus:                msgBus,
		Channel:            "ws",
		DelegationObserver: observer,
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
	return wsServer, port
}
