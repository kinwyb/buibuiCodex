package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

const stubPageHTML = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>twin-runner stub</title></head>
<body>
<pre id="out">pending</pre>
<script>
(() => {
  const result = {
    token: localStorage.getItem('boda_token'),
    enabled: sessionStorage.getItem('buibui.agent.executor-enabled'),
    viewer: sessionStorage.getItem('buibui.agent.viewer-id'),
    collapsed: localStorage.getItem('boda_workbench.agent_collapsed'),
    settingsType: typeof window.__BODA_SETTINGS__ === 'undefined' ? 'undefined' : 'defined',
    settings: typeof window.__BODA_SETTINGS__ === 'undefined' ? null : window.__BODA_SETTINGS__,
    viewport: {
      width: window.innerWidth,
      height: window.innerHeight,
      timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
      language: navigator.language
    }
  };
  document.getElementById('out').textContent = JSON.stringify(result);
})();
</script>
</body>
</html>`

type stubPageResult struct {
	Token        string            `json:"token"`
	Enabled      string            `json:"enabled"`
	Viewer       string            `json:"viewer"`
	Collapsed    string            `json:"collapsed"`
	SettingsType string            `json:"settingsType"`
	Settings     map[string]string `json:"settings"`
	Viewport     struct {
		Width    int    `json:"width"`
		Height   int    `json:"height"`
		Timezone string `json:"timezone"`
		Language string `json:"language"`
	} `json:"viewport"`
}

func requireBrowserTestConfig(t *testing.T, frontendURL string) Config {
	t.Helper()
	browserPath := os.Getenv("TWIN_RUNNER_TEST_BROWSER")
	if browserPath == "" {
		found, ok := launcher.LookPath()
		if !ok {
			t.Skip("Chrome/Chromium not found; skipping browser integration test")
		}
		browserPath = found
	}
	cfg := testRunnerConfig()
	cfg.FrontendBaseURL = frontendURL
	cfg.BrowserPath = browserPath
	cfg.MaxPages = 4
	return cfg
}

func newBrowserTestManager(t *testing.T, cfg Config) *sessionManager {
	t.Helper()
	browser := newRodBrowser(cfg, discardLogger())
	manager := newSessionManager(cfg, browser, discardLogger())
	t.Cleanup(func() {
		_, _ = manager.CloseAll("shutdown")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = manager.CloseBrowser(ctx)
	})
	return manager
}

func stubResultForUser(t *testing.T, manager *sessionManager, userID string) stubPageResult {
	t.Helper()
	manager.mu.Lock()
	sess := manager.sessions[userID]
	manager.mu.Unlock()
	if sess == nil {
		t.Fatalf("no session for user %s", userID)
	}
	rodPageHandle, ok := sess.page.(*rodPage)
	if !ok {
		t.Fatalf("session page type = %T, want *rodPage", sess.page)
	}
	return waitStubResult(t, rodPageHandle.page)
}

func waitStubResult(t *testing.T, page *rod.Page) stubPageResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	p := page.Context(ctx)
	err := p.Wait(rod.Eval(`() => {
		const out = document.getElementById('out');
		return !!out && out.textContent !== 'pending';
	}`))
	if err != nil {
		t.Fatalf("wait for stub page result: %v", err)
	}
	raw := p.MustEval(`() => document.getElementById('out').textContent`).Str()
	var result stubPageResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatalf("decode stub result %q: %v", raw, err)
	}
	return result
}

func newStubFrontend(t *testing.T) *httptest.Server {
	t.Helper()
	return newStaticHTMLServer(t, stubPageHTML)
}

func newStaticHTMLServer(t *testing.T, html string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, html)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestBrowserDemoPathInjectsBeforePageScripts(t *testing.T) {
	frontend := newStubFrontend(t)
	cfg := requireBrowserTestConfig(t, frontend.URL+"/")
	cfg.APIBaseURL = "https://api.boda.internal"
	cfg.AgentWSURL = "wss://agent.boda.internal/ws"
	manager := newBrowserTestManager(t, cfg)

	runner := httptest.NewServer(NewHTTPHandler(cfg, manager, discardLogger()))
	t.Cleanup(runner.Close)

	status, body := liveJSONRequest(t, http.MethodPost, runner.URL+"/v1/sessions/open",
		`{"userID":"E001","token":"token-E001","mode":"read"}`, "Bearer "+cfg.Secret)
	if status != http.StatusOK {
		t.Fatalf("open status = %d body=%s", status, body)
	}

	result := stubResultForUser(t, manager, "E001")
	if result.Token != "token-E001" {
		t.Fatalf("localStorage.boda_token = %q", result.Token)
	}
	if result.Enabled != "true" {
		t.Fatalf("sessionStorage executor-enabled = %q", result.Enabled)
	}
	if result.Viewer != "twin-E001" {
		t.Fatalf("sessionStorage viewer-id = %q", result.Viewer)
	}
	if result.Collapsed != "1" {
		t.Fatalf("localStorage agent_collapsed = %q, want 1", result.Collapsed)
	}
	if result.SettingsType != "defined" {
		t.Fatalf("__BODA_SETTINGS__ type = %q, want defined", result.SettingsType)
	}
	if result.Settings["apiBaseUrl"] != cfg.APIBaseURL || result.Settings["agentWsUrl"] != cfg.AgentWSURL {
		t.Fatalf("__BODA_SETTINGS__ = %#v", result.Settings)
	}
	if result.Viewport.Width != 1440 || result.Viewport.Height != 900 {
		t.Fatalf("viewport = %dx%d, want 1440x900", result.Viewport.Width, result.Viewport.Height)
	}
	if result.Viewport.Timezone != "Asia/Shanghai" {
		t.Fatalf("timezone = %q, want Asia/Shanghai", result.Viewport.Timezone)
	}
	if !strings.HasPrefix(strings.ToLower(result.Viewport.Language), "zh") {
		t.Fatalf("language = %q, want zh-CN", result.Viewport.Language)
	}

	status, body = liveJSONRequest(t, http.MethodGet, runner.URL+"/v1/health", "", "")
	if status != http.StatusOK {
		t.Fatalf("health status = %d body=%s", status, body)
	}
	var health Health
	if err := json.Unmarshal([]byte(body), &health); err != nil {
		t.Fatal(err)
	}
	if !health.OK || !health.BrowserConnected || health.Sessions != 1 {
		t.Fatalf("health = %+v", health)
	}

	status, _ = liveJSONRequest(t, http.MethodGet, runner.URL+"/v1/sessions", "", "Bearer wrong")
	if status != http.StatusUnauthorized {
		t.Fatalf("wrong bearer status = %d, want 401", status)
	}

	status, body = liveJSONRequest(t, http.MethodPost, runner.URL+"/v1/sessions/close",
		`{"userID":"E001","reason":"idle"}`, "Bearer "+cfg.Secret)
	if status != http.StatusOK {
		t.Fatalf("close status = %d body=%s", status, body)
	}
	status, body = liveJSONRequest(t, http.MethodGet, runner.URL+"/v1/sessions", "", "Bearer "+cfg.Secret)
	if status != http.StatusOK {
		t.Fatalf("sessions status = %d body=%s", status, body)
	}
	var payload sessionsResponse
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Count != 0 || len(payload.Sessions) != 0 {
		t.Fatalf("sessions after close = %+v", payload)
	}
}

func TestBrowserOmitsSettingsObjectWhenUnconfigured(t *testing.T) {
	frontend := newStubFrontend(t)
	cfg := requireBrowserTestConfig(t, frontend.URL+"/")
	cfg.APIBaseURL = ""
	cfg.AgentWSURL = ""
	manager := newBrowserTestManager(t, cfg)

	if err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "token-E001"}); err != nil {
		t.Fatal(err)
	}
	result := stubResultForUser(t, manager, "E001")
	if result.SettingsType != "undefined" || result.Settings != nil {
		t.Fatalf("unconfigured __BODA_SETTINGS__ = type %q value %#v", result.SettingsType, result.Settings)
	}
}

func TestBrowserIsolatesUsersAndReplacesSameUser(t *testing.T) {
	frontend := newStubFrontend(t)
	cfg := requireBrowserTestConfig(t, frontend.URL+"/")
	manager := newBrowserTestManager(t, cfg)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, item := range []struct {
		user  string
		token string
	}{{"A001", "token-A"}, {"B002", "token-B"}} {
		wg.Add(1)
		go func(user, token string) {
			defer wg.Done()
			errs <- manager.Open(context.Background(), OpenRequest{UserID: user, Token: token})
		}(item.user, item.token)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	resultA := stubResultForUser(t, manager, "A001")
	resultB := stubResultForUser(t, manager, "B002")
	if resultA.Token != "token-A" || resultA.Viewer != "twin-A001" {
		t.Fatalf("user A page = %+v", resultA)
	}
	if resultB.Token != "token-B" || resultB.Viewer != "twin-B002" {
		t.Fatalf("user B page = %+v", resultB)
	}

	manager.mu.Lock()
	oldPage := manager.sessions["A001"].page.(*rodPage).page
	manager.mu.Unlock()

	if err := manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "token-A2"}); err != nil {
		t.Fatal(err)
	}
	resultA2 := stubResultForUser(t, manager, "A001")
	if resultA2.Token != "token-A2" || resultA2.Viewer != "twin-A001" {
		t.Fatalf("replaced user A page = %+v", resultA2)
	}
	assertRodPageClosed(t, oldPage)

	sessions := manager.Sessions()
	if len(sessions) != 2 {
		t.Fatalf("sessions after replace = %+v", sessions)
	}
	countA := 0
	for _, sess := range sessions {
		if sess.UserID == "A001" {
			countA++
		}
	}
	if countA != 1 {
		t.Fatalf("A001 session count = %d, want 1", countA)
	}

	resultBAfter := stubResultForUser(t, manager, "B002")
	if resultBAfter.Token != "token-B" {
		t.Fatalf("user B token changed: %+v", resultBAfter)
	}
}

func TestBrowserInitScriptSkipsCrossOriginFrame(t *testing.T) {
	const childHTML = `<!doctype html>
<html><body><pre id="child">pending</pre>
<script>
document.getElementById('child').textContent = JSON.stringify({
  token: localStorage.getItem('boda_token'),
  viewer: sessionStorage.getItem('buibui.agent.viewer-id')
});
</script></body></html>`
	child := newStaticHTMLServer(t, childHTML)
	frontendHTML := strings.Replace(stubPageHTML, "</body>",
		`<iframe id="child" src="`+child.URL+`/child"></iframe></body>`, 1)
	frontend := newStaticHTMLServer(t, frontendHTML)
	cfg := requireBrowserTestConfig(t, frontend.URL+"/")
	manager := newBrowserTestManager(t, cfg)

	if err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "token-E001"}); err != nil {
		t.Fatal(err)
	}
	topResult := stubResultForUser(t, manager, "E001")
	if topResult.Token != "token-E001" {
		t.Fatalf("top page token = %q", topResult.Token)
	}

	manager.mu.Lock()
	rp := manager.sessions["E001"].page.(*rodPage)
	manager.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frameEl, err := rp.page.Context(ctx).Element("#child")
	if err != nil {
		t.Fatalf("find child frame: %v", err)
	}
	frame, err := frameEl.Frame()
	if err != nil {
		t.Fatalf("attach child frame: %v", err)
	}
	frame = frame.Context(ctx)
	if err := frame.Wait(rod.Eval(`() => {
		const el = document.getElementById('child');
		return !!el && el.textContent !== 'pending';
	}`)); err != nil {
		t.Fatalf("wait child frame: %v", err)
	}
	raw := frame.MustEval(`() => document.getElementById('child').textContent`).Str()
	var childResult struct {
		Token  string `json:"token"`
		Viewer string `json:"viewer"`
	}
	if err := json.Unmarshal([]byte(raw), &childResult); err != nil {
		t.Fatalf("decode child result %q: %v", raw, err)
	}
	if childResult.Token != "" || childResult.Viewer != "" {
		t.Fatalf("init script leaked into cross-origin frame: %+v", childResult)
	}
}

func TestBrowserPageCrashRemovesSession(t *testing.T) {
	frontend := newStubFrontend(t)
	cfg := requireBrowserTestConfig(t, frontend.URL+"/")
	manager := newBrowserTestManager(t, cfg)

	if err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "token-E001"}); err != nil {
		t.Fatal(err)
	}
	_ = stubResultForUser(t, manager, "E001")

	manager.mu.Lock()
	rp := manager.sessions["E001"].page.(*rodPage)
	manager.mu.Unlock()
	_ = (proto.PageCrash{}).Call(rp.page)

	select {
	case <-rp.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("page crash did not signal Done")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		manager.mu.Lock()
		_, exists := manager.sessions["E001"]
		manager.mu.Unlock()
		if !exists {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("crashed page session was not removed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBrowserKillClearsHealthAndNextOpenRestarts(t *testing.T) {
	frontend := newStubFrontend(t)
	cfg := requireBrowserTestConfig(t, frontend.URL+"/")
	manager := newBrowserTestManager(t, cfg)
	runner := httptest.NewServer(NewHTTPHandler(cfg, manager, discardLogger()))
	t.Cleanup(runner.Close)
	auth := "Bearer " + cfg.Secret

	status, body := liveJSONRequest(t, http.MethodPost, runner.URL+"/v1/sessions/open",
		`{"userID":"E001","token":"token-E001"}`, auth)
	if status != http.StatusOK {
		t.Fatalf("open status = %d body=%s", status, body)
	}
	_ = stubResultForUser(t, manager, "E001")

	rb, ok := manager.browser.(*rodBrowser)
	if !ok {
		t.Fatalf("browser backend type = %T, want *rodBrowser", manager.browser)
	}
	rb.mu.Lock()
	browserLauncher := rb.launcher
	oldGeneration := rb.generation
	rb.mu.Unlock()
	if browserLauncher == nil {
		t.Fatal("browser launcher is nil")
	}
	browserLauncher.Kill()

	deadline := time.Now().Add(10 * time.Second)
	for {
		status, body = liveJSONRequest(t, http.MethodGet, runner.URL+"/v1/health", "", "")
		if status != http.StatusOK {
			t.Fatalf("health status = %d body=%s", status, body)
		}
		var health Health
		if err := json.Unmarshal([]byte(body), &health); err != nil {
			t.Fatal(err)
		}
		if !health.OK && !health.BrowserConnected && health.Sessions == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("health after browser kill = %+v", health)
		}
		time.Sleep(50 * time.Millisecond)
	}

	status, body = liveJSONRequest(t, http.MethodGet, runner.URL+"/v1/sessions", "", auth)
	if status != http.StatusOK {
		t.Fatalf("sessions status = %d body=%s", status, body)
	}
	var sessions sessionsResponse
	if err := json.Unmarshal([]byte(body), &sessions); err != nil {
		t.Fatal(err)
	}
	if sessions.Count != 0 || len(sessions.Sessions) != 0 {
		t.Fatalf("sessions after browser kill = %+v", sessions)
	}

	status, body = liveJSONRequest(t, http.MethodPost, runner.URL+"/v1/sessions/open",
		`{"userID":"E001","token":"token-E001-restarted"}`, auth)
	if status != http.StatusOK {
		t.Fatalf("reopen after browser kill = %d %s", status, body)
	}
	result := stubResultForUser(t, manager, "E001")
	if result.Token != "token-E001-restarted" {
		t.Fatalf("restarted page token = %q", result.Token)
	}
	rb.mu.Lock()
	newGeneration := rb.generation
	rb.mu.Unlock()
	if newGeneration <= oldGeneration {
		t.Fatalf("browser generation = %d, want > %d", newGeneration, oldGeneration)
	}
}

func TestBrowserContextClosedRemovesSessionAndFreesCapacity(t *testing.T) {
	frontend := newStubFrontend(t)
	cfg := requireBrowserTestConfig(t, frontend.URL+"/")
	cfg.MaxPages = 1
	manager := newBrowserTestManager(t, cfg)

	if err := manager.Open(context.Background(), OpenRequest{UserID: "A001", Token: "token-A"}); err != nil {
		t.Fatal(err)
	}
	_ = stubResultForUser(t, manager, "A001")

	manager.mu.Lock()
	rp, ok := manager.sessions["A001"].page.(*rodPage)
	manager.mu.Unlock()
	if !ok {
		t.Fatal("session page is not *rodPage")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rp.incognito.Context(ctx).Close(); err != nil {
		t.Fatalf("dispose browser context: %v", err)
	}

	select {
	case <-rp.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("disposed context did not signal page done")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		manager.mu.Lock()
		_, exists := manager.sessions["A001"]
		manager.mu.Unlock()
		if !exists {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("disposed context left session in map")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := manager.Open(context.Background(), OpenRequest{UserID: "B002", Token: "token-B"}); err != nil {
		t.Fatalf("open after context loss = %v", err)
	}
	if sessions := manager.Sessions(); len(sessions) != 1 || sessions[0].UserID != "B002" {
		t.Fatalf("sessions after context loss reopen = %+v", sessions)
	}
}

func TestBrowserStartTimeoutAndCloseInterrupt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell timeout test is Unix-only")
	}
	scriptPath := filepath.Join(t.TempDir(), "fake-browser.sh")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\nsleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := testRunnerConfig()
	cfg.BrowserPath = scriptPath

	t.Run("timeout releases open", func(t *testing.T) {
		browser := newRodBrowser(cfg, discardLogger())
		browser.startTimeout = 200 * time.Millisecond
		manager := newSessionManager(cfg, browser, discardLogger())
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = manager.CloseBrowser(ctx)
		})

		start := time.Now()
		err := manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok"})
		if !errors.Is(err, ErrOpenFailed) {
			t.Fatalf("open error = %v, want ErrOpenFailed", err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("timed out open took %s", elapsed)
		}
	})

	t.Run("close interrupts in-flight start", func(t *testing.T) {
		browser := newRodBrowser(cfg, discardLogger())
		browser.startTimeout = 30 * time.Second
		manager := newSessionManager(cfg, browser, discardLogger())
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = manager.CloseBrowser(ctx)
		})

		openErr := make(chan error, 1)
		go func() {
			openErr <- manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "tok"})
		}()
		time.Sleep(100 * time.Millisecond)

		closeDone := make(chan error, 1)
		go func() {
			closeDone <- manager.CloseBrowser(context.Background())
		}()
		select {
		case err := <-closeDone:
			if err != nil {
				t.Fatalf("CloseBrowser error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("CloseBrowser blocked while browser start was in flight")
		}
		select {
		case err := <-openErr:
			if !errors.Is(err, ErrOpenFailed) {
				t.Fatalf("open error = %v, want ErrOpenFailed", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("in-flight open did not unblock after CloseBrowser")
		}
	})
}

func TestBrowserNavigationFailureLeavesNoSession(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	cfg := requireBrowserTestConfig(t, "http://"+closedAddr+"/")
	manager := newBrowserTestManager(t, cfg)
	err = manager.Open(context.Background(), OpenRequest{UserID: "E001", Token: "token-E001"})
	if !errors.Is(err, ErrOpenFailed) {
		t.Fatalf("open error = %v, want ErrOpenFailed", err)
	}
	if len(manager.Sessions()) != 0 {
		t.Fatalf("navigation failure left sessions: %+v", manager.Sessions())
	}
	health := manager.Health(context.Background())
	if health.Sessions != 0 {
		t.Fatalf("health after failure = %+v", health)
	}
}

func assertRodPageClosed(t *testing.T, page *rod.Page) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := page.Context(ctx).Eval(`() => 1`); err == nil {
		t.Fatal("old page still evaluates after replacement")
	}
}

func liveJSONRequest(t *testing.T, method, url, body, auth string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

const diagPageHTML = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>诊断页</title></head>
<body>
<script>
setTimeout(() => {
  console.error('boom-console');
  setTimeout(() => { throw new Error('boom-exception'); }, 0);
}, 20);
</script>
</body>
</html>`

// syncBuffer 让测试可以边写边读 slog 输出。
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitForLog(t *testing.T, logs *syncBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if strings.Contains(logs.String(), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("log %q not found in:\n%s", want, logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestBrowserDiagnosticsLogPageStateAndConsole(t *testing.T) {
	frontend := newStaticHTMLServer(t, diagPageHTML)
	cfg := requireBrowserTestConfig(t, frontend.URL+"/")
	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	manager := newSessionManager(cfg, newRodBrowser(cfg, logger), logger)
	t.Cleanup(func() {
		_, _ = manager.CloseAll("shutdown")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = manager.CloseBrowser(ctx)
	})

	if err := manager.Open(context.Background(), OpenRequest{UserID: "D001", Token: "token-D001"}); err != nil {
		t.Fatal(err)
	}
	waitForLog(t, logs, "stage=opened")
	waitForLog(t, logs, "boom-console")
	waitForLog(t, logs, "boom-exception")

	if err := manager.Close("D001", "ready_timeout"); err != nil {
		t.Fatal(err)
	}
	waitForLog(t, logs, "stage=closing")

	text := logs.String()
	if !strings.Contains(text, "url="+frontend.URL+"/") || !strings.Contains(text, "诊断页") {
		t.Fatalf("page state missing url/title:\n%s", text)
	}
	if strings.Contains(text, "token-D001") {
		t.Fatalf("token leaked into logs:\n%s", text)
	}
}

func TestRodPageSanitizeRedactsToken(t *testing.T) {
	page := &rodPage{token: "tok-abc"}
	got := page.sanitize(`ws://mes.bangjie.cn/ws?token=tok-abc&viewerID=twin-1 原文 token=x`)
	if strings.Contains(got, "tok-abc") || strings.Contains(got, "token=x") {
		t.Fatalf("sanitize left token in %q", got)
	}
	if !strings.Contains(got, "viewerID=twin-1") {
		t.Fatalf("sanitize dropped other params: %q", got)
	}
}

func TestBrowserDiagnosticsLogWebSocket(t *testing.T) {
	const hello = `{"v":1,"kind":"system","type":"hello","data":{"userID":"000000","digitalTwin":{"enabled":true}}}`
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		accept := base64.StdEncoding.EncodeToString(sum[:])
		_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\n" +
			"Upgrade: websocket\r\nConnection: Upgrade\r\n" +
			"Sec-WebSocket-Accept: " + accept + "\r\n\r\n")
		_, _ = buf.Write([]byte{0x81, byte(len(hello))})
		_, _ = buf.WriteString(hello)
		_ = buf.Flush()
		time.Sleep(300 * time.Millisecond)
	}))
	t.Cleanup(wsServer.Close)
	wsURL := "ws" + strings.TrimPrefix(wsServer.URL, "http") + "/ws?token=token-W001"
	html := `<!doctype html>
<html><head><meta charset="utf-8"><title>ws</title></head><body>
<script>
const ws = new WebSocket('` + wsURL + `');
ws.onopen = () => ws.send(JSON.stringify({kind:'client', type:'chat.send', data:{content:'noise'}}));
</script>
</body></html>`
	frontend := newStaticHTMLServer(t, html)
	cfg := requireBrowserTestConfig(t, frontend.URL+"/")
	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	manager := newSessionManager(cfg, newRodBrowser(cfg, logger), logger)
	t.Cleanup(func() {
		_, _ = manager.CloseAll("shutdown")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = manager.CloseBrowser(ctx)
	})

	if err := manager.Open(context.Background(), OpenRequest{UserID: "W001", Token: "token-W001"}); err != nil {
		t.Fatal(err)
	}
	waitForLog(t, logs, "twin page ws created")
	waitForLog(t, logs, "twin page ws handshake")
	waitForLog(t, logs, "twin page ws frame")
	waitForLog(t, logs, "twin page identity mismatch")
	text := logs.String()
	if !strings.Contains(text, "status=101") {
		t.Fatalf("ws handshake status missing:\n%s", text)
	}
	if !strings.Contains(text, "system/hello wsUserID=000000 digitalTwin=") {
		t.Fatalf("ws hello frame missing:\n%s", text)
	}
	if !strings.Contains(text, "wsUserID=000000") {
		t.Fatalf("identity mismatch not reported:\n%s", text)
	}
	if strings.Contains(text, "token-W001") {
		t.Fatalf("token leaked into ws logs:\n%s", text)
	}
	if strings.Contains(text, "chat.send") {
		t.Fatalf("业务帧不应进诊断日志:\n%s", text)
	}
}

func TestDescribeFrameKeepsKeyFrames(t *testing.T) {
	hello := json.RawMessage(`{"userID":"007928","digitalTwin":{"enabled":true}}`)
	if got := describeFrame("system/hello", hello); got != `system/hello wsUserID=007928 digitalTwin={"enabled":true}` {
		t.Fatalf("describeFrame(hello) = %q", got)
	}
	ready := json.RawMessage(`{"targetID":"twin-1"}`)
	if got := describeFrame("client/executor.ready", ready); got != `client/executor.ready {"targetID":"twin-1"}` {
		t.Fatalf("describeFrame(ready) = %q", got)
	}
	if got := describeFrame("system/ack", nil); got != "system/ack" {
		t.Fatalf("describeFrame(ack) = %q", got)
	}
	if diagWSFrames["client/chat.send"] {
		t.Fatal("业务帧不应进诊断白名单")
	}
}
