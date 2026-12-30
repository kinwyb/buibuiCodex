package wiring

import (
	"context"
	"log/slog"
	"time"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/twinrunner"
	"github.com/kinwyb/buibuiCodex/core/ws"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/delegation"
)

// RegisterWebDelegation 注册 Web 数字分身执行器。
//
// runner 非空时包装 runner 拉起链路：无 Web 执行器时让 runner 起页面
// （本机 local-agent 优先，服务端 twin-runner 兜底）；
// 为空时只复用在线 Web 执行器（服务端 agent 仍可完成数字分身）。
func RegisterWebDelegation(
	bus *delegation.Bus,
	web *ws.Server,
	cfg *config.TwinRunnerConfig,
	runner twinrunner.LocalRunner,
	logger *slog.Logger,
) (delegation.Resumer, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if runner == nil {
		if err := bus.Register(messages.ExecutorWeb, web); err != nil {
			return nil, err
		}
		return webDelegationResumer{web: web}, nil
	}

	executor := twinrunner.NewExecutor(twinrunner.ExecutorOptions{
		Web:            web,
		Runner:         runner,
		ReadyTimeout:   cfg.ReadyTimeout(),
		RequestTimeout: cfg.RequestTimeout(),
		Logger:         logger,
	})
	if err := bus.Register(messages.ExecutorWeb, executor); err != nil {
		return nil, err
	}
	return executor, nil
}

// webDelegationResumer 未接入本机 runner 时，仅复用在线 Web 执行器恢复数字分身任务。
// 任务本身的跟踪与结果回发由 internal/delegation.Manager 负责。
type webDelegationResumer struct{ web *ws.Server }

func (r webDelegationResumer) ResumeDelegation(ctx context.Context, req delegation.ResumeRequest) (messages.DelegationContext, error) {
	binding, err := r.web.WaitExecutor(ctx, req.UserID, webDelegationReadyWait)
	if err != nil {
		return messages.DelegationContext{}, err
	}
	if req.Delegation.Mode == messages.DelegationModeAction && messages.DelegationMode(binding.Mode) != messages.DelegationModeAction {
		return messages.DelegationContext{}, messages.ErrExecutorModeUnsupported
	}
	d := req.Delegation
	d.TargetID = binding.TargetID
	return d, nil
}

// webDelegationReadyWait 未接入本机 runner 时等待 Web 执行器重连的时长。
const webDelegationReadyWait = 10 * time.Second
