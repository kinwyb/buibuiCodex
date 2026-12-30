package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/launcher/flags"
	"github.com/go-rod/rod/lib/proto"
)

const (
	browserStartTimeout = 15 * time.Second
	browserProbeTimeout = 2 * time.Second
	browserCloseTimeout = 3 * time.Second
	navigateTimeout     = 15 * time.Second

	pageStateTimeout = time.Second
	diagTextLimit    = 500
	// wsFrameWindow 只记页面打开后这段时间内的 WS 帧，够覆盖握手与 executor.ready，之后不刷屏。
	wsFrameWindow = 30 * time.Second
)

// tokenQueryPattern 用于日志脱敏 URL 上的 token 查询参数。
var tokenQueryPattern = regexp.MustCompile("(token=)[^&\\s\"'`]+")

type pageHandle interface {
	Done() <-chan struct{}
	Close(ctx context.Context) error
}

type pageOpenOptions struct {
	UserID      string
	Token       string
	ViewerID    string
	InitScript  string
	FrontendURL string
	Width       int
	Height      int
	Locale      string
	Timezone    string
}

type browserBackend interface {
	Connected(ctx context.Context) bool
	Generation() uint64
	OpenPage(ctx context.Context, opts pageOpenOptions) (pageHandle, error)
	Close(ctx context.Context) error
}

type rodBrowser struct {
	cfg    Config
	logger *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc

	mu           sync.Mutex
	browser      *rod.Browser
	launcher     *launcher.Launcher
	connCancel   context.CancelFunc
	generation   uint64
	startTimeout time.Duration
	starting     atomic.Bool
}

type browserStartResult struct {
	browser  *rod.Browser
	launcher *launcher.Launcher
	err      error
}

func newRodBrowser(cfg Config, logger *slog.Logger) *rodBrowser {
	if logger == nil {
		logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &rodBrowser{
		cfg:          cfg,
		logger:       logger,
		ctx:          ctx,
		cancel:       cancel,
		startTimeout: browserStartTimeout,
	}
}

func (b *rodBrowser) Connected(_ context.Context) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.browser == nil {
		return false
	}
	probeCtx, cancel := context.WithTimeout(b.ctx, browserProbeTimeout)
	defer cancel()
	if _, err := b.browser.Context(probeCtx).Version(); err != nil {
		b.stopLocked()
		return false
	}
	return true
}

func (b *rodBrowser) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

func (b *rodBrowser) OpenPage(ctx context.Context, opts pageOpenOptions) (pageHandle, error) {
	browser, err := b.ensure()
	if err != nil {
		return nil, err
	}
	incognito, err := browser.Incognito()
	if err != nil {
		return nil, fmt.Errorf("create browser context: %w", err)
	}
	page, err := incognito.Page(proto.TargetCreateTarget{})
	if err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), browserCloseTimeout)
		_ = incognito.Context(closeCtx).Close()
		cancel()
		return nil, fmt.Errorf("create page: %w", err)
	}

	handle := &rodPage{
		page:      page,
		incognito: incognito,
		logger:    b.logger,
		userID:    opts.UserID,
		viewerID:  opts.ViewerID,
		token:     opts.Token,
		done:      make(chan struct{}),
	}
	handle.startDiagnostics()
	if err := configurePage(ctx, page, opts); err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), browserCloseTimeout)
		_ = handle.Close(closeCtx)
		cancel()
		return nil, err
	}
	handle.logPageState("opened")
	handle.watch()
	return handle, nil
}

func (b *rodBrowser) Close(_ context.Context) error {
	if b.starting.Load() {
		b.cancel()
	}
	b.mu.Lock()
	b.stopLocked()
	b.mu.Unlock()
	b.cancel()
	return nil
}

func (b *rodBrowser) ensure() (*rod.Browser, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.browser != nil {
		probeCtx, cancel := context.WithTimeout(b.ctx, browserProbeTimeout)
		_, err := b.browser.Context(probeCtx).Version()
		cancel()
		if err == nil {
			return b.browser, nil
		}
		b.stopLocked()
	}
	if err := b.startLocked(); err != nil {
		return nil, err
	}
	return b.browser, nil
}

func (b *rodBrowser) startLocked() error {
	b.starting.Store(true)
	defer b.starting.Store(false)

	connCtx, connCancel := context.WithCancel(b.ctx)
	resultCh := make(chan browserStartResult, 1)
	go func() {
		resultCh <- b.launchAndConnect(connCtx)
	}()

	timer := time.NewTimer(b.startTimeout)
	defer timer.Stop()
	select {
	case result := <-resultCh:
		if result.err != nil {
			connCancel()
			return result.err
		}
		if err := connCtx.Err(); err != nil {
			connCancel()
			cleanupBrowserStart(result)
			return fmt.Errorf("start browser: %w", err)
		}
		b.browser = result.browser
		b.launcher = result.launcher
		b.connCancel = connCancel
		b.generation++
		b.logger.Info("browser connected", "generation", b.generation)
		return nil
	case <-timer.C:
		connCancel()
		select {
		case result := <-resultCh:
			cleanupBrowserStart(result)
		case <-time.After(browserCloseTimeout):
			go func() {
				cleanupBrowserStart(<-resultCh)
			}()
		}
		return fmt.Errorf("start browser: timeout after %s", b.startTimeout)
	}
}

func (b *rodBrowser) launchAndConnect(ctx context.Context) browserStartResult {
	launcherInstance := launcher.New().Context(ctx)
	launcherInstance.Headless(true).Delete(flags.NoSandbox)
	if b.cfg.BrowserPath != "" {
		launcherInstance.Bin(b.cfg.BrowserPath)
	} else if found, ok := launcher.LookPath(); ok {
		launcherInstance.Bin(found)
	}
	if b.cfg.Locale != "" {
		launcherInstance.Set("lang", b.cfg.Locale)
		launcherInstance.Set("accept-lang", b.cfg.Locale)
	}
	applyChromiumFlags(launcherInstance, b.cfg.ChromiumFlags)

	controlURL, err := launcherInstance.Launch()
	if err != nil {
		if launcherInstance.PID() != 0 {
			go launcherInstance.Cleanup()
		}
		return browserStartResult{err: fmt.Errorf("launch browser: %w", err)}
	}
	browser := rod.New().Context(ctx).ControlURL(controlURL)
	if err := browser.Connect(); err != nil {
		launcherInstance.Kill()
		go launcherInstance.Cleanup()
		return browserStartResult{err: fmt.Errorf("connect browser: %w", err)}
	}
	return browserStartResult{browser: browser, launcher: launcherInstance}
}

func cleanupBrowserStart(result browserStartResult) {
	if result.browser != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), browserCloseTimeout)
		_ = result.browser.Context(closeCtx).Close()
		cancel()
	}
	if result.launcher != nil {
		result.launcher.Kill()
		go result.launcher.Cleanup()
	}
}

func (b *rodBrowser) stopLocked() {
	browser, launcherInstance, connCancel := b.browser, b.launcher, b.connCancel
	b.browser = nil
	b.launcher = nil
	b.connCancel = nil
	if browser != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), browserCloseTimeout)
		err := browser.Context(closeCtx).Close()
		cancel()
		if err != nil && launcherInstance != nil {
			launcherInstance.Kill()
		}
	} else if launcherInstance != nil {
		launcherInstance.Kill()
	}
	if connCancel != nil {
		connCancel()
	}
	if launcherInstance != nil {
		go launcherInstance.Cleanup()
	}
}

func applyChromiumFlags(launcherInstance *launcher.Launcher, rawFlags []string) {
	for _, item := range rawFlags {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		item = strings.TrimLeft(item, "-")
		name, value, hasValue := strings.Cut(item, "=")
		if name == "" {
			continue
		}
		if hasValue {
			launcherInstance.Set(flags.Flag(name), value)
		} else {
			launcherInstance.Set(flags.Flag(name))
		}
	}
}

func configurePage(ctx context.Context, page *rod.Page, opts pageOpenOptions) error {
	p := page.Context(ctx)
	if err := p.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
		Width:             opts.Width,
		Height:            opts.Height,
		DeviceScaleFactor: 1,
		Mobile:            false,
	}); err != nil {
		return fmt.Errorf("set viewport: %w", err)
	}
	if opts.Locale != "" {
		ua, err := p.Eval(`() => navigator.userAgent`)
		if err != nil {
			return fmt.Errorf("read user agent: %w", err)
		}
		if err := (proto.EmulationSetUserAgentOverride{
			UserAgent:      ua.Value.Str(),
			AcceptLanguage: opts.Locale,
		}).Call(p); err != nil {
			return fmt.Errorf("set locale: %w", err)
		}
		if err := (proto.EmulationSetLocaleOverride{Locale: opts.Locale}).Call(p); err != nil {
			return fmt.Errorf("set locale override: %w", err)
		}
	}
	if opts.Timezone != "" {
		if err := (proto.EmulationSetTimezoneOverride{TimezoneID: opts.Timezone}).Call(p); err != nil {
			return fmt.Errorf("set timezone: %w", err)
		}
	}
	if _, err := p.EvalOnNewDocument(opts.InitScript); err != nil {
		return fmt.Errorf("install init script: %w", err)
	}
	navCtx, cancel := context.WithTimeout(ctx, navigateTimeout)
	defer cancel()
	if err := page.Context(navCtx).Navigate(opts.FrontendURL); err != nil {
		return fmt.Errorf("navigate frontend: %w", err)
	}
	return nil
}

type rodPage struct {
	page      *rod.Page
	incognito *rod.Browser
	logger    *slog.Logger
	userID    string
	viewerID  string
	token     string
	diagStop  context.CancelFunc
	wsStop    context.CancelFunc
	done      chan struct{}
	doneOnce  sync.Once
}

func (p *rodPage) Done() <-chan struct{} {
	return p.done
}

func (p *rodPage) watch() {
	go func() {
		p.page.EachEvent(func(_ *proto.InspectorTargetCrashed) bool {
			return true
		})()
		p.markDone()
	}()
}

func (p *rodPage) markDone() {
	p.doneOnce.Do(func() {
		close(p.done)
	})
}

func (p *rodPage) Close(ctx context.Context) error {
	p.logPageState("closing")
	if p.diagStop != nil {
		p.diagStop()
	}
	if p.wsStop != nil {
		p.wsStop()
	}
	defer p.markDone()
	if err := p.incognito.Context(ctx).Close(); err != nil {
		if pageErr := p.page.Context(ctx).Close(); pageErr != nil {
			return errors.Join(err, pageErr)
		}
		return err
	}
	return nil
}

// startDiagnostics 把页面侧的关键信号（JS 异常、浏览器报错、WS 握手与执行器注册）接到 runner 日志。
// 页面“打开成功但一直不就绪”时，这里是唯一能看到页面里发生了什么的地方。
func (p *rodPage) startDiagnostics() {
	if p.logger == nil {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	p.diagStop = stop
	wait := p.page.Context(ctx).EachEvent(
		p.onConsole,
		p.onException,
		p.onLogEntry,
	)
	go wait()

	// WS 只在前 wsFrameWindow 内看，握手和 executor.ready 都发生在页面刚打开时。
	wsCtx, wsStop := context.WithTimeout(context.Background(), wsFrameWindow)
	p.wsStop = wsStop
	waitWS := p.page.Context(wsCtx).EachEvent(
		p.onWebSocketCreated,
		p.onWebSocketHandshake,
		p.onWebSocketFrameSent,
		p.onWebSocketFrameReceived,
		p.onWebSocketFrameError,
	)
	go waitWS()
}

// logPageState 记录当前 URL、标题与注入的登录态，定位“页面打开了却没就绪”时落在哪一步。
func (p *rodPage) logPageState(stage string) {
	if p.logger == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pageStateTimeout)
	defer cancel()
	page := p.page.Context(ctx)
	href, err := page.Eval(`() => location.href`)
	if err != nil {
		p.logger.Warn("twin page state", "userID", p.userID, "viewerID", p.viewerID, "stage", stage, "error", err)
		return
	}
	attrs := []any{
		"userID", p.userID,
		"viewerID", p.viewerID,
		"stage", stage,
		"url", p.sanitize(href.Value.Str()),
	}
	if title, err := page.Eval(`() => document.title`); err == nil {
		attrs = append(attrs, "title", p.sanitize(title.Value.Str()))
	}
	if storage, err := page.Eval(`() => JSON.stringify({
  enabled: sessionStorage.getItem('buibui.agent.executor-enabled'),
  viewer: sessionStorage.getItem('buibui.agent.viewer-id'),
  hasToken: !!localStorage.getItem('boda_token')
})`); err == nil {
		attrs = append(attrs, "storage", p.sanitize(storage.Value.Str()))
	}
	p.logger.Info("twin page state", attrs...)
}

// onConsole 只记前端 console.error/warn，普通 console.log 不记。
func (p *rodPage) onConsole(e *proto.RuntimeConsoleAPICalled) {
	switch e.Type {
	case proto.RuntimeConsoleAPICalledTypeError, proto.RuntimeConsoleAPICalledTypeAssert, proto.RuntimeConsoleAPICalledTypeWarning:
	default:
		return
	}
	p.logger.Warn("twin page console",
		"userID", p.userID,
		"viewerID", p.viewerID,
		"type", string(e.Type),
		"text", p.sanitize(truncateText(consoleText(e.Args), diagTextLimit)),
	)
}

func (p *rodPage) onException(e *proto.RuntimeExceptionThrown) {
	details := e.ExceptionDetails
	if details == nil {
		return
	}
	text := details.Text
	if details.Exception != nil && details.Exception.Description != "" {
		text = details.Exception.Description
	}
	p.logger.Warn("twin page exception",
		"userID", p.userID,
		"viewerID", p.viewerID,
		"text", p.sanitize(truncateText(text, diagTextLimit)),
		"url", p.sanitize(details.URL),
		"line", details.LineNumber,
	)
}

// onLogEntry 只记浏览器侧 warning/error，例如资源 401、WebSocket 握手失败、Mixed Content。
func (p *rodPage) onLogEntry(e *proto.LogEntryAdded) {
	entry := e.Entry
	if entry == nil {
		return
	}
	switch entry.Level {
	case proto.LogLogEntryLevelError, proto.LogLogEntryLevelWarning:
	default:
		return
	}
	attrs := []any{
		"userID", p.userID,
		"viewerID", p.viewerID,
		"source", string(entry.Source),
		"text", p.sanitize(truncateText(entry.Text, diagTextLimit)),
	}
	if entry.URL != "" {
		attrs = append(attrs, "url", p.sanitize(entry.URL))
	}
	p.logger.Warn("twin page log", attrs...)
}

// sanitize 抹掉日志里的 token：既替换已知 token 原文，也脱敏 URL 上的 token 查询参数。
func (p *rodPage) sanitize(text string) string {
	if p.token != "" {
		text = strings.ReplaceAll(text, p.token, "***")
	}
	return tokenQueryPattern.ReplaceAllString(text, "${1}***")
}

func consoleText(args []*proto.RuntimeRemoteObject) string {
	parts := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == nil {
			continue
		}
		switch {
		case !arg.Value.Nil():
			parts = append(parts, arg.Value.String())
		case arg.Description != "":
			parts = append(parts, arg.Description)
		default:
			parts = append(parts, string(arg.Type))
		}
	}
	return strings.Join(parts, " ")
}

func truncateText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

func (p *rodPage) onWebSocketCreated(e *proto.NetworkWebSocketCreated) {
	p.logger.Info("twin page ws created",
		"userID", p.userID,
		"viewerID", p.viewerID,
		"url", p.sanitize(e.URL),
	)
}

func (p *rodPage) onWebSocketHandshake(e *proto.NetworkWebSocketHandshakeResponseReceived) {
	if e.Response == nil {
		return
	}
	p.logger.Info("twin page ws handshake",
		"userID", p.userID,
		"viewerID", p.viewerID,
		"status", e.Response.Status,
		"text", e.Response.StatusText,
	)
}

func (p *rodPage) onWebSocketFrameSent(e *proto.NetworkWebSocketFrameSent) {
	p.logWebSocketFrame("sent", e.Response)
}

func (p *rodPage) onWebSocketFrameReceived(e *proto.NetworkWebSocketFrameReceived) {
	p.logWebSocketFrame("recv", e.Response)
}

func (p *rodPage) onWebSocketFrameError(e *proto.NetworkWebSocketFrameError) {
	p.logger.Warn("twin page ws error",
		"userID", p.userID,
		"viewerID", p.viewerID,
		"error", p.sanitize(e.ErrorMessage),
	)
}

// diagWSFrames 只记和“执行器能否就绪”直接相关的帧，业务帧不记。
var diagWSFrames = map[string]bool{
	"system/hello":          true, // 连接身份 + digitalTwin 开关
	"client/executor.ready": true, // 页面声明成为执行器
	"system/ack":            true, // 执行器受理结果
	"system/error":          true, // 服务端拒绝原因
}

func (p *rodPage) logWebSocketFrame(dir string, frame *proto.NetworkWebSocketFrame) {
	if frame == nil || frame.Opcode != 1 {
		return
	}
	var env struct {
		Kind string          `json:"kind"`
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(frame.PayloadData), &env); err != nil {
		return
	}
	key := env.Kind + "/" + env.Type
	if !diagWSFrames[key] {
		return
	}
	p.logger.Info("twin page ws frame",
		"userID", p.userID,
		"viewerID", p.viewerID,
		"dir", dir,
		"data", p.sanitize(describeFrame(key, env.Data)),
	)
	if key != "system/hello" {
		return
	}
	var hello struct {
		UserID string `json:"userID"`
	}
	// token 的 EDP 身份和委派用户对不上时，服务端把执行器挂在 wsUserID 名下，WaitExecutor 永远等不到。
	if json.Unmarshal(env.Data, &hello) == nil && hello.UserID != "" && hello.UserID != p.userID {
		p.logger.Warn("twin page identity mismatch",
			"userID", p.userID,
			"wsUserID", hello.UserID,
			"viewerID", p.viewerID,
		)
	}
}

// describeFrame 把关键帧压成一行：hello 只留连接身份与 digitalTwin，其余留截断的 data。
func describeFrame(key string, data json.RawMessage) string {
	if key == "system/hello" {
		var hello struct {
			UserID      string          `json:"userID"`
			DigitalTwin json.RawMessage `json:"digitalTwin"`
		}
		if json.Unmarshal(data, &hello) != nil {
			return key
		}
		text := key
		if hello.UserID != "" {
			text += " wsUserID=" + hello.UserID
		}
		if len(hello.DigitalTwin) > 0 {
			text += " digitalTwin=" + truncateText(string(hello.DigitalTwin), 200)
		}
		return text
	}
	if len(data) > 0 {
		return key + " " + truncateText(string(data), 200)
	}
	return key
}
