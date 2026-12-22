package twinrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/core/ws/server"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	delegationtypes "github.com/kinwyb/buibuiCodex/internal/delegation"
)

func TestExecutorUsesActiveExecutorWithoutCallingRunner(t *testing.T) {
	wsServer, port, msgBus := startTwinRunnerWSServer(t, true)
	_ = dialExecutorPage(t, port, "viewer-employee", "read")

	var tokenCalls, runnerCalls atomic.Int32
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		runnerCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(runner.Close)

	sub, err := msgBus.SubscribeInput()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	exec := NewExecutor(ExecutorOptions{
		Web:    wsServer,
		Client: NewClient(runner.URL, "secret", time.Second),
		Tokens: TokenProviderFunc(func(context.Context, string) (string, error) {
			tokenCalls.Add(1)
			return "token-u1", nil
		}),
		ReadyTimeout:   time.Second,
		RequestTimeout: time.Second,
	})
	result, err := exec.Delegate(context.Background(), messages.DelegationRequest{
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
	if tokenCalls.Load() != 0 || runnerCalls.Load() != 0 {
		t.Fatalf("token calls = %d, runner calls = %d; want 0/0", tokenCalls.Load(), runnerCalls.Load())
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
}

func TestExecutorOpensRunnerAndDelegates(t *testing.T) {
	wsServer, port, msgBus := startTwinRunnerWSServer(t, true)
	sub, err := msgBus.SubscribeInput()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	var tokenCalls atomic.Int32
	openCalled := make(chan OpenRequest, 1)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions/open" {
			t.Errorf("unexpected runner path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req OpenRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode open request: %v", err)
		}
		openCalled <- req
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	exec := NewExecutor(ExecutorOptions{
		Web:    wsServer,
		Client: NewClient(runner.URL, "secret", 2*time.Second),
		Tokens: TokenProviderFunc(func(context.Context, string) (string, error) {
			tokenCalls.Add(1)
			return "token-u1", nil
		}),
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})

	type delegateResult struct {
		result *messages.DelegationResult
		err    error
	}
	resultCh := make(chan delegateResult, 1)
	go func() {
		result, err := exec.Delegate(context.Background(), messages.DelegationRequest{
			UserID:  "u1",
			Content: "查询今天的订单",
			Mode:    messages.DelegationModeRead,
			Origin:  messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
		})
		resultCh <- delegateResult{result: result, err: err}
	}()

	var openReq OpenRequest
	select {
	case openReq = <-openCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("runner open 未被调用")
	}
	if openReq.UserID != "u1" || openReq.Token != "token-u1" || openReq.Mode != "read" {
		t.Fatalf("OpenRequest = %+v", openReq)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("token calls = %d, want 1", tokenCalls.Load())
	}

	viewerID := ViewerID("u1")
	_ = dialExecutorPage(t, port, viewerID, "read")

	select {
	case res := <-resultCh:
		if res.err != nil {
			t.Fatalf("Delegate error = %v", res.err)
		}
		if res.result == nil || res.result.SessionID != "ws_u1_twin_"+viewerID {
			t.Fatalf("Delegate result = %+v", res.result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("executor.ready 后 Delegate 未返回")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	msg, ok := sub.Consume(ctx)
	if !ok || msg == nil {
		t.Fatal("未发布委派任务")
	}
	if msg.Delegation == nil || msg.Delegation.TargetID != viewerID {
		t.Fatalf("runner 委派目标不正确: %+v", msg.Delegation)
	}
}

func TestExecutorRejectsDisabledAndInvalidRequests(t *testing.T) {
	disabled := server.New(server.Options{
		Config:     &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Delegation: &config.DelegationConfig{Enabled: false},
	})
	var tokenCalls, runnerCalls atomic.Int32
	tokens := TokenProviderFunc(func(context.Context, string) (string, error) {
		tokenCalls.Add(1)
		return "token", nil
	})
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		runnerCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(runner.Close)
	exec := NewExecutor(ExecutorOptions{
		Web:            disabled,
		Client:         NewClient(runner.URL, "secret", time.Second),
		Tokens:         tokens,
		ReadyTimeout:   time.Second,
		RequestTimeout: time.Second,
	})
	validReq := messages.DelegationRequest{UserID: "u1", Content: "q", Mode: messages.DelegationModeRead}
	if _, err := exec.Delegate(context.Background(), validReq); !errors.Is(err, delegation.ErrDelegationDisabled) {
		t.Fatalf("disabled error = %v, want ErrDelegationDisabled", err)
	}

	enabled := server.New(server.Options{
		Config:     &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Delegation: &config.DelegationConfig{Enabled: true},
	})
	exec = NewExecutor(ExecutorOptions{
		Web:            enabled,
		Client:         NewClient(runner.URL, "secret", time.Second),
		Tokens:         tokens,
		ReadyTimeout:   time.Second,
		RequestTimeout: time.Second,
	})
	tests := []struct {
		name string
		req  messages.DelegationRequest
		want error
	}{
		{"empty user", messages.DelegationRequest{Content: "q"}, delegation.ErrIdentityInvalid},
		{"empty content", messages.DelegationRequest{UserID: "u1"}, delegation.ErrContentRequired},
		{"invalid mode", messages.DelegationRequest{UserID: "u1", Content: "q", Mode: "write"}, delegation.ErrExecutorModeUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := exec.Delegate(context.Background(), tt.req); !errors.Is(err, tt.want) {
				t.Fatalf("Delegate error = %v, want %v", err, tt.want)
			}
		})
	}
	if tokenCalls.Load() != 0 || runnerCalls.Load() != 0 {
		t.Fatalf("invalid/disabled paths called token=%d runner=%d", tokenCalls.Load(), runnerCalls.Load())
	}
}

func TestExecutorTokenFailureSkipsRunner(t *testing.T) {
	web := server.New(server.Options{
		Config:     &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Delegation: &config.DelegationConfig{Enabled: true},
	})
	var runnerCalls atomic.Int32
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		runnerCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(runner.Close)

	tokenErr := errors.New("token service down")
	tests := []struct {
		name           string
		token          string
		tokenErr       error
		underlyingWant error
	}{
		{"error", "", tokenErr, tokenErr},
		{"empty", "", nil, nil},
		{"blank", "  ", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exec := NewExecutor(ExecutorOptions{
				Web:    web,
				Client: NewClient(runner.URL, "secret", time.Second),
				Tokens: TokenProviderFunc(func(context.Context, string) (string, error) {
					return tt.token, tt.tokenErr
				}),
				ReadyTimeout:   time.Second,
				RequestTimeout: time.Second,
			})
			_, err := exec.Delegate(context.Background(), messages.DelegationRequest{
				UserID:  "u1",
				Content: "查询订单",
				Mode:    messages.DelegationModeRead,
			})
			if !errors.Is(err, ErrTokenUnavailable) {
				t.Fatalf("Delegate error = %v, want ErrTokenUnavailable", err)
			}
			if tt.underlyingWant != nil && !errors.Is(err, tt.underlyingWant) {
				t.Fatalf("Delegate error = %v, want wrapped %v", err, tt.underlyingWant)
			}
		})
	}
	if runnerCalls.Load() != 0 {
		t.Fatalf("token failure called runner %d times", runnerCalls.Load())
	}
}

func TestExecutorPropagatesRunnerErrors(t *testing.T) {
	web := server.New(server.Options{
		Config:     &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Delegation: &config.DelegationConfig{Enabled: true},
	})
	tokens := TokenProviderFunc(func(context.Context, string) (string, error) {
		return "token-u1", nil
	})

	tests := []struct {
		name    string
		status  int
		body    string
		timeout time.Duration
		want    error
	}{
		{"429", http.StatusTooManyRequests, `{"ok":false,"error":"capacity_exhausted"}`, 0, ErrRunnerCapacityExhausted},
		{"400", http.StatusBadRequest, `{"ok":false,"error":"invalid_request"}`, 0, ErrRunnerOpenFailed},
		{"401", http.StatusUnauthorized, `{"ok":false,"error":"unauthorized"}`, 0, ErrRunnerOpenFailed},
		{"403", http.StatusForbidden, `{"ok":false,"error":"forbidden"}`, 0, ErrRunnerOpenFailed},
		{"404", http.StatusNotFound, `{"ok":false,"error":"not_found"}`, 0, ErrRunnerOpenFailed},
		{"500", http.StatusInternalServerError, `{"ok":false,"error":"open_failed"}`, 0, ErrRunnerUnavailable},
		{"network timeout", 0, "", 10 * time.Millisecond, ErrRunnerUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.timeout > 0 {
					time.Sleep(100 * time.Millisecond)
					_, _ = w.Write([]byte(`{"ok":true}`))
					return
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(runner.Close)

			timeout := time.Second
			if tt.timeout > 0 {
				timeout = tt.timeout
			}
			exec := NewExecutor(ExecutorOptions{
				Web:            web,
				Client:         NewClient(runner.URL, "secret", timeout),
				Tokens:         tokens,
				ReadyTimeout:   time.Second,
				RequestTimeout: timeout,
			})
			_, err := exec.Delegate(context.Background(), messages.DelegationRequest{
				UserID:  "u1",
				Content: "查询订单",
				Mode:    messages.DelegationModeRead,
			})
			if !errors.Is(err, tt.want) {
				t.Fatalf("Delegate error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestExecutorReadyTimeoutClosesRunnerPage(t *testing.T) {
	wsServer, _, _ := startTwinRunnerWSServer(t, true)
	openCalled := make(chan OpenRequest, 1)
	closeCalled := make(chan CloseRequest, 1)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions/open":
			var req OpenRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode open: %v", err)
			}
			openCalled <- req
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/sessions/close":
			var req CloseRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode close: %v", err)
			}
			closeCalled <- req
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			t.Errorf("unexpected runner path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(runner.Close)

	exec := NewExecutor(ExecutorOptions{
		Web:    wsServer,
		Client: NewClient(runner.URL, "secret", time.Second),
		Tokens: TokenProviderFunc(func(context.Context, string) (string, error) {
			return "token-u1", nil
		}),
		ReadyTimeout:   30 * time.Millisecond,
		RequestTimeout: time.Second,
	})
	_, err := exec.Delegate(context.Background(), messages.DelegationRequest{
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

	select {
	case req := <-openCalled:
		if req.UserID != "u1" {
			t.Fatalf("OpenRequest = %+v", req)
		}
	case <-time.After(time.Second):
		t.Fatal("runner open 未被调用")
	}
	select {
	case req := <-closeCalled:
		if req.UserID != "u1" || req.Reason != "ready_timeout" {
			t.Fatalf("CloseRequest = %+v", req)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitExecutor 超时后未调用 close(ready_timeout)")
	}
}

func TestExecutorSingleFlightForSameUser(t *testing.T) {
	wsServer, port, msgBus := startTwinRunnerWSServer(t, true)
	sub, err := msgBus.SubscribeInput()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	var tokenCalls, openCalls atomic.Int32
	tokenStarted := make(chan struct{}, 2)
	releaseToken := make(chan struct{})
	openCalled := make(chan struct{}, 2)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions/open" {
			t.Errorf("unexpected runner path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		openCalls.Add(1)
		openCalled <- struct{}{}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	exec := NewExecutor(ExecutorOptions{
		Web:    wsServer,
		Client: NewClient(runner.URL, "secret", 2*time.Second),
		Tokens: TokenProviderFunc(func(context.Context, string) (string, error) {
			tokenCalls.Add(1)
			tokenStarted <- struct{}{}
			<-releaseToken
			return "token-u1", nil
		}),
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})

	type delegateResult struct {
		result *messages.DelegationResult
		err    error
	}
	results := make(chan delegateResult, 2)
	req := messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询今天的订单",
		Mode:    messages.DelegationModeRead,
		Origin:  messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
	}
	go func() {
		result, err := exec.Delegate(context.Background(), req)
		results <- delegateResult{result: result, err: err}
	}()
	select {
	case <-tokenStarted:
	case <-time.After(time.Second):
		t.Fatal("token 未被调用")
	}
	go func() {
		result, err := exec.Delegate(context.Background(), req)
		results <- delegateResult{result: result, err: err}
	}()
	time.Sleep(20 * time.Millisecond)
	close(releaseToken)

	select {
	case <-openCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("runner open 未被调用")
	}
	viewerID := ViewerID("u1")
	_ = dialExecutorPage(t, port, viewerID, "read")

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
	if tokenCalls.Load() != 1 || openCalls.Load() != 1 {
		t.Fatalf("token calls = %d, open calls = %d; want 1/1", tokenCalls.Load(), openCalls.Load())
	}

	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		msg, ok := sub.Consume(ctx)
		cancel()
		if !ok || msg == nil {
			t.Fatalf("未收到第 %d 条委派消息", i+1)
		}
		if msg.Delegation == nil || msg.Delegation.TargetID != viewerID {
			t.Fatalf("第 %d 条委派消息目标不正确: %+v", i+1, msg.Delegation)
		}
	}

	if _, err := exec.Delegate(context.Background(), req); err != nil {
		t.Fatalf("后续 Delegate error = %v", err)
	}
	if openCalls.Load() != 1 {
		t.Fatalf("在线执行器复用后不应再次 open，open calls = %d", openCalls.Load())
	}
}

func TestExecutorWaiterContextCancelDoesNotCancelEnsure(t *testing.T) {
	wsServer, port, _ := startTwinRunnerWSServer(t, true)
	var tokenCalls, openCalls atomic.Int32
	tokenStarted := make(chan struct{}, 1)
	releaseToken := make(chan struct{})
	openCalled := make(chan struct{}, 1)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions/open" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		openCalls.Add(1)
		openCalled <- struct{}{}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	exec := NewExecutor(ExecutorOptions{
		Web:    wsServer,
		Client: NewClient(runner.URL, "secret", 2*time.Second),
		Tokens: TokenProviderFunc(func(context.Context, string) (string, error) {
			tokenCalls.Add(1)
			tokenStarted <- struct{}{}
			<-releaseToken
			return "token-u1", nil
		}),
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})

	req := messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询今天的订单",
		Mode:    messages.DelegationModeRead,
		Origin:  messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
	}
	leaderDone := make(chan error, 1)
	go func() {
		_, err := exec.Delegate(context.Background(), req)
		leaderDone <- err
	}()
	<-tokenStarted

	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	waiterDone := make(chan error, 1)
	go func() {
		_, err := exec.Delegate(waiterCtx, req)
		waiterDone <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancelWaiter()
	select {
	case err := <-waiterDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiter error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("等待方 ctx 取消后未返回")
	}

	close(releaseToken)
	select {
	case <-openCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("leader Ensure 被等待方取消")
	}
	_ = dialExecutorPage(t, port, ViewerID("u1"), "read")
	select {
	case err := <-leaderDone:
		if err != nil {
			t.Fatalf("leader Delegate error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("leader Delegate 未返回")
	}
	if tokenCalls.Load() != 1 || openCalls.Load() != 1 {
		t.Fatalf("token calls = %d, open calls = %d; want 1/1", tokenCalls.Load(), openCalls.Load())
	}
}

func TestExecutorLeaderContextCancelDoesNotCancelEnsure(t *testing.T) {
	wsServer, port, _ := startTwinRunnerWSServer(t, true)
	var tokenCalls, openCalls atomic.Int32
	tokenStarted := make(chan struct{}, 1)
	releaseToken := make(chan struct{})
	openCalled := make(chan struct{}, 1)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions/open" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		openCalls.Add(1)
		openCalled <- struct{}{}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	exec := NewExecutor(ExecutorOptions{
		Web:    wsServer,
		Client: NewClient(runner.URL, "secret", 2*time.Second),
		Tokens: TokenProviderFunc(func(context.Context, string) (string, error) {
			tokenCalls.Add(1)
			tokenStarted <- struct{}{}
			<-releaseToken
			return "token-u1", nil
		}),
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})

	req := messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询今天的订单",
		Mode:    messages.DelegationModeRead,
		Origin:  messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
	}
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderDone := make(chan error, 1)
	go func() {
		_, err := exec.Delegate(leaderCtx, req)
		leaderDone <- err
	}()
	<-tokenStarted

	waiterDone := make(chan error, 1)
	go func() {
		_, err := exec.Delegate(context.Background(), req)
		waiterDone <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancelLeader()
	select {
	case err := <-leaderDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("leader error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("leader ctx 取消后未返回")
	}

	close(releaseToken)
	select {
	case <-openCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("leader ctx 取消中断了共享 Ensure")
	}
	_ = dialExecutorPage(t, port, ViewerID("u1"), "read")
	select {
	case err := <-waiterDone:
		if err != nil {
			t.Fatalf("waiter Delegate error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("waiter Delegate 未返回")
	}
	if tokenCalls.Load() != 1 || openCalls.Load() != 1 {
		t.Fatalf("token calls = %d, open calls = %d; want 1/1", tokenCalls.Load(), openCalls.Load())
	}
}

func TestEnsureReusesActiveExecutorInsideSingleflight(t *testing.T) {
	wsServer, port, _ := startTwinRunnerWSServer(t, true)
	_ = dialExecutorPage(t, port, "viewer-employee", "read")

	var tokenCalls, openCalls atomic.Int32
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		openCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(runner.Close)
	exec := NewExecutor(ExecutorOptions{
		Web:    wsServer,
		Client: NewClient(runner.URL, "secret", time.Second),
		Tokens: TokenProviderFunc(func(context.Context, string) (string, error) {
			tokenCalls.Add(1)
			return "token-u1", nil
		}),
		ReadyTimeout:   time.Second,
		RequestTimeout: time.Second,
	})

	_, err := exec.ensure(context.Background(), "u1", messages.DelegationModeRead, false)
	if !errors.Is(err, errActiveExecutor) {
		t.Fatalf("ensure error = %v, want errActiveExecutor", err)
	}
	if tokenCalls.Load() != 0 || openCalls.Load() != 0 {
		t.Fatalf("active executor re-check called token=%d runner=%d", tokenCalls.Load(), openCalls.Load())
	}
}

func TestExecutorSupersededByEmployeeBrowser(t *testing.T) {
	wsServer, port, msgBus := startTwinRunnerWSServer(t, true)
	sub, err := msgBus.SubscribeInput()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	openCalled := make(chan struct{}, 1)
	closeCalled := make(chan CloseRequest, 1)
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
			closeCalled <- req
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			t.Errorf("unexpected runner path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(runner.Close)

	exec := NewExecutor(ExecutorOptions{
		Web:    wsServer,
		Client: NewClient(runner.URL, "secret", 2*time.Second),
		Tokens: TokenProviderFunc(func(context.Context, string) (string, error) {
			return "token-u1", nil
		}),
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})

	type delegateResult struct {
		result *messages.DelegationResult
		err    error
	}
	resultCh := make(chan delegateResult, 1)
	go func() {
		result, err := exec.Delegate(context.Background(), messages.DelegationRequest{
			UserID:  "u1",
			Content: "查询今天的订单",
			Mode:    messages.DelegationModeRead,
			Origin:  messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
		})
		resultCh <- delegateResult{result: result, err: err}
	}()

	select {
	case <-openCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("runner open 未被调用")
	}
	_ = dialExecutorPage(t, port, "viewer-employee", "read")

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
	select {
	case req := <-closeCalled:
		if req.UserID != "u1" || req.Reason != "superseded" {
			t.Fatalf("CloseRequest = %+v", req)
		}
	case <-time.After(time.Second):
		t.Fatal("员工浏览器抢占后未调用 close(superseded)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	msg, ok := sub.Consume(ctx)
	if !ok || msg == nil {
		t.Fatal("未发布委派任务")
	}
	if msg.Delegation == nil || msg.Delegation.TargetID != "viewer-employee" {
		t.Fatalf("任务应由员工浏览器执行: %+v", msg.Delegation)
	}
}

func startTwinRunnerWSServer(t *testing.T, delegationEnabled bool) (*server.Server, int, *bus.MessageBus) {
	t.Helper()
	msgBus := bus.NewMessageBus(16)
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

func TestResumeDelegationReusesRunnerSession(t *testing.T) {
	wsServer, port, _ := startTwinRunnerWSServer(t, true)
	sessionsCalled := make(chan struct{}, 1)
	var tokenCalls, openCalls atomic.Int32
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions":
			select {
			case sessionsCalled <- struct{}{}:
			default:
			}
			_, _ = w.Write([]byte(`{"sessions":[{"userID":"u1","viewerID":"twin-u1","state":"open"}],"count":1,"maxPages":4}`))
		case "/v1/sessions/open":
			openCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			t.Errorf("unexpected runner path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(runner.Close)

	exec := NewExecutor(ExecutorOptions{
		Web:    wsServer,
		Client: NewClient(runner.URL, "secret", 2*time.Second),
		Tokens: TokenProviderFunc(func(context.Context, string) (string, error) {
			tokenCalls.Add(1)
			return "token-u1", nil
		}),
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})

	type resumeResult struct {
		d   messages.DelegationContext
		err error
	}
	resultCh := make(chan resumeResult, 1)
	go func() {
		d, err := exec.ResumeDelegation(context.Background(), delegationtypes.ResumeRequest{
			ReqID:     "req-1",
			SessionID: "ws_u1_twin_twin-u1",
			UserID:    "u1",
			Delegation: messages.DelegationContext{
				TaskID:   "req-1",
				Executor: messages.ExecutorWeb,
				TargetID: ViewerID("u1"),
				Mode:     messages.DelegationModeRead,
				Origin:   &messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1"},
			},
		})
		resultCh <- resumeResult{d: d, err: err}
	}()

	select {
	case <-sessionsCalled:
	case <-time.After(time.Second):
		t.Fatal("runner /v1/sessions 未被查询")
	}
	// 模拟页面 WS 自动重连并重新发送 executor.ready
	_ = dialExecutorPage(t, port, ViewerID("u1"), "read")

	select {
	case res := <-resultCh:
		if res.err != nil {
			t.Fatalf("ResumeDelegation error = %v", res.err)
		}
		if res.d.TargetID != ViewerID("u1") {
			t.Fatalf("恢复委派目标 = %q", res.d.TargetID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ResumeDelegation 未返回")
	}
	if tokenCalls.Load() != 0 || openCalls.Load() != 0 {
		t.Fatalf("复用 runner 会话不应取 token/重新 open: token=%d open=%d", tokenCalls.Load(), openCalls.Load())
	}
	if !wsServer.HasActiveDelegatedTask("u1") {
		t.Fatal("恢复后应重新登记委派任务")
	}
}

func TestResumeDelegationOpensWhenRunnerSessionMissing(t *testing.T) {
	wsServer, port, _ := startTwinRunnerWSServer(t, true)
	openCalled := make(chan OpenRequest, 1)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions":
			_, _ = w.Write([]byte(`{"sessions":[],"count":0,"maxPages":4}`))
		case "/v1/sessions/open":
			var req OpenRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode open: %v", err)
			}
			openCalled <- req
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			t.Errorf("unexpected runner path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(runner.Close)

	exec := NewExecutor(ExecutorOptions{
		Web:    wsServer,
		Client: NewClient(runner.URL, "secret", 2*time.Second),
		Tokens: TokenProviderFunc(func(context.Context, string) (string, error) {
			return "token-u1", nil
		}),
		ReadyTimeout:   2 * time.Second,
		RequestTimeout: 2 * time.Second,
	})

	type resumeResult struct {
		d   messages.DelegationContext
		err error
	}
	resultCh := make(chan resumeResult, 1)
	go func() {
		d, err := exec.ResumeDelegation(context.Background(), delegationtypes.ResumeRequest{
			ReqID:     "req-2",
			SessionID: "ws_u1_twin_twin-u1",
			UserID:    "u1",
			Delegation: messages.DelegationContext{
				TaskID:   "req-2",
				Executor: messages.ExecutorWeb,
				TargetID: ViewerID("u1"),
				Mode:     messages.DelegationModeAction,
				Origin:   &messages.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1"},
			},
		})
		resultCh <- resumeResult{d: d, err: err}
	}()

	select {
	case req := <-openCalled:
		if req.UserID != "u1" || req.Token != "token-u1" || req.Mode != "action" {
			t.Fatalf("OpenRequest = %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runner 无会话时应重新 open")
	}
	_ = dialExecutorPage(t, port, ViewerID("u1"), "action")

	select {
	case res := <-resultCh:
		if res.err != nil {
			t.Fatalf("ResumeDelegation error = %v", res.err)
		}
		if res.d.TargetID != ViewerID("u1") || res.d.Mode != messages.DelegationModeAction {
			t.Fatalf("恢复委派上下文 = %+v", res.d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ResumeDelegation 未返回")
	}
	if !wsServer.HasActiveDelegatedTask("u1") {
		t.Fatal("恢复后应重新登记委派任务")
	}
}
