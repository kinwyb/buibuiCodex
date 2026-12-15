package twinrunner

import (
	"context"
	"log/slog"
	"time"
)

// ObserverOptions 是数字分身任务活动上报的依赖。
type ObserverOptions struct {
	Client  *Client
	Timeout time.Duration
	Logger  *slog.Logger
}

// Observer 通过 API 把任务与执行器变化通知 runner，由 runner 自己维护页面空闲回收状态，
// buibuiCodex 不保存任何 runner 会话状态。
type Observer struct {
	opts ObserverOptions
}

// NewObserver 创建数字分身活动上报器。
func NewObserver(opts ObserverOptions) *Observer {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Second
	}
	return &Observer{opts: opts}
}

// TaskStarted 通知 runner 该用户进入任务执行中，空闲回收不关闭页面。
func (o *Observer) TaskStarted(userID string) {
	o.setActive(userID, true)
}

// TaskEnded 通知 runner 任务结束，runner 从此刻开始计算空闲回收。
func (o *Observer) TaskEnded(userID string) {
	o.setActive(userID, false)
}

func (o *Observer) setActive(userID string, active bool) {
	if o == nil || o.opts.Client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), o.opts.Timeout)
		defer cancel()
		if err := o.opts.Client.SetActive(ctx, userID, active); err != nil {
			o.opts.Logger.Warn("twin runner set active failed", "userID", userID, "active", active, "error", err)
		}
	}()
}

// ExecutorRevoked 人工执行器接管后，通过 API 关闭被替换的 runner 页面。
func (o *Observer) ExecutorRevoked(userID, targetID string) {
	if o == nil || o.opts.Client == nil || targetID != ViewerID(userID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), o.opts.Timeout)
		defer cancel()
		if err := o.opts.Client.Close(ctx, userID, "revoked"); err != nil {
			o.opts.Logger.Warn("close revoked twin runner page failed", "userID", userID, "error", err)
		}
	}()
}
