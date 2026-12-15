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
func registerWebDelegation(
	bus *delegation.Bus,
	web *ws.Server,
	cfg *config.TwinRunnerConfig,
	client *twinrunner.Client,
	tokens twinrunner.TokenProvider,
	idle *twinrunner.IdleManager,
	logger *slog.Logger,
) error {
	if logger == nil {
		logger = slog.Default()
	}
	if !cfg.IsEnabled() {
		return bus.Register(types.ExecutorWeb, web)
	}

	executor := twinrunner.NewExecutor(twinrunner.ExecutorOptions{
		Web:            web,
		Client:         client,
		Tokens:         tokens,
		Idle:           idle,
		ReadyTimeout:   cfg.ReadyTimeout(),
		RequestTimeout: cfg.RequestTimeout(),
		Logger:         logger,
	})
	return bus.Register(types.ExecutorWeb, executor)
}

// closeTwinRunnerAll 关闭 runner 全部页面，失败只记录警告。
func closeTwinRunnerAll(client *twinrunner.Client, reason string, timeout time.Duration, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := client.CloseAll(closeCtx, reason); err != nil {
		logger.Warn("twin runner close-all failed", "reason", reason, "error", err)
	}
}
