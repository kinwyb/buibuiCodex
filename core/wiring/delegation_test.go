package wiring

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/twinrunner"
	"github.com/kinwyb/buibuiCodex/core/ws"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/delegation"
)

func newWiringWebServer(t *testing.T) *ws.Server {
	t.Helper()
	msgBus := common.NewMessageBus(8)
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

	if _, err := RegisterWebDelegation(bus, web, &config.TwinRunnerConfig{Enabled: false}, nil, tokens, discardSlog()); err != nil {
		t.Fatalf("RegisterWebDelegation error = %v", err)
	}
	_, err := bus.Delegate(context.Background(), &messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询订单",
		Mode:    messages.DelegationModeRead,
	})
	if !errors.Is(err, messages.ErrTargetUnavailable) {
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
	client := twinrunner.NewClient(runner.URL, "runner-secret", time.Second)
	if _, err := RegisterWebDelegation(delegationBus, web, cfg, client, tokens, discardSlog()); err != nil {
		t.Fatalf("RegisterWebDelegation error = %v", err)
	}
	if openCalls.Load() != 0 {
		t.Fatalf("registration must not call runner open, got %d", openCalls.Load())
	}

	_, err := delegationBus.Delegate(context.Background(), &messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询订单",
		Mode:    messages.DelegationModeRead,
	})
	if !errors.Is(err, twinrunner.ErrRunnerUnavailable) {
		t.Fatalf("Delegate error = %v, want ErrRunnerUnavailable from runner wrapper", err)
	}
	if openCalls.Load() != 1 {
		t.Fatalf("runner open calls = %d, want 1", openCalls.Load())
	}
}
