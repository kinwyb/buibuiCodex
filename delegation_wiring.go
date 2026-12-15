package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/twinrunner"
	"github.com/kinwyb/buibuiCodex/core/types"
	"github.com/kinwyb/buibuiCodex/core/ws"
)

// registerWebDelegation 注册 Web 执行器；启用 twin_runner 时包装 runner 拉起链路。
// 返回数字分身恢复协调器，未启用 twin_runner 时仅复用在线执行器恢复。
func registerWebDelegation(
	bus *delegation.Bus,
	web *ws.Server,
	cfg *config.TwinRunnerConfig,
	client *twinrunner.Client,
	tokens twinrunner.TokenProvider,
	logger *slog.Logger,
) (types.DelegationRecovery, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if !cfg.IsEnabled() {
		if err := bus.Register(types.ExecutorWeb, web); err != nil {
			return nil, err
		}
		return webDelegationRecovery{web: web}, nil
	}

	executor := twinrunner.NewExecutor(twinrunner.ExecutorOptions{
		Web:            web,
		Client:         client,
		Tokens:         tokens,
		ReadyTimeout:   cfg.ReadyTimeout(),
		RequestTimeout: cfg.RequestTimeout(),
		Logger:         logger,
	})
	if err := bus.Register(types.ExecutorWeb, executor); err != nil {
		return nil, err
	}
	return executor, nil
}

// webDelegationRecovery 未启用 twin_runner 时，仅复用重连后的在线执行器恢复数字分身任务。
type webDelegationRecovery struct{ web *ws.Server }

func (r webDelegationRecovery) ResumeDelegation(ctx context.Context, req types.DelegationResumeRequest) (types.DelegationContext, error) {
	binding, err := r.web.WaitExecutor(ctx, req.UserID, webDelegationReadyWait)
	if err != nil {
		return types.DelegationContext{}, err
	}
	if req.Delegation.Mode == types.DelegationModeAction && types.DelegationMode(binding.Mode) != types.DelegationModeAction {
		return types.DelegationContext{}, delegation.ErrExecutorModeUnsupported
	}
	d := req.Delegation
	d.TargetID = binding.TargetID
	r.web.RestoreDelegatedTask(req.ReqID, req.UserID, req.SessionID, binding.TargetID, d.Origin, req.CreatedAt)
	return d, nil
}

func (r webDelegationRecovery) ReplyDelegation(ctx context.Context, origin types.DelegationOrigin, content string) error {
	return r.web.SendDelegationReply(ctx, origin, content)
}

// webDelegationReadyWait 未启用 twin runner 时等待人工执行器重连的时长。
const webDelegationReadyWait = 10 * time.Second
