package twinrunner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/types"
	"github.com/kinwyb/buibuiCodex/core/ws/conn"
	"github.com/kinwyb/buibuiCodex/core/ws/server"
)

// ExecutorOptions 是数字分身 runner 执行器包装的依赖。
type ExecutorOptions struct {
	Web            *server.Server
	Client         *Client
	Tokens         TokenProvider
	Idle           *IdleManager
	ReadyTimeout   time.Duration
	RequestTimeout time.Duration
	Logger         *slog.Logger
}

// Executor 在无在线执行器时拉起 runner 页面并复用现有 Web 委派链路。
type Executor struct {
	opts ExecutorOptions

	ensureMu sync.Mutex
	ensuring map[string]*ensureCall
}

type ensureCall struct {
	done    chan struct{}
	binding conn.ExecutorBinding
	err     error
}

// errActiveExecutor 表示单飞槽位重检时已有在线执行器，无需再拉起 runner。
var errActiveExecutor = errors.New("active executor available")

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

	_, err := e.ensure(ctx, req.UserID, req.Mode)
	if errors.Is(err, errActiveExecutor) {
		return e.opts.Web.Delegate(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	return e.opts.Web.Delegate(ctx, req)
}

// ensure 按用户合并并发的拉起流程，等待方按自身 ctx 退出。
func (e *Executor) ensure(ctx context.Context, userID string, mode types.DelegationMode) (conn.ExecutorBinding, error) {
	e.ensureMu.Lock()
	call, ok := e.ensuring[userID]
	if !ok {
		if e.opts.Web.HasActiveExecutor(userID) {
			e.ensureMu.Unlock()
			return conn.ExecutorBinding{}, errActiveExecutor
		}
		if e.ensuring == nil {
			e.ensuring = make(map[string]*ensureCall)
		}
		call = &ensureCall{done: make(chan struct{})}
		e.ensuring[userID] = call
		go e.runEnsure(ctx, userID, mode, call)
	}
	e.ensureMu.Unlock()

	select {
	case <-call.done:
		return call.binding, call.err
	case <-ctx.Done():
		return conn.ExecutorBinding{}, ctx.Err()
	}
}

func (e *Executor) runEnsure(ctx context.Context, userID string, mode types.DelegationMode, call *ensureCall) {
	binding, err := e.openAndWait(ctx, userID, mode)

	e.ensureMu.Lock()
	call.binding = binding
	call.err = err
	delete(e.ensuring, userID)
	close(call.done)
	e.ensureMu.Unlock()
}

func (e *Executor) openAndWait(ctx context.Context, userID string, mode types.DelegationMode) (conn.ExecutorBinding, error) {
	ctx = context.WithoutCancel(ctx)
	tokenCtx, cancel := context.WithTimeout(ctx, e.opts.RequestTimeout)
	token, err := e.opts.Tokens.Token(tokenCtx, userID)
	cancel()
	if err != nil {
		return conn.ExecutorBinding{}, fmt.Errorf("%w: %w", ErrTokenUnavailable, err)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return conn.ExecutorBinding{}, ErrTokenUnavailable
	}

	openCtx, cancel := context.WithTimeout(ctx, e.opts.RequestTimeout)
	err = e.opts.Client.Open(openCtx, OpenRequest{
		UserID: userID,
		Token:  token,
		Mode:   string(mode),
	})
	cancel()
	if err != nil {
		return conn.ExecutorBinding{}, err
	}

	binding, err := e.opts.Web.WaitExecutor(ctx, userID, e.opts.ReadyTimeout)
	if err != nil {
		e.closeWithTimeout(userID, "ready_timeout")
		if errors.Is(err, server.ErrWaitExecutorTimeout) {
			return conn.ExecutorBinding{}, fmt.Errorf("%w: %w", ErrRunnerReadyTimeout, err)
		}
		return conn.ExecutorBinding{}, err
	}
	if binding.TargetID != ViewerID(userID) {
		go e.closeWithTimeout(userID, "superseded")
	} else if e.opts.Idle != nil {
		e.opts.Idle.Track(userID)
	}
	return binding, nil
}

// closeWithTimeout 用后台超时上下文关闭 runner 页面，失败只记日志。
func (e *Executor) closeWithTimeout(userID, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), e.opts.RequestTimeout)
	defer cancel()
	if err := e.opts.Client.Close(ctx, userID, reason); err != nil {
		e.opts.Logger.Warn("close twin runner page failed", "userID", userID, "reason", reason, "error", err)
	}
}

// CancelLatest 透传到现有 Web 委派链路。
func (e *Executor) CancelLatest(ctx context.Context, origin types.DelegationOrigin) (bool, error) {
	return e.opts.Web.CancelLatest(ctx, origin)
}
