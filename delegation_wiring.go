package main

import (
	"context"
	"log/slog"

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
	tokens twinrunner.TokenProvider,
	logger *slog.Logger,
) error {
	if logger == nil {
		logger = slog.Default()
	}
	if !cfg.IsEnabled() {
		return bus.Register(types.ExecutorWeb, web)
	}

	client := twinrunner.NewClient(cfg.BaseURL, cfg.Secret, cfg.RequestTimeout())
	executor := twinrunner.NewExecutor(twinrunner.ExecutorOptions{
		Web:            web,
		Client:         client,
		Tokens:         tokens,
		ReadyTimeout:   cfg.ReadyTimeout(),
		RequestTimeout: cfg.RequestTimeout(),
		Logger:         logger,
	})
	if err := bus.Register(types.ExecutorWeb, executor); err != nil {
		return err
	}
	return nil
}

// syncTwinRunnerOnStartup 清理上次进程遗留的 runner 页面，失败只记录警告。
func syncTwinRunnerOnStartup(cfg *config.TwinRunnerConfig, logger *slog.Logger) {
	if !cfg.IsEnabled() {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	client := twinrunner.NewClient(cfg.BaseURL, cfg.Secret, cfg.RequestTimeout())
	closeCtx, cancel := context.WithTimeout(context.Background(), cfg.RequestTimeout())
	defer cancel()
	if err := client.CloseAll(closeCtx, "backend_restart"); err != nil {
		logger.Warn("twin runner close-all on startup failed", "error", err)
	}
}
