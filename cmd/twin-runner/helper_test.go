package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
)

type fakePage struct {
	id       string
	mu       sync.Mutex
	closed   bool
	closeErr error
	onClose  func()
	done     chan struct{}
	doneOnce sync.Once
}

func newFakePage(id string, onClose func()) *fakePage {
	return &fakePage{
		id:      id,
		onClose: onClose,
		done:    make(chan struct{}),
	}
}

func (p *fakePage) Done() <-chan struct{} {
	return p.done
}

func (p *fakePage) markDone() {
	p.doneOnce.Do(func() {
		close(p.done)
	})
}

func (p *fakePage) Close(context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		p.markDone()
		return nil
	}
	p.closed = true
	err := p.closeErr
	onClose := p.onClose
	p.mu.Unlock()
	p.markDone()
	if onClose != nil {
		onClose()
	}
	return err
}

func (p *fakePage) simulateClosed() {
	p.markDone()
}

func (p *fakePage) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

type fakeBrowser struct {
	mu          sync.Mutex
	connected   bool
	generation  uint64
	nextID      int
	opens       []pageOpenOptions
	pages       []*fakePage
	events      []string
	openErr     error
	openGate    <-chan struct{}
	openStarted chan<- struct{}
}

func newFakeBrowser() *fakeBrowser {
	return &fakeBrowser{}
}

func (f *fakeBrowser) Connected(context.Context) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

func (f *fakeBrowser) Generation() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.generation
}

func (f *fakeBrowser) OpenPage(ctx context.Context, opts pageOpenOptions) (pageHandle, error) {
	f.mu.Lock()
	started := f.openStarted
	gate := f.openGate
	f.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.opens = append(f.opens, opts)
	if f.openErr != nil {
		f.events = append(f.events, "open_failed")
		return nil, f.openErr
	}
	f.nextID++
	id := fmt.Sprintf("page-%d", f.nextID)
	f.events = append(f.events, "open:"+id)
	page := newFakePage(id, func() {
		f.mu.Lock()
		f.events = append(f.events, "close:"+id)
		f.mu.Unlock()
	})
	f.pages = append(f.pages, page)
	f.connected = true
	if f.generation == 0 {
		f.generation = 1
	}
	return page, nil
}

func (f *fakeBrowser) Close(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected = false
	return nil
}

func (f *fakeBrowser) setOpenErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openErr = err
}

func (f *fakeBrowser) setConnected(connected bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected = connected
}

func (f *fakeBrowser) setGeneration(generation uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.generation = generation
}

func (f *fakeBrowser) openCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.opens)
}

func (f *fakeBrowser) lastOpen() pageOpenOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.opens) == 0 {
		return pageOpenOptions{}
	}
	return f.opens[len(f.opens)-1]
}

func (f *fakeBrowser) page(id int) *fakePage {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id < 1 || id > len(f.pages) {
		return nil
	}
	return f.pages[id-1]
}

func (f *fakeBrowser) eventList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.events))
	copy(out, f.events)
	return out
}

func testRunnerConfig() Config {
	return Config{
		Listen:                 "127.0.0.1:0",
		Secret:                 "test-runner-secret",
		FrontendBaseURL:        "http://stub.internal/",
		MaxPages:               4,
		MaxPageLifetimeMinutes: 240,
		Viewport:               "1440x900",
		Locale:                 "zh-CN",
		Timezone:               "Asia/Shanghai",
		ChromiumFlags:          DefaultConfig().ChromiumFlags,
	}
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func mapLookup(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}
