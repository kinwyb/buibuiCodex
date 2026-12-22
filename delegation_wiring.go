package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/twinrunner"
	"github.com/kinwyb/buibuiCodex/core/ws"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	delegationtypes "github.com/kinwyb/buibuiCodex/internal/delegation"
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
) (delegationtypes.Recovery, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if !cfg.IsEnabled() {
		if err := bus.Register(messages.ExecutorWeb, web); err != nil {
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
	if err := bus.Register(messages.ExecutorWeb, executor); err != nil {
		return nil, err
	}
	return executor, nil
}

// webDelegationRecovery 未启用 twin_runner 时，仅复用重连后的在线执行器恢复数字分身任务。
type webDelegationRecovery struct{ web *ws.Server }

func (r webDelegationRecovery) ResumeDelegation(ctx context.Context, req delegationtypes.ResumeRequest) (messages.DelegationContext, error) {
	binding, err := r.web.WaitExecutor(ctx, req.UserID, webDelegationReadyWait)
	if err != nil {
		return messages.DelegationContext{}, err
	}
	if req.Delegation.Mode == messages.DelegationModeAction && messages.DelegationMode(binding.Mode) != messages.DelegationModeAction {
		return messages.DelegationContext{}, delegation.ErrExecutorModeUnsupported
	}
	d := req.Delegation
	d.TargetID = binding.TargetID
	r.web.RestoreDelegatedTask(req.ReqID, req.UserID, req.SessionID, binding.TargetID, d.Origin, req.CreatedAt)
	return d, nil
}

func (r webDelegationRecovery) ReplyDelegation(ctx context.Context, origin messages.DelegationOrigin, content string) error {
	return r.web.SendDelegationReply(ctx, origin, content)
}

// webDelegationReadyWait 未启用 twin runner 时等待人工执行器重连的时长。
const webDelegationReadyWait = 10 * time.Second
