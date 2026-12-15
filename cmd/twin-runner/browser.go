package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
)

type pageHandle interface {
	Done() <-chan struct{}
	Close(ctx context.Context) error
}

type pageOpenOptions struct {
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
		done:      make(chan struct{}),
	}
	if err := configurePage(ctx, page, opts); err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), browserCloseTimeout)
		_ = handle.Close(closeCtx)
		cancel()
		return nil, err
	}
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
	defer p.markDone()
	if err := p.incognito.Context(ctx).Close(); err != nil {
		if pageErr := p.page.Context(ctx).Close(); pageErr != nil {
			return errors.Join(err, pageErr)
		}
		return err
	}
	return nil
}
