package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/twinrunner"
	"github.com/kinwyb/buibuiCodex/core/types"
	"github.com/kinwyb/buibuiCodex/core/ws"
)

func newWiringWebServer(t *testing.T) *ws.Server {
	t.Helper()
	msgBus := bus.NewMessageBus(8)
	t.Cleanup(func() { _ = msgBus.Close() })
	return ws.New(ws.Options{
		Config:     &config.WebSocketConfig{Enabled: true, SendBuffer: 8},
		Delegation: &config.DelegationConfig{Enabled: true},
		Bus:        msgBus,
	})
}

func discardSlog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestRegisterWebDelegationDisabledUsesWebServer(t *testing.T) {
	web := newWiringWebServer(t)
	bus := delegation.NewBus()
	var tokenCalls atomic.Int32
	tokens := twinrunner.TokenProviderFunc(func(context.Context, string) (string, error) {
		tokenCalls.Add(1)
		return "token-u1", nil
	})

	if err := registerWebDelegation(bus, web, &config.TwinRunnerConfig{Enabled: false}, tokens, discardSlog()); err != nil {
		t.Fatalf("registerWebDelegation error = %v", err)
	}
	_, err := bus.Delegate(context.Background(), types.DelegationRequest{
		UserID:  "u1",
		Content: "查询订单",
		Mode:    types.DelegationModeRead,
	})
	if !errors.Is(err, delegation.ErrTargetUnavailable) {
		t.Fatalf("Delegate error = %v, want ErrTargetUnavailable from direct ws server", err)
	}
	if tokenCalls.Load() != 0 {
		t.Fatalf("disabled twin runner called TokenProvider %d times", tokenCalls.Load())
	}
}

func TestRegisterWebDelegationEnabledUsesRunnerWrapper(t *testing.T) {
	var openCalls atomic.Int32
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions/open" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		openCalls.Add(1)
		var req twinrunner.OpenRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode open: %v", err)
		}
		if req.UserID != "u1" || req.Token != "token-u1" {
			t.Errorf("open request = %+v", req)
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"ok":false,"error":"open_failed"}`))
	}))
	t.Cleanup(runner.Close)

	web := newWiringWebServer(t)
	delegationBus := delegation.NewBus()
	tokens := twinrunner.TokenProviderFunc(func(context.Context, string) (string, error) {
		return "token-u1", nil
	})
	cfg := &config.TwinRunnerConfig{
		Enabled:               true,
		BaseURL:               runner.URL,
		Secret:                "runner-secret",
		ReadyTimeoutSeconds:   1,
		RequestTimeoutSeconds: 1,
	}
	if err := registerWebDelegation(delegationBus, web, cfg, tokens, discardSlog()); err != nil {
		t.Fatalf("registerWebDelegation error = %v", err)
	}
	if openCalls.Load() != 0 {
		t.Fatalf("registration must not call runner open, got %d", openCalls.Load())
	}

	_, err := delegationBus.Delegate(context.Background(), types.DelegationRequest{
		UserID:  "u1",
		Content: "查询订单",
		Mode:    types.DelegationModeRead,
	})
	if !errors.Is(err, twinrunner.ErrRunnerUnavailable) {
		t.Fatalf("Delegate error = %v, want ErrRunnerUnavailable from runner wrapper", err)
	}
	if openCalls.Load() != 1 {
		t.Fatalf("runner open calls = %d, want 1", openCalls.Load())
	}
}

func TestSyncTwinRunnerOnStartupClosesAll(t *testing.T) {
	var calls atomic.Int32
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sessions/close-all" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer runner-secret" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		var req twinrunner.CloseAllRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode close-all: %v", err)
		}
		if req.Reason != "backend_restart" {
			t.Errorf("close-all reason = %q", req.Reason)
		}
		_, _ = w.Write([]byte(`{"ok":true,"closed":1}`))
	}))
	t.Cleanup(runner.Close)

	syncTwinRunnerOnStartup(&config.TwinRunnerConfig{
		Enabled:               true,
		BaseURL:               runner.URL,
		Secret:                "runner-secret",
		RequestTimeoutSeconds: 1,
	}, discardSlog())
	if calls.Load() != 1 {
		t.Fatalf("close-all calls = %d, want 1", calls.Load())
	}
}

func TestSyncTwinRunnerOnStartupFailureLogsWarning(t *testing.T) {
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"ok":false,"error":"open_failed"}`))
	}))
	t.Cleanup(runner.Close)

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	syncTwinRunnerOnStartup(&config.TwinRunnerConfig{
		Enabled:               true,
		BaseURL:               runner.URL,
		Secret:                "runner-secret",
		RequestTimeoutSeconds: 1,
	}, logger)
	if !bytes.Contains(logs.Bytes(), []byte("WARN")) || !bytes.Contains(logs.Bytes(), []byte("close-all")) {
		t.Fatalf("close-all failure warning missing:\n%s", logs.String())
	}
}

func TestSyncTwinRunnerOnStartupSkipsWhenDisabled(t *testing.T) {
	var calls atomic.Int32
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	syncTwinRunnerOnStartup(&config.TwinRunnerConfig{Enabled: false, BaseURL: runner.URL}, discardSlog())
	if calls.Load() != 0 {
		t.Fatalf("disabled twin runner called runner %d times", calls.Load())
	}
}
