package wiring

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"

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

type fakeLocalRunner struct {
	mu         sync.Mutex
	available  bool
	localAgent string
	openErr    error
	openCalls  int
	openUser   string
	openMode   string
}

func (f *fakeLocalRunner) Available(string) bool      { return f.available }
func (f *fakeLocalRunner) LocalAgentID(string) string { return f.localAgent }
func (f *fakeLocalRunner) Open(_ context.Context, userID, mode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openCalls++
	f.openUser = userID
	f.openMode = mode
	return f.openErr
}
func (f *fakeLocalRunner) Close(context.Context, string, string) error { return nil }
func (f *fakeLocalRunner) Sessions(context.Context, string) ([]twinrunner.SessionInfo, error) {
	return nil, nil
}

func TestRegisterWebDelegationWithoutRunnerUsesWebServer(t *testing.T) {
	web := newWiringWebServer(t)
	bus := delegation.NewBus()
	if _, err := RegisterWebDelegation(bus, web, &config.TwinRunnerConfig{}, nil, discardSlog()); err != nil {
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
}

func TestRegisterWebDelegationRunnerOfflineReturnsTwinOffline(t *testing.T) {
	web := newWiringWebServer(t)
	bus := delegation.NewBus()
	runner := &fakeLocalRunner{available: false}
	if _, err := RegisterWebDelegation(bus, web, &config.TwinRunnerConfig{}, runner, discardSlog()); err != nil {
		t.Fatalf("RegisterWebDelegation error = %v", err)
	}
	_, err := bus.Delegate(context.Background(), &messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询订单",
		Mode:    messages.DelegationModeRead,
	})
	if !errors.Is(err, twinrunner.ErrTwinOffline) {
		t.Fatalf("Delegate error = %v, want ErrTwinOffline", err)
	}
	if runner.openCalls != 0 {
		t.Fatalf("runner open calls = %d, want 0", runner.openCalls)
	}
}

func TestRegisterWebDelegationOpensRunnerWhenAvailable(t *testing.T) {
	web := newWiringWebServer(t)
	bus := delegation.NewBus()
	runner := &fakeLocalRunner{
		available:  true,
		localAgent: "local:u1:twin",
		openErr:    twinrunner.ErrRunnerOpenFailed,
	}
	cfg := &config.TwinRunnerConfig{ReadyTimeoutSeconds: 1, RequestTimeoutSeconds: 1}
	if _, err := RegisterWebDelegation(bus, web, cfg, runner, discardSlog()); err != nil {
		t.Fatalf("RegisterWebDelegation error = %v", err)
	}
	_, err := bus.Delegate(context.Background(), &messages.DelegationRequest{
		UserID:  "u1",
		Content: "查询订单",
		Mode:    messages.DelegationModeRead,
	})
	if !errors.Is(err, twinrunner.ErrRunnerOpenFailed) {
		t.Fatalf("Delegate error = %v, want ErrRunnerOpenFailed", err)
	}
	if runner.openCalls != 1 || runner.openUser != "u1" || runner.openMode != "read" {
		t.Fatalf("open calls = %d user=%q mode=%q", runner.openCalls, runner.openUser, runner.openMode)
	}
}

func TestDigitalTwinPolicyCarriesOfflineFallback(t *testing.T) {
	account := config.WxComAccountConfig{
		DigitalTwin: &config.DigitalTwinConfig{Enabled: true, Mode: config.DigitalTwinModeRead},
	}
	if !digitalTwinPolicy(account).FallbackToAgent {
		t.Fatal("未配置 offline_fallback 时策略应默认允许降级普通助手")
	}
	account.DigitalTwin.OfflineFallback = config.DigitalTwinOfflineFallbackFail
	if digitalTwinPolicy(account).FallbackToAgent {
		t.Fatal("offline_fallback=fail 时策略不应降级")
	}
}

func TestDigitalTwinPolicyAndChannelConfigCarryFixedUser(t *testing.T) {
	twin := &config.DigitalTwinConfig{Enabled: true, FixedUser: "employee-1"}
	account := config.WxComAccountConfig{DigitalTwin: twin}
	if got := digitalTwinPolicy(account).FixedUser; got != "employee-1" {
		t.Fatalf("policy FixedUser = %q", got)
	}
	if got := channelDigitalTwinFromCore(twin).FixedUser; got != "employee-1" {
		t.Fatalf("channel config FixedUser = %q", got)
	}
}
