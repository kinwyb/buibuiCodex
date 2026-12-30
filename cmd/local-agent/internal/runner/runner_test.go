package runner

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakePage struct {
	done     chan struct{}
	once     sync.Once
	closed   bool
	closeErr error
}

func newFakePage() *fakePage {
	return &fakePage{done: make(chan struct{})}
}

func (p *fakePage) Done() <-chan struct{} { return p.done }

func (p *fakePage) Close(context.Context) error {
	p.closed = true
	p.markDone()
	return p.closeErr
}

func (p *fakePage) markDone() { p.once.Do(func() { close(p.done) }) }

type fakeBrowser struct {
	mu        sync.Mutex
	connected bool
	closed    bool
	opened    []pageOptions
	pages     []*fakePage
	openErr   error
}

func newFakeBrowser() *fakeBrowser { return &fakeBrowser{connected: true} }

func (b *fakeBrowser) Connected(context.Context) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.connected && !b.closed
}

func (b *fakeBrowser) OpenPage(_ context.Context, opts pageOptions) (pageHandle, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.openErr != nil {
		return nil, b.openErr
	}
	page := newFakePage()
	b.opened = append(b.opened, opts)
	b.pages = append(b.pages, page)
	return page, nil
}

func (b *fakeBrowser) Close(context.Context) error {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	return nil
}

func (b *fakeBrowser) lastOpen() pageOptions {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.opened) == 0 {
		return pageOptions{}
	}
	return b.opened[len(b.opened)-1]
}

func newTestRunner(browser *fakeBrowser) *Runner {
	r := New(Config{FrontendURL: "http://127.0.0.1:5173", AgentWSURL: "ws://127.0.0.1:8765/ws"})
	r.newBrowser = func(Config) (browserHandle, error) { return browser, nil }
	return r
}

func TestOpenInjectsTokenAndReportsSession(t *testing.T) {
	browser := newFakeBrowser()
	r := newTestRunner(browser)

	err := r.Open(context.Background(), OpenOptions{Token: "tk-1", ViewerID: "twin-u1", Mode: "action"})
	if err != nil {
		t.Fatalf("Open error = %v", err)
	}

	opts := browser.lastOpen()
	if opts.ViewerID != "twin-u1" || opts.FrontendURL != "http://127.0.0.1:5173/" {
		t.Fatalf("page options = %+v", opts)
	}
	for _, want := range []string{
		`localStorage.setItem('boda_token', __twin.token)`,
		`sessionStorage.setItem('buibui.agent.executor-enabled', 'true')`,
		`sessionStorage.setItem('buibui.agent.viewer-id', __twin.viewerID)`,
		`localStorage.setItem('boda_workbench.agent_collapsed', '1')`,
		`"agentWsUrl":"ws://127.0.0.1:8765/ws"`,
		`"token":"tk-1"`,
		`"viewerID":"twin-u1"`,
	} {
		if !strings.Contains(opts.InitScript, want) {
			t.Fatalf("初始化脚本缺少 %q:\n%s", want, opts.InitScript)
		}
	}

	sessions := r.Sessions()
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", sessions)
	}
	s := sessions[0]
	if s.ViewerID != "twin-u1" || s.Mode != "action" || s.State != "open" ||
		s.OpenedAt == 0 || s.LastActiveAt == 0 {
		t.Fatalf("session = %+v", s)
	}
}

func TestOpenReplacesExistingPage(t *testing.T) {
	browser := newFakeBrowser()
	r := newTestRunner(browser)

	if err := r.Open(context.Background(), OpenOptions{Token: "tk-1", ViewerID: "twin-u1"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Open(context.Background(), OpenOptions{Token: "tk-2", ViewerID: "twin-u1"}); err != nil {
		t.Fatal(err)
	}
	browser.mu.Lock()
	first, second := browser.pages[0], browser.pages[1]
	browser.mu.Unlock()
	if !first.closed {
		t.Fatal("重复打开时应关闭旧页面")
	}
	if second.closed {
		t.Fatal("新页面不应被关闭")
	}
	if len(r.Sessions()) != 1 {
		t.Fatalf("sessions = %+v", r.Sessions())
	}
}

func TestPageClosedClearsSessionAndCloseReleasesBrowser(t *testing.T) {
	browser := newFakeBrowser()
	r := newTestRunner(browser)

	if err := r.Open(context.Background(), OpenOptions{Token: "tk-1", ViewerID: "twin-u1"}); err != nil {
		t.Fatal(err)
	}
	browser.mu.Lock()
	page := browser.pages[0]
	browser.mu.Unlock()
	page.markDone()
	waitFor(t, func() bool { return len(r.Sessions()) == 0 })

	if err := r.Open(context.Background(), OpenOptions{Token: "tk-2", ViewerID: "twin-u1"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(context.Background()); err != nil {
		t.Fatalf("Close error = %v", err)
	}
	if len(r.Sessions()) != 0 {
		t.Fatalf("关闭后仍有会话: %+v", r.Sessions())
	}
	browser.mu.Lock()
	defer browser.mu.Unlock()
	if !browser.closed {
		t.Fatal("Close 应释放浏览器")
	}
}

func TestOpenFailsWhenBrowserMissing(t *testing.T) {
	browser := newFakeBrowser()
	browser.openErr = errors.New("boom")
	r := newTestRunner(browser)
	if err := r.Open(context.Background(), OpenOptions{Token: "tk-1", ViewerID: "twin-u1"}); err == nil {
		t.Fatal("打开页面失败应返回错误")
	}
	if len(r.Sessions()) != 0 {
		t.Fatalf("失败后不应有会话: %+v", r.Sessions())
	}
}

func TestOpenRequiresConfig(t *testing.T) {
	r := New(Config{})
	if err := r.Open(context.Background(), OpenOptions{Token: "tk-1", ViewerID: "twin-u1"}); err == nil {
		t.Fatal("未配置前端地址时应报错")
	}
	r = New(Config{FrontendURL: "http://127.0.0.1:5173"})
	if err := r.Open(context.Background(), OpenOptions{ViewerID: "twin-u1"}); err == nil {
		t.Fatal("缺少 token 时应报错")
	}
	if err := r.Open(context.Background(), OpenOptions{Token: "tk-1"}); err == nil {
		t.Fatal("缺少 viewerID 时应报错")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("等待条件超时")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
