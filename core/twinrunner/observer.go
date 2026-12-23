package twinrunner

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common"
)

// ObserverOptions 是数字分身任务活动观察者的依赖。
type ObserverOptions struct {
	Runner         LocalRunner
	IdleTimeout    time.Duration // 任务结束后多久关闭本机页面
	RequestTimeout time.Duration
	Logger         *slog.Logger
}

// Observer 观察数字分身任务起止：
//   - 任务开始：取消空闲计时；
//   - 任务结束：启动空闲计时，到点通知本机关闭页面；
//   - 人工浏览器接管：立即关闭本机页面。
type Observer struct {
	opts ObserverOptions

	mu     sync.Mutex
	timers map[string]*time.Timer // userID -> 空闲关闭定时器
}

// NewObserver 创建数字分身活动观察者。
func NewObserver(opts ObserverOptions) *Observer {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = 15 * time.Second
	}
	return &Observer{
		opts:   opts,
		timers: make(map[string]*time.Timer),
	}
}

// TaskStarted 该用户进入任务执行中，取消空闲关闭。
func (o *Observer) TaskStarted(userID string) {
	if o == nil {
		return
	}
	o.stopTimer(userID)
}

// TaskEnded 任务结束，启动空闲计时；到点后通知本机关闭页面。
func (o *Observer) TaskEnded(userID string) {
	if o == nil || o.opts.Runner == nil || o.opts.IdleTimeout <= 0 {
		return
	}
	o.stopTimer(userID)
	timer := time.AfterFunc(o.opts.IdleTimeout, func() {
		o.stopTimer(userID)
		o.closePage(userID, "idle")
	})
	o.mu.Lock()
	o.timers[userID] = timer
	o.mu.Unlock()
}

// ExecutorRevoked 人工浏览器接管后，关闭被替换的本机页面。
func (o *Observer) ExecutorRevoked(userID, targetID string) {
	if o == nil || o.opts.Runner == nil || targetID != common.ViewerID(userID) {
		return
	}
	o.stopTimer(userID)
	go o.closePage(userID, "revoked")
}

// Stop 停止全部空闲计时（服务停止时调用）。
func (o *Observer) Stop() {
	if o == nil {
		return
	}
	o.mu.Lock()
	timers := o.timers
	o.timers = make(map[string]*time.Timer)
	o.mu.Unlock()
	for _, timer := range timers {
		timer.Stop()
	}
}

func (o *Observer) stopTimer(userID string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	if timer := o.timers[userID]; timer != nil {
		timer.Stop()
		delete(o.timers, userID)
	}
	o.mu.Unlock()
}

func (o *Observer) closePage(userID, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), o.opts.RequestTimeout)
	defer cancel()
	if err := o.opts.Runner.Close(ctx, userID, reason); err != nil {
		o.opts.Logger.Warn("close local twin runner page failed", "userID", userID, "reason", reason, "error", err)
	}
}
