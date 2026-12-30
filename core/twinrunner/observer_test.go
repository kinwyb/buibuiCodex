package twinrunner

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common"
)

type observingRunner struct {
	mu     sync.Mutex
	closes []closeCall
}

func (r *observingRunner) Available(string) bool                      { return true }
func (r *observingRunner) LocalAgentID(string) string                 { return "" }
func (r *observingRunner) Open(context.Context, string, string) error { return nil }
func (r *observingRunner) Sessions(context.Context, string) ([]SessionInfo, error) {
	return nil, nil
}
func (r *observingRunner) Close(_ context.Context, userID, reason string) error {
	r.mu.Lock()
	r.closes = append(r.closes, closeCall{userID: userID, reason: reason})
	r.mu.Unlock()
	return nil
}
func (r *observingRunner) lastClose() closeCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.closes) == 0 {
		return closeCall{}
	}
	return r.closes[len(r.closes)-1]
}
func (r *observingRunner) closeCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.closes)
}

func TestObserverClosesAfterIdleTimeout(t *testing.T) {
	runner := &observingRunner{}
	obs := NewObserver(ObserverOptions{
		Runner:      runner,
		IdleTimeout: 20 * time.Millisecond,
	})
	defer obs.Stop()

	obs.TaskStarted("E001")
	obs.TaskEnded("E001")

	waitFor(t, func() bool { return runner.closeCount() == 1 })
	if got := runner.lastClose(); got.userID != "E001" || got.reason != "idle" {
		t.Fatalf("close = %+v, want idle", got)
	}
}

func TestObserverTaskStartedCancelsIdleClose(t *testing.T) {
	runner := &observingRunner{}
	obs := NewObserver(ObserverOptions{
		Runner:      runner,
		IdleTimeout: 40 * time.Millisecond,
	})
	defer obs.Stop()

	obs.TaskEnded("E001")
	time.Sleep(10 * time.Millisecond)
	obs.TaskStarted("E001")
	time.Sleep(60 * time.Millisecond)

	if runner.closeCount() != 0 {
		t.Fatalf("任务开始后不应再空闲关闭，close calls = %d", runner.closeCount())
	}
}

func TestObserverExecutorRevokedClosesTwinPage(t *testing.T) {
	runner := &observingRunner{}
	obs := NewObserver(ObserverOptions{
		Runner:      runner,
		IdleTimeout: time.Minute,
	})
	defer obs.Stop()

	// 人工浏览器（非 twin 页面）接管不应关闭本机页面
	obs.ExecutorRevoked("E001", "viewer-employee")
	time.Sleep(30 * time.Millisecond)
	if runner.closeCount() != 0 {
		t.Fatalf("非 twin 执行器接管不应触发 close: %+v", runner.lastClose())
	}

	obs.ExecutorRevoked("E001", common.ViewerID("E001"))
	waitFor(t, func() bool { return runner.closeCount() == 1 })
	if got := runner.lastClose(); got.userID != "E001" || got.reason != "revoked" {
		t.Fatalf("close = %+v, want revoked", got)
	}
}

type activeObservingRunner struct {
	observingRunner
	mu          sync.Mutex
	activeCalls []bool
}

func (r *activeObservingRunner) SetActive(_ context.Context, _ string, active bool) error {
	r.mu.Lock()
	r.activeCalls = append(r.activeCalls, active)
	r.mu.Unlock()
	return nil
}

func (r *activeObservingRunner) actives() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bool(nil), r.activeCalls...)
}

func TestObserverReportsTaskActive(t *testing.T) {
	runner := &activeObservingRunner{}
	obs := NewObserver(ObserverOptions{
		Runner:      runner,
		IdleTimeout: time.Minute,
	})
	defer obs.Stop()

	obs.TaskStarted("E001")
	waitFor(t, func() bool { return len(runner.actives()) == 1 })
	if got := runner.actives()[0]; !got {
		t.Fatal("任务开始应上报 active=true")
	}

	obs.TaskEnded("E001")
	waitFor(t, func() bool { return len(runner.actives()) == 2 })
	if got := runner.actives()[1]; got {
		t.Fatal("任务结束应上报 active=false")
	}
}
