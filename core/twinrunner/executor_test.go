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
	"github.com/kinwyb/buibuiCodex/core/types"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/core/ws/server"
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
	result, err := exec.Delegate(context.Background(), types.DelegationRequest{
		UserID:  "u1",
		Content: "查询今天的订单",
		Mode:    types.DelegationModeRead,
		Origin:  types.DelegationOrigin{Channel: "wxcom:bot", ChatID: "wx-u1", SenderID: "wx-u1"},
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
	validReq := types.DelegationRequest{UserID: "u1", Content: "q", Mode: types.DelegationModeRead}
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
		req  types.DelegationRequest
		want error
	}{
		{"empty user", types.DelegationRequest{Content: "q"}, delegation.ErrIdentityInvalid},
		{"empty content", types.DelegationRequest{UserID: "u1"}, delegation.ErrContentRequired},
		{"invalid mode", types.DelegationRequest{UserID: "u1", Content: "q", Mode: "write"}, delegation.ErrExecutorModeUnsupported},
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
