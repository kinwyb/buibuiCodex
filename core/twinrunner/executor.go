package twinrunner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/kinwyb/buibuiCodex/core/ws/conn"
	"github.com/kinwyb/buibuiCodex/core/ws/server"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	delegationtypes "github.com/kinwyb/buibuiCodex/internal/delegation"
)

// ExecutorOptions 是数字分身 runner 执行器包装的依赖。
type ExecutorOptions struct {
	Web    *server.Server
	Runner LocalRunner // 本机 runner 控制面；为空表示不支持本机拉起页面
	// ReadyTimeout 等待页面执行器注册 executor.ready 的超时
	ReadyTimeout time.Duration
	// RequestTimeout 发送 executor.open/close 等控制帧的超时
	RequestTimeout time.Duration
	Logger         *slog.Logger
}

// Executor 在无 Web 执行器时让本机 runner 拉起页面，并复用现有 Web 委派链路。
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
	if opts.ReadyTimeout <= 0 {
		opts.ReadyTimeout = 10 * time.Second
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = 15 * time.Second
	}
	return &Executor{opts: opts}
}

// Delegate 数字分身委派入口：
//
//  1. agent 选择：本地 agent 在线即优先本地（数字分身 profile 优先，缺省本机默认 profile），
//     与是否启用 runner 无关；本地不在线时保留请求携带的通道默认 agent（空则服务端默认）。
//  2. 页面执行器：有在线 Web 执行器直接复用；没有则要求本机在线且启用 runner，
//     由本机 runner 启动页面，否则返回 ErrTwinOffline。
func (e *Executor) Delegate(ctx context.Context, req *messages.DelegationRequest) (*messages.DelegationResult, error) {
	if !e.opts.Web.DelegationEnabled() {
		return nil, messages.ErrDelegationDisabled
	}
	if err := server.ValidateDelegationRequest(req); err != nil {
		return nil, err
	}
	// 本地 agent 在线即优先本地执行（与数字分身 runner 无关）；
	// req.AgentName 通常来自渠道账号默认 agent，仅在本地不在线时作为服务端 agent 回退。
	if e.opts.Runner != nil {
		if localAgent := e.opts.Runner.LocalAgentID(req.UserID); localAgent != "" {
			req.AgentName = localAgent
		}
	}

	if !e.opts.Web.HasActiveExecutor(req.UserID) {
		if e.opts.Runner == nil || !e.opts.Runner.Available(req.UserID) {
			return nil, ErrTwinOffline
		}
		if _, err := e.ensure(ctx, req.UserID, req.Mode, false); err != nil && !errors.Is(err, errActiveExecutor) {
			return nil, err
		}
	}
	return e.opts.Web.Delegate(ctx, req)
}

// ensure 按用户合并并发的拉起流程，等待方按自身 ctx 退出。
// reuseRunner 为 true 时优先复用本机已存在的页面（恢复场景），
// 否则直接打开新页面（新委派场景）。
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
		sessions, err := e.opts.Runner.Sessions(ctx, userID)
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

	openCtx, cancel := context.WithTimeout(ctx, e.opts.RequestTimeout)
	err := e.opts.Runner.Open(openCtx, userID, string(mode))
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

// acceptBinding 在本机页面被人工浏览器抢先时关闭本机页面，否则继续委派。
func (e *Executor) acceptBinding(userID string, binding conn.ExecutorBinding) conn.ExecutorBinding {
	if binding.TargetID != common.ViewerID(userID) {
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

// ResumeDelegation 在服务重启后恢复数字分身任务：优先复用在线 Web 执行器；
// 没有 Web 执行器时要求本机 runner 可用，并优先复用已打开的本机页面。
func (e *Executor) ResumeDelegation(ctx context.Context, req delegationtypes.ResumeRequest) (messages.DelegationContext, error) {
	if !e.opts.Web.DelegationEnabled() {
		return messages.DelegationContext{}, messages.ErrDelegationDisabled
	}
	if req.Delegation.Executor != "" && req.Delegation.Executor != messages.ExecutorWeb {
		return messages.DelegationContext{}, messages.ErrExecutorUnavailable
	}
	if active, ok := e.opts.Web.ActiveExecutor(req.UserID); ok {
		return bindResume(req.Delegation, active)
	}
	if e.opts.Runner == nil || !e.opts.Runner.Available(req.UserID) {
		return messages.DelegationContext{}, ErrTwinOffline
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
	return bindResume(req.Delegation, binding)
}

func bindResume(d messages.DelegationContext, binding conn.ExecutorBinding) (messages.DelegationContext, error) {
	if d.Mode == messages.DelegationModeAction && messages.DelegationMode(binding.Mode) != messages.DelegationModeAction {
		return messages.DelegationContext{}, messages.ErrExecutorModeUnsupported
	}
	d.TargetID = binding.TargetID
	return d, nil
}

// closeWithTimeout 用后台超时上下文关闭本机页面，失败只记日志。
func (e *Executor) closeWithTimeout(userID, reason string) {
	if e.opts.Runner == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), e.opts.RequestTimeout)
	defer cancel()
	if err := e.opts.Runner.Close(ctx, userID, reason); err != nil {
		e.opts.Logger.Warn("close local twin runner page failed", "userID", userID, "reason", reason, "error", err)
	}
}

// CancelLatest 透传给 Web 执行器，兜底取消来源会话最近任务。
func (e *Executor) CancelLatest(ctx context.Context, kind messages.ExecutorType, origin messages.DelegationOrigin) (bool, error) {
	return e.opts.Web.CancelLatest(ctx, kind, origin)
}
