package twinrunner

import (
	"context"
	"errors"
	"sync"
	"testing"
)

type activeFakeRunner struct {
	fakeRunner
	mu          sync.Mutex
	activeCalls []bool
}

func (r *activeFakeRunner) SetActive(_ context.Context, userID string, active bool) error {
	r.mu.Lock()
	r.activeCalls = append(r.activeCalls, active)
	r.mu.Unlock()
	return nil
}

func (r *activeFakeRunner) actives() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bool(nil), r.activeCalls...)
}

func TestChainRunnerPrefersLocalRunner(t *testing.T) {
	local := &fakeRunner{available: true, localAgent: "local:E001:twin"}
	server := &fakeRunner{available: true}
	chain := NewChainRunner(local, server, nil)

	if !chain.Available("E001") {
		t.Fatal("本机可用时 ChainRunner 应可用")
	}
	if got := chain.LocalAgentID("E001"); got != "local:E001:twin" {
		t.Fatalf("LocalAgentID = %q", got)
	}
	if err := chain.Open(context.Background(), "E001", "read"); err != nil {
		t.Fatalf("Open error = %v", err)
	}
	if local.openCount() != 1 || server.openCount() != 0 {
		t.Fatalf("open calls = local %d server %d, want 1/0", local.openCount(), server.openCount())
	}
}

func TestChainRunnerFallsBackToServerWhenLocalUnavailable(t *testing.T) {
	local := &fakeRunner{available: false, localAgent: "local:E001:twin"}
	server := &fakeRunner{available: true}
	chain := NewChainRunner(local, server, nil)

	if !chain.Available("E001") {
		t.Fatal("本机未启用数字分身时服务端兜底应可用")
	}
	if got := chain.LocalAgentID("E001"); got != "local:E001:twin" {
		t.Fatalf("LocalAgentID = %q, 服务端兜底不应影响 agent 选择", got)
	}
	if err := chain.Open(context.Background(), "E001", "read"); err != nil {
		t.Fatalf("Open error = %v", err)
	}
	if local.openCount() != 0 || server.openCount() != 1 {
		t.Fatalf("open calls = local %d server %d, want 0/1", local.openCount(), server.openCount())
	}
}

func TestChainRunnerFallsBackToServerWhenLocalOpenFails(t *testing.T) {
	local := &fakeRunner{available: true, openFn: func(string, string) error { return ErrTwinOffline }}
	server := &fakeRunner{available: true}
	chain := NewChainRunner(local, server, nil)

	if err := chain.Open(context.Background(), "E001", "read"); err != nil {
		t.Fatalf("Open error = %v", err)
	}
	if local.openCount() != 1 || server.openCount() != 1 {
		t.Fatalf("open calls = local %d server %d, want 1/1", local.openCount(), server.openCount())
	}
}

func TestChainRunnerWithoutServerReturnsLocalError(t *testing.T) {
	local := &fakeRunner{available: true, openFn: func(string, string) error { return ErrRunnerOpenFailed }}
	chain := NewChainRunner(local, nil, nil)

	if err := chain.Open(context.Background(), "E001", "read"); !errors.Is(err, ErrRunnerOpenFailed) {
		t.Fatalf("Open error = %v, want ErrRunnerOpenFailed", err)
	}
}

func TestChainRunnerUnavailableWhenNoRunner(t *testing.T) {
	chain := NewChainRunner(&fakeRunner{available: false}, nil, nil)

	if chain.Available("E001") {
		t.Fatal("本机不可用且未配置服务端兜底时不应可用")
	}
	if err := chain.Open(context.Background(), "E001", "read"); !errors.Is(err, ErrTwinOffline) {
		t.Fatalf("Open error = %v, want ErrTwinOffline", err)
	}
}

func TestChainRunnerCloseCallsBothRunners(t *testing.T) {
	local := &fakeRunner{available: true}
	server := &fakeRunner{available: true}
	chain := NewChainRunner(local, server, nil)

	if err := chain.Close(context.Background(), "E001", "idle"); err != nil {
		t.Fatalf("Close error = %v", err)
	}
	if len(local.closeCalls) != 1 || len(server.closeCalls) != 1 {
		t.Fatalf("close calls = local %d server %d, want 1/1", len(local.closeCalls), len(server.closeCalls))
	}
	if local.lastCloseReason() != "idle" || server.lastCloseReason() != "idle" {
		t.Fatalf("close reasons = %q/%q", local.lastCloseReason(), server.lastCloseReason())
	}
}

func TestChainRunnerSessionsPrefersRunnerWithPage(t *testing.T) {
	local := &fakeRunner{available: true}
	server := &fakeRunner{available: true, sessions: []SessionInfo{{UserID: "E001", ViewerID: "twin-E001"}}}
	chain := NewChainRunner(local, server, nil)

	sessions, err := chain.Sessions(context.Background(), "E001")
	if err != nil {
		t.Fatalf("Sessions error = %v", err)
	}
	if len(sessions) != 1 || sessions[0].ViewerID != "twin-E001" {
		t.Fatalf("Sessions = %+v, 本机没有页面时应回落到服务端页面", sessions)
	}

	local.sessions = []SessionInfo{{UserID: "E001", ViewerID: "twin-E001", State: "local"}}
	sessions, err = chain.Sessions(context.Background(), "E001")
	if err != nil {
		t.Fatalf("Sessions error = %v", err)
	}
	if len(sessions) != 1 || sessions[0].State != "local" {
		t.Fatalf("Sessions = %+v, 本机有页面时应优先本机", sessions)
	}
}

func TestChainRunnerSetActiveForwardsToServer(t *testing.T) {
	local := &fakeRunner{available: true}
	server := &activeFakeRunner{}
	chain := NewChainRunner(local, server, nil)

	if err := chain.SetActive(context.Background(), "E001", true); err != nil {
		t.Fatalf("SetActive error = %v", err)
	}
	if got := server.actives(); len(got) != 1 || !got[0] {
		t.Fatalf("active calls = %+v", got)
	}
}
