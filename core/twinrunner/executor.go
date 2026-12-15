package twinrunner

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/types"
	"github.com/kinwyb/buibuiCodex/core/ws/server"
)

// ExecutorOptions 是数字分身 runner 执行器包装的依赖。
type ExecutorOptions struct {
	Web            *server.Server
	Client         *Client
	Tokens         TokenProvider
	ReadyTimeout   time.Duration
	RequestTimeout time.Duration
	Logger         *slog.Logger
}

// Executor 在无在线执行器时拉起 runner 页面并复用现有 Web 委派链路。
type Executor struct {
	opts ExecutorOptions
}

// NewExecutor 创建数字分身 runner 执行器包装。
func NewExecutor(opts ExecutorOptions) *Executor {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Executor{opts: opts}
}

// Delegate 优先复用在线执行器，否则按需打开 runner 页面并等待就绪。
func (e *Executor) Delegate(ctx context.Context, req types.DelegationRequest) (*types.DelegationResult, error) {
	if !e.opts.Web.DelegationEnabled() {
		return nil, delegation.ErrDelegationDisabled
	}
	if err := server.ValidateDelegationRequest(req); err != nil {
		return nil, err
	}
	if e.opts.Web.HasActiveExecutor(req.UserID) {
		return e.opts.Web.Delegate(ctx, req)
	}

	tokenCtx, cancel := context.WithTimeout(ctx, e.opts.RequestTimeout)
	token, err := e.opts.Tokens.Token(tokenCtx, req.UserID)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTokenUnavailable, err)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrTokenUnavailable
	}

	openCtx, cancel := context.WithTimeout(ctx, e.opts.RequestTimeout)
	err = e.opts.Client.Open(openCtx, OpenRequest{
		UserID: req.UserID,
		Token:  token,
		Mode:   string(req.Mode),
	})
	cancel()
	if err != nil {
		return nil, err
	}

	if _, err := e.opts.Web.WaitExecutor(ctx, req.UserID, e.opts.ReadyTimeout); err != nil {
		return nil, err
	}
	return e.opts.Web.Delegate(ctx, req)
}

// CancelLatest 透传到现有 Web 委派链路。
func (e *Executor) CancelLatest(ctx context.Context, origin types.DelegationOrigin) (bool, error) {
	return e.opts.Web.CancelLatest(ctx, origin)
}
