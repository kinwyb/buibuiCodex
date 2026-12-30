package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod/lib/launcher"
)

// TestRodRunnerInjectsStorageOnStubPage 用真实 Chrome + 本地 stub 页面验证初始化脚本生效。
func TestRodRunnerInjectsStorageOnStubPage(t *testing.T) {
	if _, ok := launcher.LookPath(); !ok {
		t.Skip("本机没有 Chrome/Chromium，跳过浏览器测试")
	}
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html><body>stub</body></html>"))
	}))
	defer stub.Close()

	r := New(Config{FrontendURL: stub.URL, AgentWSURL: "ws://127.0.0.1:8765/ws"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.Open(ctx, OpenOptions{Token: "tk-1", ViewerID: "twin-u1", Mode: "action"}); err != nil {
		t.Fatalf("Open error = %v", err)
	}
	defer r.Close(context.Background())

	r.mu.Lock()
	handle := r.page.handle
	r.mu.Unlock()
	rp, ok := handle.(*rodPage)
	if !ok {
		t.Fatalf("页面句柄类型 = %T", handle)
	}

	var got string
	deadline := time.Now().Add(10 * time.Second)
	for {
		v, err := rp.page.Eval(`() => [
			localStorage.getItem('boda_token') || '',
			sessionStorage.getItem('buibui.agent.executor-enabled') || '',
			sessionStorage.getItem('buibui.agent.viewer-id') || '',
			(window.__BODA_SETTINGS__ && window.__BODA_SETTINGS__.agentWsUrl) || '',
			localStorage.getItem('boda_workbench.agent_collapsed') || ''
		].join('|')`)
		if err == nil {
			got = v.Value.Str()
			if strings.HasPrefix(got, "tk-1|true|twin-u1|") && strings.HasSuffix(got, "|1") {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("页面存储未注入: %q err=%v", got, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got != "tk-1|true|twin-u1|ws://127.0.0.1:8765/ws|1" {
		t.Fatalf("页面注入值 = %q", got)
	}
}
