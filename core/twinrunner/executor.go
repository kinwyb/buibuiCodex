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
	"github.com/kinwyb/buibuiCodex/core/ws/conn"
	"github.com/kinwyb/buibuiCodex/core/ws/server"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	delegationtypes "github.com/kinwyb/buibuiCodex/internal/delegation"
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
func (e *Executor) Delegate(ctx context.Context, req messages.DelegationRequest) (*messages.DelegationResult, error) {
	if !e.opts.Web.DelegationEnabled() {
		return nil, delegation.ErrDelegationDisabled
	}
	if err := server.ValidateDelegationRequest(req); err != nil {
		return nil, err
	}
	if !e.opts.Web.HasActiveExecutor(req.UserID) {
		_, err := e.ensure(ctx, req.UserID, req.Mode, false)
		if err != nil && !errors.Is(err, errActiveExecutor) {
			return nil, err
		}
	}
	return e.opts.Web.Delegate(ctx, req)
}

// ensure 按用户合并并发的拉起流程，等待方按自身 ctx 退出。
// reuseRunner 为 true 时优先复用 runner 里已存在的页面（恢复场景），
// 否则直接打开新页面刷新 token 与模式（新委派场景）。
func (e *Executor) ensure(ctx context.Context, userID string, mode messages.DelegationMode, reuseRunner bool) (conn.ExecutorBinding, error) {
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
		go e.runEnsure(ctx, userID, mode, reuseRunner, call)
	}
	e.ensureMu.Unlock()

	select {
	case <-call.done:
		return call.binding, call.err
	case <-ctx.Done():
		return conn.ExecutorBinding{}, ctx.Err()
	}
}

func (e *Executor) runEnsure(ctx context.Context, userID string, mode messages.DelegationMode, reuseRunner bool, call *ensureCall) {
	binding, err := e.openOrReuse(ctx, userID, mode, reuseRunner)

	e.ensureMu.Lock()
	call.binding = binding
	call.err = err
	delete(e.ensuring, userID)
	close(call.done)
	e.ensureMu.Unlock()
}

func (e *Executor) openOrReuse(ctx context.Context, userID string, mode messages.DelegationMode, reuseRunner bool) (conn.ExecutorBinding, error) {
	ctx = context.WithoutCancel(ctx)
	if reuseRunner {
		sessions, err := e.opts.Client.Sessions(ctx)
		if err != nil {
			return conn.ExecutorBinding{}, err
		}
		if hasRunnerSession(sessions, userID) {
			binding, waitErr := e.opts.Web.WaitExecutor(ctx, userID, e.opts.ReadyTimeout)
			if waitErr == nil {
				return e.acceptBinding(userID, binding), nil
			}
			if !errors.Is(waitErr, server.ErrWaitExecutorTimeout) {
				return conn.ExecutorBinding{}, waitErr
			}
			e.closeWithTimeout(userID, "ready_timeout")
		}
	}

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
	return e.acceptBinding(userID, binding), nil
}

// acceptBinding 在 runner 页面被人工浏览器抢先时关闭 runner 页面，否则开始空闲计时。
func (e *Executor) acceptBinding(userID string, binding conn.ExecutorBinding) conn.ExecutorBinding {
	if binding.TargetID != ViewerID(userID) {
		go e.closeWithTimeout(userID, "superseded")
	}
	return binding
}

func hasRunnerSession(sessions []SessionInfo, userID string) bool {
	for _, sess := range sessions {
		if sess.UserID == userID {
			return true
		}
	}
	return false
}

// ResumeDelegation 在服务重启后恢复数字分身任务：确保执行器在线（优先复用 runner 已有页面），
// 并把任务重新纳入结果回发跟踪。
func (e *Executor) ResumeDelegation(ctx context.Context, req delegationtypes.ResumeRequest) (messages.DelegationContext, error) {
	if !e.opts.Web.DelegationEnabled() {
		return messages.DelegationContext{}, delegation.ErrDelegationDisabled
	}
	if req.Delegation.Executor != "" && req.Delegation.Executor != messages.ExecutorWeb {
		return messages.DelegationContext{}, delegation.ErrExecutorUnavailable
	}
	binding, err := e.ensure(ctx, req.UserID, req.Delegation.Mode, true)
	if errors.Is(err, errActiveExecutor) {
		if active, ok := e.opts.Web.ActiveExecutor(req.UserID); ok {
			binding, err = active, nil
		}
	}
	if err != nil {
		return messages.DelegationContext{}, err
	}
	if req.Delegation.Mode == messages.DelegationModeAction && messages.DelegationMode(binding.Mode) != messages.DelegationModeAction {
		return messages.DelegationContext{}, delegation.ErrExecutorModeUnsupported
	}
	d := req.Delegation
	d.TargetID = binding.TargetID
	e.opts.Web.RestoreDelegatedTask(req.ReqID, req.UserID, req.SessionID, binding.TargetID, d.Origin, req.CreatedAt)
	return d, nil
}

// ReplyDelegation 把无需继续执行的任务结果或失败原因回发来源渠道。
func (e *Executor) ReplyDelegation(ctx context.Context, origin messages.DelegationOrigin, content string) error {
	replyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.opts.RequestTimeout)
	defer cancel()
	return e.opts.Web.SendDelegationReply(replyCtx, origin, content)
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
func (e *Executor) CancelLatest(ctx context.Context, origin messages.DelegationOrigin) (bool, error) {
	return e.opts.Web.CancelLatest(ctx, origin)
}
