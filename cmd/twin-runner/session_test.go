package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOpenValidatesRequestWithoutOpeningPage(t *testing.T) {
	tests := []struct {
		name string
		req  OpenRequest
		want error
	}{
		{"empty user id", OpenRequest{UserID: "", Token: "tok"}, ErrInvalidUserID},
		{"invalid user id chars", OpenRequest{UserID: "E001_bad", Token: "tok"}, ErrInvalidUserID},
		{"user id too long", OpenRequest{UserID: strings.Repeat("a", 65), Token: "tok"}, ErrInvalidUserID},
		{"empty token", OpenRequest{UserID: "E001", Token: ""}, ErrInvalidRequest},
		{"blank token", OpenRequest{UserID: "E001", Token: "   "}, ErrInvalidRequest},
		{"invalid mode", OpenRequest{UserID: "E001", Token: "tok", Mode: "write"}, ErrInvalidRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeBrowser()
			manager := newSessionManager(testRunnerConfig(), fake, discardLogger())
			err := manager.Open(context.Background(), tt.req)
			if !errors.Is(err, tt.want) {
				t.Fatalf("Open error = %v, want %v", err, tt.want)
			}
			if fake.openCount() != 0 {
				t.Fatalf("OpenPage called %d times on invalid input", fake.openCount())
			}
		})
	}
}

func TestOpenBuildsPageOptionsAndInitScript(t *testing.T) {
	cfg := testRunnerConfig()
	cfg.APIBaseURL = "http://api.internal"
	cfg.AgentWSURL = "ws://agent.internal/ws"
	fake := newFakeBrowser()
	manager := newSessionManager(cfg, fake, discardLogger())

	if err := manager.Open(context.Background(), OpenRequest{
		UserID: "E001",
		Token:  `tok-"quoted"`,
		Mode:   "",
	}); err != nil {
		t.Fatal(err)
	}
	opts := fake.lastOpen()
	if opts.ViewerID != "twin-E001" || opts.FrontendURL != "http://stub.internal/" {
		t.Fatalf("unexpected page options: %+v", opts)
	}
	if opts.Width != 1440 || opts.Height != 900 || opts.Locale != "zh-CN" || opts.Timezone != "Asia/Shanghai" {
		t.Fatalf("unexpected page environment: %+v", opts)
	}
	for _, want := range []string{
		`window !== window.top`,
		`window.location.origin !== new URL(__twin.frontendURL).origin`,
		`localStorage.setItem('boda_token', __twin.token)`,
		`sessionStorage.setItem('buibui.agent.executor-enabled', 'true')`,
		`sessionStorage.setItem('buibui.agent.viewer-id', __twin.viewerID)`,
		`localStorage.setItem('boda_workbench.agent_collapsed', '1')`,
		`"token":"tok-\"quoted\""`,
		`"apiBaseUrl":"http://api.internal"`,
		`"agentWsUrl":"ws://agent.internal/ws"`,
	} {
		if !strings.Contains(opts.InitScript, want) {
			t.Fatalf("init script missing %q:\n%s", want, opts.InitScript)
		}
	}
}

func TestBuildInitScriptOmitsSettingsWhenUnconfigured(t *testing.T) {
	script, err := buildInitScript("tok", "twin-E001", "http://stub.internal/", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(script, "__BODA_SETTINGS__") {
		t.Fatalf("unconfigured script should not set __BODA_SETTINGS__:\n%s", script)
	}
	if strings.Contains(script, `"apiBaseUrl"`) || strings.Contains(script, `"agentWsUrl"`) {
		t.Fatalf("unconfigured script should not contain settings keys:\n%s", script)
	}
}

func TestBuildInitScriptIncludesOnlyConfiguredSettings(t *testing.T) {
	script, err := buildInitScript("tok", "twin-E001", "http://stub.internal/", "http://api.internal", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, `"apiBaseUrl":"http://api.internal"`) {
		t.Fatalf("script missing apiBaseUrl: %s", script)
	}
	if strings.Contains(script, "agentWsUrl") {
		t.Fatalf("script should omit unconfigured agentWsUrl: %s", script)
	}
}

func TestBuildInitScriptGuardsFrontendOrigin(t *testing.T) {
	script, err := buildInitScript("tok", "twin-E001", "http://frontend.example/app/", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"frontendURL":"http://frontend.example/app/"`,
		`window !== window.top`,
		`window.location.origin !== new URL(__twin.frontendURL).origin`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing origin guard %q: %s", want, script)
		}
	}
}

func TestOpenReplacesExistingSessionAndClosesOldPageFirst(t *testing.T) {
	fake := newFakeBrowser()
	manager := newSessionManager(testRunnerConfig(), fake, discardLogger())

	if err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok-1"}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok-2"}); err != nil {
		t.Fatal(err)
	}

	events := fake.eventList()
	wantEvents := []string{"open:page-1", "close:page-1", "open:page-2"}
	if strings.Join(events, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("events = %v, want %v", events, wantEvents)
	}
	if !fake.page(1).isClosed() || fake.page(2).isClosed() {
		t.Fatal("old page should be closed and new page should remain open")
	}
	sessions := manager.Sessions()
	if len(sessions) != 1 || sessions[0].UserID != "E001" || sessions[0].ViewerID != "twin-E001" {
		t.Fatalf("sessions = %+v", sessions)
	}
	if !strings.Contains(fake.lastOpen().InitScript, `"token":"tok-2"`) {
		t.Fatalf("new page did not receive new token: %s", fake.lastOpen().InitScript)
	}
}

func TestOpenIsolatesUsersAndTokens(t *testing.T) {
	fake := newFakeBrowser()
	manager := newSessionManager(testRunnerConfig(), fake, discardLogger())

	if err := manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "token-A"}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Open(context.Background(), OpenRequest{UserID: "B002", Token: "token-B"}); err != nil {
		t.Fatal(err)
	}
	sessions := manager.Sessions()
	if len(sessions) != 2 {
		t.Fatalf("sessions len = %d, want 2", len(sessions))
	}
	if sessions[0].UserID != "A001" || sessions[1].UserID != "B002" {
		t.Fatalf("sessions not sorted/isolated: %+v", sessions)
	}
	optsA, optsB := fake.opensByUserID(t)
	if !strings.Contains(optsA.InitScript, "token-A") || strings.Contains(optsA.InitScript, "token-B") {
		t.Fatalf("user A script leaked/missing token: %s", optsA.InitScript)
	}
	if !strings.Contains(optsB.InitScript, "token-B") || strings.Contains(optsB.InitScript, "token-A") {
		t.Fatalf("user B script leaked/missing token: %s", optsB.InitScript)
	}
	if fake.page(1) == fake.page(2) {
		t.Fatal("users must use distinct page handles")
	}

	if err := manager.Close("A001", "idle"); err != nil {
		t.Fatal(err)
	}
	if !fake.page(1).isClosed() || fake.page(2).isClosed() {
		t.Fatal("closing user A must not close user B")
	}
}

func TestCapacityExhaustedAndSameUserReplacement(t *testing.T) {
	cfg := testRunnerConfig()
	cfg.MaxPages = 1
	fake := newFakeBrowser()
	manager := newSessionManager(cfg, fake, discardLogger())

	if err := manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "tok"}); err != nil {
		t.Fatal(err)
	}
	err := manager.Open(context.Background(), OpenRequest{UserID: "B002", Token: "tok"})
	if !errors.Is(err, ErrCapacityExhausted) {
		t.Fatalf("second user open error = %v, want capacity exhausted", err)
	}
	if fake.openCount() != 1 {
		t.Fatalf("OpenPage called %d times, want 1", fake.openCount())
	}
	if fake.page(1).isClosed() {
		t.Fatal("capacity rejection must not close the existing user page")
	}
	if err := manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "tok-2"}); err != nil {
		t.Fatalf("same-user replacement should free capacity: %v", err)
	}
	if len(manager.Sessions()) != 1 {
		t.Fatalf("sessions len = %d, want 1", len(manager.Sessions()))
	}
}

func TestOpenFailureLeavesNoSessionAndClosesOldSession(t *testing.T) {
	cfg := testRunnerConfig()
	cfg.MaxPages = 1
	fake := newFakeBrowser()
	manager := newSessionManager(cfg, fake, discardLogger())

	fake.setOpenErr(errors.New("navigation failed"))
	err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok"})
	if !errors.Is(err, ErrOpenFailed) {
		t.Fatalf("open error = %v, want ErrOpenFailed", err)
	}
	if len(manager.Sessions()) != 0 {
		t.Fatalf("failed open left sessions: %+v", manager.Sessions())
	}

	fake.setOpenErr(nil)
	if err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok-1"}); err != nil {
		t.Fatal(err)
	}
	fake.setOpenErr(errors.New("navigation failed again"))
	if err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok-2"}); !errors.Is(err, ErrOpenFailed) {
		t.Fatalf("replacement open error = %v, want ErrOpenFailed", err)
	}
	if len(manager.Sessions()) != 0 || !fake.page(1).isClosed() {
		t.Fatal("failed replacement should close old page and leave no session")
	}

	fake.setOpenErr(nil)
	if err := manager.Open(context.Background(), OpenRequest{UserID: "B002", Token: "tok-B"}); err != nil {
		t.Fatalf("open after failed replacement should reuse capacity: %v", err)
	}
}

func TestCloseIdempotentAndCloseAllCounts(t *testing.T) {
	fake := newFakeBrowser()
	manager := newSessionManager(testRunnerConfig(), fake, discardLogger())

	if err := manager.Close("NOBODY", "idle"); err != nil {
		t.Fatalf("close nonexistent user: %v", err)
	}
	if err := manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "tok-A"}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Open(context.Background(), OpenRequest{UserID: "B002", Token: "tok-B"}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Close("A001", "idle"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Close("A001", "idle"); err != nil {
		t.Fatalf("second close should be idempotent: %v", err)
	}
	closed, err := manager.CloseAll("shutdown")
	if err != nil {
		t.Fatal(err)
	}
	if closed != 1 {
		t.Fatalf("CloseAll closed = %d, want 1", closed)
	}
	closed, err = manager.CloseAll("shutdown")
	if err != nil || closed != 0 {
		t.Fatalf("second CloseAll = %d, %v; want 0, nil", closed, err)
	}
	if err := manager.Close("A001", "not-a-reason"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("invalid close reason error = %v", err)
	}
	if _, err := manager.CloseAll("not-a-reason"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("invalid close-all reason error = %v", err)
	}
}

func TestConcurrentOpenReservesCapacity(t *testing.T) {
	cfg := testRunnerConfig()
	cfg.MaxPages = 1
	fake := newFakeBrowser()
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	fake.openGate = gate
	fake.openStarted = started
	manager := newSessionManager(cfg, fake, discardLogger())

	errCh := make(chan error, 1)
	go func() {
		errCh <- manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "tok-A"})
	}()
	<-started

	err := manager.Open(context.Background(), OpenRequest{UserID: "B002", Token: "tok-B"})
	if !errors.Is(err, ErrCapacityExhausted) {
		t.Fatalf("concurrent open error = %v, want capacity exhausted", err)
	}
	close(gate)
	if err := <-errCh; err != nil {
		t.Fatalf("first open: %v", err)
	}
	if len(manager.Sessions()) != 1 || manager.Sessions()[0].UserID != "A001" {
		t.Fatalf("sessions after concurrent open = %+v", manager.Sessions())
	}
}

func TestReapExpiresPagesByLifetime(t *testing.T) {
	cfg := testRunnerConfig()
	cfg.MaxPageLifetimeMinutes = 10
	fake := newFakeBrowser()
	manager := newSessionManager(cfg, fake, discardLogger())
	current := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	manager.now = func() time.Time { return current }

	if err := manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "tok-A"}); err != nil {
		t.Fatal(err)
	}
	current = current.Add(5 * time.Minute)
	if err := manager.Open(context.Background(), OpenRequest{UserID: "B002", Token: "tok-B"}); err != nil {
		t.Fatal(err)
	}

	current = current.Add(6 * time.Minute)
	manager.Reap(current)
	sessions := manager.Sessions()
	if len(sessions) != 1 || sessions[0].UserID != "B002" {
		t.Fatalf("sessions after first reap = %+v", sessions)
	}
	if !fake.page(1).isClosed() || fake.page(2).isClosed() {
		t.Fatal("expired page A should close, page B should stay open")
	}

	current = current.Add(5 * time.Minute)
	manager.Reap(current)
	if len(manager.Sessions()) != 0 || !fake.page(2).isClosed() {
		t.Fatal("page B should be expired and closed")
	}
}

func TestReapClosesIdleSessionUnlessBusy(t *testing.T) {
	cfg := testRunnerConfig()
	cfg.MaxPageLifetimeMinutes = 0
	cfg.IdleCloseMinutes = 10
	fake := newFakeBrowser()
	var logs bytes.Buffer
	manager := newSessionManager(cfg, fake, slog.New(slog.NewTextHandler(&logs, nil)))
	current := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	manager.now = func() time.Time { return current }

	if err := manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "tok-A"}); err != nil {
		t.Fatal(err)
	}

	// 任务进行中：超过 idle_close 也不能关闭页面。
	if err := manager.SetActive("A001", true); err != nil {
		t.Fatal(err)
	}
	current = current.Add(15 * time.Minute)
	manager.Reap(current)
	if len(manager.Sessions()) != 1 || fake.page(1).isClosed() {
		t.Fatalf("busy 页面不应被空闲回收: %+v", manager.Sessions())
	}

	// 任务结束：重置活跃时间，未到 idle_close 不关闭。
	if err := manager.SetActive("A001", false); err != nil {
		t.Fatal(err)
	}
	current = current.Add(9 * time.Minute)
	manager.Reap(current)
	if len(manager.Sessions()) != 1 || fake.page(1).isClosed() {
		t.Fatalf("未到空闲时间不应关闭: %+v", manager.Sessions())
	}

	current = current.Add(2 * time.Minute)
	manager.Reap(current)
	if len(manager.Sessions()) != 0 || !fake.page(1).isClosed() {
		t.Fatal("空闲到期后应关闭页面")
	}
	if !strings.Contains(logs.String(), "reason=idle") {
		t.Fatalf("空闲关闭日志缺少 idle 原因:\n%s", logs.String())
	}
}

func TestSetActiveMissingSessionIsIdempotent(t *testing.T) {
	manager := newSessionManager(testRunnerConfig(), newFakeBrowser(), discardLogger())
	if err := manager.SetActive("A001", true); err != nil {
		t.Fatalf("missing session SetActive error = %v", err)
	}
	if err := manager.SetActive("A001", false); err != nil {
		t.Fatalf("missing session SetActive error = %v", err)
	}
	if err := manager.SetActive("bad_id", true); !errors.Is(err, ErrInvalidUserID) {
		t.Fatalf("invalid userID error = %v, want ErrInvalidUserID", err)
	}
}

func TestRunJanitorReapsExpiredSession(t *testing.T) {
	cfg := testRunnerConfig()
	cfg.MaxPageLifetimeMinutes = 1
	fake := newFakeBrowser()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	manager := newSessionManager(cfg, fake, logger)
	manager.janitorInterval = 5 * time.Millisecond

	if err := manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "tok-A"}); err != nil {
		t.Fatal(err)
	}
	manager.now = func() time.Time { return time.Now().Add(2 * time.Minute) }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		manager.RunJanitor(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		if fake.page(1).isClosed() && len(manager.Sessions()) == 0 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatalf("janitor did not reap expired session; logs:\n%s", logs.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if !strings.Contains(logs.String(), "reason=lifetime") {
		t.Fatalf("janitor reap log missing lifetime reason:\n%s", logs.String())
	}
}

func TestHealthClearsSessionsWhenBrowserDisconnects(t *testing.T) {
	fake := newFakeBrowser()
	manager := newSessionManager(testRunnerConfig(), fake, discardLogger())
	if err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok"}); err != nil {
		t.Fatal(err)
	}
	health := manager.Health(context.Background())
	if !health.OK || !health.BrowserConnected || health.Sessions != 1 {
		t.Fatalf("connected health = %+v", health)
	}

	fake.setConnected(false)
	health = manager.Health(context.Background())
	if health.OK || health.BrowserConnected || health.Sessions != 0 {
		t.Fatalf("disconnected health = %+v", health)
	}
	if len(manager.Sessions()) != 0 {
		t.Fatalf("disconnected browser left sessions: %+v", manager.Sessions())
	}
}

func TestSessionsClearsWhenBrowserDisconnects(t *testing.T) {
	fake := newFakeBrowser()
	manager := newSessionManager(testRunnerConfig(), fake, discardLogger())
	if err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok"}); err != nil {
		t.Fatal(err)
	}
	fake.setConnected(false)
	if sessions := manager.Sessions(); len(sessions) != 0 {
		t.Fatalf("disconnected browser sessions = %+v, want empty", sessions)
	}
}

func TestFailedOpenAfterBrowserRestartClearsOldSessions(t *testing.T) {
	fake := newFakeBrowser()
	manager := newSessionManager(testRunnerConfig(), fake, discardLogger())
	if err := manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "tok-A"}); err != nil {
		t.Fatal(err)
	}
	fake.setGeneration(2)
	fake.setOpenErr(errors.New("navigation failed"))
	if err := manager.Open(context.Background(), OpenRequest{UserID: "B002", Token: "tok-B"}); !errors.Is(err, ErrOpenFailed) {
		t.Fatalf("open error = %v, want ErrOpenFailed", err)
	}
	if sessions := manager.Sessions(); len(sessions) != 0 {
		t.Fatalf("stale sessions survived failed open on restarted browser: %+v", sessions)
	}
}

func TestPageCloseEventRemovesSession(t *testing.T) {
	fake := newFakeBrowser()
	manager := newSessionManager(testRunnerConfig(), fake, discardLogger())
	if err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok"}); err != nil {
		t.Fatal(err)
	}
	page := fake.page(1)
	page.simulateClosed()

	deadline := time.Now().Add(time.Second)
	for len(manager.Sessions()) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("session not removed after page close: %+v", manager.Sessions())
		}
		time.Sleep(time.Millisecond)
	}
	if !page.isClosed() {
		t.Fatal("watcher should close the context after page close")
	}
}

func TestBrowserGenerationChangeDropsStaleSessions(t *testing.T) {
	fake := newFakeBrowser()
	manager := newSessionManager(testRunnerConfig(), fake, discardLogger())
	if err := manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "tok-A"}); err != nil {
		t.Fatal(err)
	}
	fake.setGeneration(2)
	if err := manager.Open(context.Background(), OpenRequest{UserID: "B002", Token: "tok-B"}); err != nil {
		t.Fatal(err)
	}
	sessions := manager.Sessions()
	if len(sessions) != 1 || sessions[0].UserID != "B002" {
		t.Fatalf("stale sessions not dropped after browser restart: %+v", sessions)
	}
}

func TestConcurrentUsersOpenSeparatePages(t *testing.T) {
	fake := newFakeBrowser()
	manager := newSessionManager(testRunnerConfig(), fake, discardLogger())

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, user := range []struct {
		id    string
		token string
	}{{"A001", "tok-A"}, {"B002", "tok-B"}} {
		wg.Add(1)
		go func(id, token string) {
			defer wg.Done()
			errs <- manager.Open(context.Background(), OpenRequest{UserID: id, Token: token})
		}(user.id, user.token)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(manager.Sessions()) != 2 {
		t.Fatalf("sessions len = %d, want 2", len(manager.Sessions()))
	}
}

func (f *fakeBrowser) opensByUserID(t *testing.T) (pageOpenOptions, pageOpenOptions) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var a, b pageOpenOptions
	foundA, foundB := false, false
	for _, opts := range f.opens {
		switch opts.ViewerID {
		case "twin-A001":
			a, foundA = opts, true
		case "twin-B002":
			b, foundB = opts, true
		}
	}
	if !foundA || !foundB {
		t.Fatalf("missing page options for A/B: %+v", f.opens)
	}
	return a, b
}
