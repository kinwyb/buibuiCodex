// Package runner 在本机拉起数字分身页面执行器。
//
// 数字分身任务需要页面执行器时，服务端经 /ws/agent 下发 executor.open；
// 本机用独立浏览器上下文打开 bodaWay 前端，注入登录 token 与执行器标记，
// 页面再以 executor.ready 注册回服务端。executor.close 关闭页面。
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/launcher/flags"
	"github.com/go-rod/rod/lib/proto"
)

const (
	browserStartTimeout = 15 * time.Second
	browserProbeTimeout = 2 * time.Second
	pageCloseTimeout    = 5 * time.Second
	navigateTimeout     = 15 * time.Second
	viewportWidth       = 1440
	viewportHeight      = 900
	defaultLocale       = "zh-CN"
	defaultTimezone     = "Asia/Shanghai"
)

// Config 本机数字分身 runner 配置。
type Config struct {
	// FrontendURL bodaWay 前端地址（数字分身页面）
	FrontendURL string
	// AgentWSURL 注入页面的 buibuiCodex WS 地址（ws://host/ws）
	AgentWSURL string
	// BrowserPath 可选：Chrome/Chromium 可执行文件；为空自动查找
	BrowserPath string
	// ShowWindow 是否显示浏览器窗口；默认无头
	ShowWindow bool
	Logger     *slog.Logger
}

// OpenOptions 打开数字分身页面所需的会话参数（来自 executor.open）。
type OpenOptions struct {
	Token    string
	ViewerID string
	Mode     string
}

// Session 本机当前页面执行器摘要（对应协议 executor.sessions.result）。
type Session struct {
	ViewerID     string
	Mode         string
	State        string
	Busy         bool
	OpenedAt     int64
	LastActiveAt int64
}

// Runner 单用户本机数字分身页面执行器：同一时间只保留一个页面，新开替换旧页面。
type Runner struct {
	cfg Config
	log *slog.Logger

	newBrowser func(Config) (browserHandle, error)

	mu      sync.Mutex
	browser browserHandle
	page    *activePage
}

type activePage struct {
	viewerID     string
	mode         string
	openedAt     time.Time
	lastActiveAt time.Time
	handle       pageHandle
}

// New 创建本机 runner。
func New(cfg Config) *Runner {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Runner{
		cfg:        cfg,
		log:        cfg.Logger,
		newBrowser: newRodBrowser,
	}
}

// Open 打开数字分身页面；已存在页面时先关闭旧页面。
func (r *Runner) Open(ctx context.Context, opts OpenOptions) error {
	token := strings.TrimSpace(opts.Token)
	if token == "" {
		return errors.New("缺少登录 token")
	}
	viewerID := strings.TrimSpace(opts.ViewerID)
	if viewerID == "" {
		return errors.New("缺少 viewerID")
	}
	frontend := strings.TrimRight(strings.TrimSpace(r.cfg.FrontendURL), "/")
	if frontend == "" {
		return errors.New("未配置数字分身前端地址")
	}
	frontendURL := frontend + "/"

	script, err := buildInitScript(token, viewerID, frontendURL, r.cfg.AgentWSURL)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	_ = r.closeLocked()

	browser, err := r.ensureBrowserLocked(ctx)
	if err != nil {
		return fmt.Errorf("启动浏览器失败: %w", err)
	}
	handle, err := browser.OpenPage(ctx, pageOptions{
		ViewerID:    viewerID,
		InitScript:  script,
		FrontendURL: frontendURL,
		Width:       viewportWidth,
		Height:      viewportHeight,
		Locale:      defaultLocale,
		Timezone:    defaultTimezone,
	})
	if err != nil {
		_ = browser.Close(ctx)
		r.browser = nil
		return fmt.Errorf("打开数字分身页面失败: %w", err)
	}

	now := time.Now()
	page := &activePage{
		viewerID:     viewerID,
		mode:         normalizeMode(opts.Mode),
		openedAt:     now,
		lastActiveAt: now,
		handle:       handle,
	}
	r.page = page
	go r.watchPage(page)
	r.log.Info("数字分身页面已打开", "viewerID", viewerID, "mode", page.mode)
	return nil
}

// Close 关闭当前数字分身页面与浏览器；没有页面时幂等。
func (r *Runner) Close(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeLocked()
}

// Sessions 返回当前打开的页面执行器摘要。
func (r *Runner) Sessions() []Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.page == nil {
		return nil
	}
	return []Session{{
		ViewerID:     r.page.viewerID,
		Mode:         r.page.mode,
		State:        "open",
		OpenedAt:     r.page.openedAt.UnixMilli(),
		LastActiveAt: r.page.lastActiveAt.UnixMilli(),
	}}
}

func (r *Runner) watchPage(page *activePage) {
	<-page.handle.Done()
	r.mu.Lock()
	if r.page == page {
		r.page = nil
	}
	r.mu.Unlock()
	r.log.Info("数字分身页面已关闭", "viewerID", page.viewerID)
}

func (r *Runner) ensureBrowserLocked(ctx context.Context) (browserHandle, error) {
	if r.browser != nil {
		if r.browser.Connected(ctx) {
			return r.browser, nil
		}
		_ = r.browser.Close(ctx)
		r.browser = nil
	}
	browser, err := r.newBrowser(r.cfg)
	if err != nil {
		return nil, err
	}
	r.browser = browser
	return browser, nil
}

func (r *Runner) closeLocked() error {
	var errs []error
	if r.page != nil {
		page := r.page
		r.page = nil
		ctx, cancel := context.WithTimeout(context.Background(), pageCloseTimeout)
		if err := page.handle.Close(ctx); err != nil {
			errs = append(errs, fmt.Errorf("关闭数字分身页面失败: %w", err))
		}
		cancel()
	}
	if r.browser != nil {
		browser := r.browser
		r.browser = nil
		ctx, cancel := context.WithTimeout(context.Background(), pageCloseTimeout)
		if err := browser.Close(ctx); err != nil {
			errs = append(errs, fmt.Errorf("关闭浏览器失败: %w", err))
		}
		cancel()
	}
	return errors.Join(errs...)
}

func normalizeMode(mode string) string {
	if strings.TrimSpace(mode) == "" {
		return "read"
	}
	return strings.TrimSpace(mode)
}

// ---- 浏览器与页面 ----

type pageOptions struct {
	ViewerID    string
	InitScript  string
	FrontendURL string
	Width       int
	Height      int
	Locale      string
	Timezone    string
}

type pageHandle interface {
	Done() <-chan struct{}
	Close(ctx context.Context) error
}

type browserHandle interface {
	Connected(ctx context.Context) bool
	OpenPage(ctx context.Context, opts pageOptions) (pageHandle, error)
	Close(ctx context.Context) error
}

type rodBrowser struct {
	browser  *rod.Browser
	launcher *launcher.Launcher
	cancel   context.CancelFunc
}

func newRodBrowser(cfg Config) (browserHandle, error) {
	bin := strings.TrimSpace(cfg.BrowserPath)
	if bin == "" {
		found, ok := launcher.LookPath()
		if !ok {
			return nil, errors.New("未找到 Chrome/Chromium，请安装或在数字分身设置里填写浏览器路径")
		}
		bin = found
	}

	l := launcher.New().
		Bin(bin).
		Headless(!cfg.ShowWindow).
		Delete(flags.NoSandbox)
	// 页面后台运行（无头或窗口被遮挡）时保持定时器与渲染节奏，避免回执变慢。
	l.Set("disable-background-timer-throttling")
	l.Set("disable-renderer-backgrounding")
	l.Set("disable-backgrounding-occluded-windows")

	controlURL, err := l.Launch()
	if err != nil {
		if l.PID() != 0 {
			go l.Cleanup()
		}
		return nil, fmt.Errorf("启动浏览器: %w", err)
	}
	// 浏览器连接的生命周期跟随 runCtx（直到 Close），不能把带超时的 ctx 交出去，
	// 否则连接建立后 ctx 取消会把 CDP 连接一起断掉。
	runCtx, cancel := context.WithCancel(context.Background())
	browser := rod.New().Context(runCtx).ControlURL(controlURL)
	connectErr := make(chan error, 1)
	go func() { connectErr <- browser.Connect() }()
	select {
	case err := <-connectErr:
		if err != nil {
			cancel()
			l.Kill()
			go l.Cleanup()
			return nil, fmt.Errorf("连接浏览器: %w", err)
		}
	case <-time.After(browserStartTimeout):
		cancel()
		l.Kill()
		go l.Cleanup()
		return nil, errors.New("连接浏览器超时")
	}
	return &rodBrowser{browser: browser, launcher: l, cancel: cancel}, nil
}

func (b *rodBrowser) Connected(ctx context.Context) bool {
	probeCtx, cancel := context.WithTimeout(ctx, browserProbeTimeout)
	defer cancel()
	_, err := b.browser.Context(probeCtx).Version()
	return err == nil
}

func (b *rodBrowser) OpenPage(ctx context.Context, opts pageOptions) (pageHandle, error) {
	incognito, err := b.browser.Incognito()
	if err != nil {
		return nil, fmt.Errorf("创建浏览器上下文失败: %w", err)
	}
	page, err := incognito.Page(proto.TargetCreateTarget{})
	if err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), pageCloseTimeout)
		_ = incognito.Context(closeCtx).Close()
		cancel()
		return nil, fmt.Errorf("创建页面失败: %w", err)
	}
	handle := &rodPage{page: page, incognito: incognito, done: make(chan struct{})}
	if err := configurePage(ctx, page, opts); err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), pageCloseTimeout)
		_ = handle.Close(closeCtx)
		cancel()
		return nil, err
	}
	handle.watch()
	return handle, nil
}

func (b *rodBrowser) Close(_ context.Context) error {
	var err error
	if b.browser != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), pageCloseTimeout)
		err = b.browser.Context(closeCtx).Close()
		cancel()
	}
	if b.launcher != nil {
		b.launcher.Kill()
		go b.launcher.Cleanup()
	}
	if b.cancel != nil {
		b.cancel()
	}
	return err
}

func configurePage(ctx context.Context, page *rod.Page, opts pageOptions) error {
	p := page.Context(ctx)
	if err := p.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
		Width:             opts.Width,
		Height:            opts.Height,
		DeviceScaleFactor: 1,
		Mobile:            false,
	}); err != nil {
		return fmt.Errorf("设置视口失败: %w", err)
	}
	if opts.Locale != "" {
		ua, err := p.Eval(`() => navigator.userAgent`)
		if err != nil {
			return fmt.Errorf("读取 User-Agent 失败: %w", err)
		}
		if err := (proto.EmulationSetUserAgentOverride{
			UserAgent:      ua.Value.Str(),
			AcceptLanguage: opts.Locale,
		}).Call(p); err != nil {
			return fmt.Errorf("设置语言失败: %w", err)
		}
		if err := (proto.EmulationSetLocaleOverride{Locale: opts.Locale}).Call(p); err != nil {
			return fmt.Errorf("设置区域失败: %w", err)
		}
	}
	if opts.Timezone != "" {
		if err := (proto.EmulationSetTimezoneOverride{TimezoneID: opts.Timezone}).Call(p); err != nil {
			return fmt.Errorf("设置时区失败: %w", err)
		}
	}
	if _, err := p.EvalOnNewDocument(opts.InitScript); err != nil {
		return fmt.Errorf("注入页面初始化脚本失败: %w", err)
	}
	navCtx, cancel := context.WithTimeout(ctx, navigateTimeout)
	defer cancel()
	if err := page.Context(navCtx).Navigate(opts.FrontendURL); err != nil {
		return fmt.Errorf("打开数字分身前端失败（%s）: %w", opts.FrontendURL, err)
	}
	return nil
}

type rodPage struct {
	page      *rod.Page
	incognito *rod.Browser
	done      chan struct{}
	once      sync.Once
}

func (p *rodPage) Done() <-chan struct{} { return p.done }

func (p *rodPage) watch() {
	go func() {
		p.page.EachEvent(func(_ *proto.InspectorTargetCrashed) bool { return true })()
		p.markDone()
	}()
}

func (p *rodPage) markDone() {
	p.once.Do(func() { close(p.done) })
}

func (p *rodPage) Close(ctx context.Context) error {
	defer p.markDone()
	if err := p.incognito.Context(ctx).Close(); err != nil {
		if pageErr := p.page.Context(ctx).Close(); pageErr != nil {
			return errors.Join(err, pageErr)
		}
		return err
	}
	return nil
}

// ---- 页面初始化脚本 ----

type initScriptPayload struct {
	Token       string `json:"token"`
	ViewerID    string `json:"viewerID"`
	FrontendURL string `json:"frontendURL"`
}

// buildInitScript 生成页面初始化脚本：注入登录 token 与数字分身执行器标记。
// 只在目标前端的顶层窗口生效（同源判断），避免 iframe 被误注入。
func buildInitScript(token, viewerID, frontendURL, agentWSURL string) (string, error) {
	data, err := json.Marshal(initScriptPayload{
		Token:       token,
		ViewerID:    viewerID,
		FrontendURL: frontendURL,
	})
	if err != nil {
		return "", fmt.Errorf("序列化页面初始化脚本失败: %w", err)
	}
	script := fmt.Sprintf(`(() => {
  const __twin = %s;
  if (window !== window.top || window.location.origin !== new URL(__twin.frontendURL).origin) {
    return;
  }
  localStorage.setItem('boda_token', __twin.token);
  sessionStorage.setItem('buibui.agent.executor-enabled', 'true');
  sessionStorage.setItem('buibui.agent.viewer-id', __twin.viewerID);
  // 收起右侧助手（只留 44px 窄轨，AgentChatPage 变 display:none 不卸载），给截图留出更多页面内容。
  localStorage.setItem('boda_workbench.agent_collapsed', '1');
`, data)

	wsURL := strings.TrimSpace(agentWSURL)
	if wsURL != "" {
		settings, err := json.Marshal(map[string]string{"agentWsUrl": wsURL})
		if err != nil {
			return "", fmt.Errorf("序列化页面设置失败: %w", err)
		}
		script += fmt.Sprintf("  window.__BODA_SETTINGS__ = Object.assign(window.__BODA_SETTINGS__ || {}, %s);\n", settings)
	}
	script += "})();"
	return script, nil
}
