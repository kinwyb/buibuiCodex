package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gookit/rotatefile"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/twinrunner"
	"github.com/kinwyb/buibuiCodex/core/wiring"
	"github.com/kinwyb/buibuiCodex/core/ws"
	internalapp "github.com/kinwyb/buibuiCodex/internal"
	"github.com/kinwyb/buibuiCodex/internal/agents/remote"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/mcp"
	"github.com/kinwyb/buibuiCodex/mcp/edp"
)

func main() {
	cfgPath := "/Users/wangyingbin/Developer/go/src/bgAgent/buibuiCodex/buibui.json"
	_, err := os.Stat(cfgPath)
	isDev := err == nil
	if !isDev {
		cfgPath, err = getConfigPath()
	}
	if err != nil {
		slog.Error("config path err", "error", err)
		return
	}

	ctx := context.Background()
	cfg, err := config.Load(cfgPath)
	if err != nil {
		slog.Error("load config failed: ", "error", err)
		return
	}
	initLog(cfg.Log)
	loaded, err := wiring.LoadRuntimeConfig(ctx, cfg, os.Getenv)
	if err != nil {
		slog.Error("load runtime config failed", "error", err)
		return
	}
	wiring.LogLoadedRuntimeConfig(loaded)
	adminServer, err := wiring.StartAdminServer(ctx, cfg, loaded)
	if err != nil {
		slog.Error("start admin API failed", "error", err)
		return
	}
	if adminServer != nil {
		defer func() {
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			_ = adminServer.Stop(shutdownCtx)
		}()
	}
	runtimeCfg := loaded.Config
	dataStorage := loaded.Data

	var hotRestartDigest, hotConfigDigest []byte
	if adminServer != nil && loaded.Source == config.RuntimeConfigSourceDB {
		hotRestartDigest, err = loaded.AdminService.RestartOnlyDigest(runtimeCfg)
		if err != nil {
			slog.Error("build restart config digest failed", "error", err)
			return
		}
		hotConfigDigest, err = loaded.AdminService.HotOnlyDigest(runtimeCfg)
		if err != nil {
			slog.Error("build hot config digest failed", "error", err)
			return
		}
	}

	// 恢复扫描要等 ws/本机 agent 链路就绪后再放行，避免恢复 turn 的界面工具无传输层。
	recoveryGate := make(chan struct{})
	manager := internalapp.New(internalapp.Options{
		Data:         dataStorage,
		RecoveryGate: recoveryGate,
	})
	defer manager.Stop()

	// 本机 agent 连接中心：/ws/agent 握手鉴权、agent 注册、runner 控制都走它。
	remoteHub := remote.NewHub(manager, slog.Default())
	manager.BindRemoteAgents(remoteHub)
	// 页面 runner：本机 local-agent 优先，启用 twin-runner 时由服务端兜底。
	var serverRunner twinrunner.LocalRunner
	if runtimeCfg.TwinRunner.IsEnabled() {
		serverClient := twinrunner.NewClient(
			runtimeCfg.TwinRunner.BaseURL,
			runtimeCfg.TwinRunner.Secret,
			runtimeCfg.TwinRunner.RequestTimeout(),
		)
		serverRunner = twinrunner.NewServerRunner(serverClient, twinrunner.EDPTokenProvider())
	}
	runner := twinrunner.NewChainRunner(twinrunner.NewRemoteRunner(remoteHub), serverRunner, slog.Default())
	runnerObserver := twinrunner.NewObserver(twinrunner.ObserverOptions{
		Runner:         runner,
		IdleTimeout:    runtimeCfg.TwinRunner.IdleClose(),
		RequestTimeout: runtimeCfg.TwinRunner.RequestTimeout(),
		Logger:         slog.Default(),
	})
	defer runnerObserver.Stop()
	manager.SetDelegationTaskObserver(runnerObserver)

	err = manager.InitFromConfig(wiring.AgentConfigFromCore(&runtimeCfg.ManagerConfig))
	if err != nil {
		slog.Error("register agents failed ", "error", err)
		return
	}
	if adminServer != nil && manager.CronManager() != nil {
		adminServer.SetTaskService(manager.CronManager())
	}

	mcpConfig := runtimeCfg.McpServer
	mcpConfig.SetDefaults()
	ms := mcp.NewMcp(&mcp.Config{
		Name:      mcpConfig.Name,
		WorkSpace: filepath.Join(cfg.Workspace, "mcp"),
		Address:   fmt.Sprintf(":%d", mcpConfig.Port),
		Version:   mcpConfig.Version,
		BaseURL:   mcpConfig.BaseURL,
		UserMap:   mcpConfig.UserMap,
		Host:      mcpConfig.Host,
		Issuer:    mcpConfig.Issuer,
		Audience:  mcpConfig.Audience,
		JWKSURL:   mcpConfig.JWKSURL,
		OAuth2: &mcp.OAuth2Config{
			ClientID:     mcpConfig.ClientID,
			ClientSecret: mcpConfig.ClientSecret,
		},
	}, dataStorage.Session())
	go ms.Start(ctx)
	defer ms.Stop(ctx)

	var wsServer *ws.Server
	if runtimeCfg.WebSocket != nil && runtimeCfg.WebSocket.Enabled {
		wsOpts := ws.Options{
			Config:          runtimeCfg.WebSocket,
			Delegation:      runtimeCfg.Delegation,
			Bus:             manager.Bus(),
			Canceller:       manager.Agents(),
			Approver:        wiring.NewUIAwareApprover(manager.Agents(), manager.UIApproval()),
			Agents:          manager.Agents(),
			Turns:           dataStorage.Session(),
			DelegationTasks: manager.DelegationTasks(),
			// agent 工作区浏览（配置 websocket.agent_files 才生效）
			AgentFiles: manager,
			AgentHub:   remoteHub,
			Logger:     slog.Default(),
			// 人工浏览器接管后关闭本机 runner 页面
			DelegationObserver: runnerObserver,
			LoginVerifier:      &edp.LoginVerifier{},
		}
		wsServer = ws.New(wsOpts)
	}

	if wsServer != nil {
		resumer, regErr := wiring.RegisterWebDelegation(
			manager.Delegation(), wsServer, runtimeCfg.TwinRunner, runner, slog.Default())
		if regErr != nil {
			slog.Error("register web delegation executor failed", "error", regErr)
			return
		}
		manager.SetDelegationResumer(resumer)
	}

	if err = manager.InitializeChannels(ctx, wiring.ChannelConfigFromCore(runtimeCfg.Channels)); err != nil {
		slog.Error("init channel failed", "error", err)
		return
	}
	if adminServer != nil && hotRestartDigest != nil {
		adminServer.SetHotApplier(wiring.NewRuntimeHotApplier(
			loaded.RunningRevision,
			hotRestartDigest,
			hotConfigDigest,
			loaded.AdminService,
			wsServer,
			manager.Channels(),
			ms,
		))
	}

	if isDev {
		go devLog(ctx, manager.Bus())
	}
	if err = manager.Start(ctx); err != nil {
		slog.Error("manager.Start failed", "error", err)
		return
	}
	slog.Info("manager.Start ok")

	// 启动 WebSocket 服务，供 Web 前端收发消息
	if wsServer != nil {
		if err = wsServer.Start(ctx); err != nil {
			slog.Error("start websocket server failed", "error", err)
			return
		}
		// ws 前端能作答结构化提问；其余渠道的提问由 Manager 自动落空
		manager.MarkInteractive(wsServer.Channel())
		// ws 已就绪，把「服务端向浏览器提问」的能力交给界面工具
		manager.UIBridge().SetTransport(wsServer.ToolsUITransport())
		// 按需截图：浏览器上传的截图按 fileID 取回宿主机路径，再当附件发给用户
		manager.UIBridge().SetFileResolver(wsServer.ResolveOwnedFile)
		defer func() {
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			_ = wsServer.Stop(shutdownCtx)
		}()
	}

	// ws 与界面传输层就绪后再放行恢复扫描：数字分身恢复可复用 runner 页面并回发结果。
	close(recoveryGate)

	// 5. 监听系统中断信号（Ctrl+C 或 SIGTERM），实现优雅退出
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	for {
		sig := <-sigChan
		if sig != syscall.SIGHUP {
			break
		}
		if cfg.RuntimeConfigSource != config.RuntimeConfigSourceFile {
			slog.Info("SIGHUP ignored in database runtime mode")
			continue
		}
		if err := wiring.ReloadWxComDigitalTwinSwitches(cfgPath, manager.Channels()); err != nil {
			slog.Error("reload wxcom digital twin switches failed", "error", err)
			continue
		}
		slog.Info("wxcom digital twin switches reloaded")
	}
	fmt.Println("\n正在安全关闭 Go 服务与 app-server 进程...")
}

func getConfigPath() (string, error) {
	// 1. 获取当前正在执行的可执行文件的绝对路径
	exePath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("failed to get executable path: %w", err)
	}
	// 2. 解析出可执行文件所在的目录
	exeDir := filepath.Dir(exePath)
	// 3. 拼接配置文件路径
	configPath := filepath.Join(exeDir, "buibui.json")
	return configPath, nil
}

func initLog(cfg *config.LogConfig) {
	if cfg == nil {
		cfg = &config.LogConfig{
			Level:      "info",
			MaxBackups: 7,
			MaxSize:    100,
			Compress:   false,
		}
	}
	logLevel := slog.LevelDebug
	switch cfg.Level {
	case "info":
		logLevel = slog.LevelInfo
	case "warn":
		logLevel = slog.LevelWarn
	case "error":
		logLevel = slog.LevelError
	}
	opts := &slog.HandlerOptions{
		Level: logLevel,
	}
	if cfg.File != "" {
		// 配置 rotatefile：按天轮转，保留 30 天
		w, _ := rotatefile.NewConfig(cfg.File, func(c *rotatefile.Config) {
			c.MaxSize = uint64(cfg.MaxSize) * rotatefile.OneMByte
			c.RotateTime = rotatefile.EveryDay
			c.BackupNum = uint(cfg.MaxBackups)
			c.Compress = cfg.Compress
		}).Create()

		logger := slog.New(slog.NewJSONHandler(w, opts))
		slog.SetDefault(logger)
	} else {
		// 设置为默认 Logger
		logger := slog.New(slog.NewTextHandler(os.Stdout, opts))
		slog.SetDefault(logger)
	}
}

func devLog(ctx context.Context, msgBus *common.MessageBus) {
	echan, err := msgBus.SubEvent()
	if err != nil {
		slog.Error("msgBus.SubEvent failed", "error", err)
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		default:
			event, ok := echan.Consume(ctx)
			if ok {
				switch event.Type {
				case messages.EventUserMessageStart:
					fmt.Println("\n⌛️ 用户提问: [" + event.EventID + "]")
				case messages.EventUserMessageCompleted:
					fmt.Println("\n☑️ 提问接受: [" + event.Message.Content + "]")
				case messages.EventReasoningStart:
					fmt.Println("\n🤔思考中...[" + event.EventID + "]")
				case messages.EventReasoningDelta:
					//fmt.Print(event.Message.ReasoningContent)
				case messages.EventReasoningCompleted:
					fmt.Println("\n😊思考完成：[" + event.EventID + "] \n" + event.Message.ReasoningContent)
				case messages.EventToolStart:
					for _, tool := range event.Message.ToolCalls {
						fmt.Printf("🔧工具调用: [%s]%s\n", tool.Type, tool.Params)
					}
				case messages.EventToolCompleted:
					for _, tool := range event.Message.ToolCalls {
						fmt.Printf("🔧工具调用结束: [%s]%s => %s\n", tool.Type, tool.Params, tool.Result)
					}
				case messages.EventError:
					slog.Error("🙅 error: " + event.Message.Content)
				case messages.EventMessageStart:
					fmt.Println("\n↩️ 回复开始: [" + event.EventID + "]")
				case messages.EventMessageDelta:
					//fmt.Print(event.Message.Content)
				case messages.EventMessageCompleted:
					fmt.Println("\n✅ 完整回复: [" + event.EventID + "]\n" + event.Message.Content)
				}
			}
		}
	}
}
