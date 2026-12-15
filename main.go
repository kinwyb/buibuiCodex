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
	"github.com/kinwyb/buibuiCodex/channel"
	_ "github.com/kinwyb/buibuiCodex/channel/wxcom"
	"github.com/kinwyb/buibuiCodex/core"
	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/twinrunner"
	"github.com/kinwyb/buibuiCodex/core/types"
	"github.com/kinwyb/buibuiCodex/core/ws"
	"github.com/kinwyb/buibuiCodex/mcp"
)

// uiAwareApprover 先认领界面动作审批，未命中再交给 Manager（codex 自带审批）。
type uiAwareApprover struct {
	*core.Manager
	gate *core.UIActionApprovalGate
}

func (a *uiAwareApprover) Approve(sessionID string, approvalID any, decision string) error {
	if handled, err := a.gate.Resolve(sessionID, approvalID, decision); handled {
		return err
	}
	return a.Manager.Approve(sessionID, approvalID, decision)
}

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
	loaded, err := loadRuntimeConfig(ctx, cfg, os.Getenv)
	if err != nil {
		slog.Error("load runtime config failed", "error", err)
		return
	}
	logLoadedRuntimeConfig(loaded)
	adminServer, err := startAdminServer(ctx, cfg, loaded)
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
	msgBus := bus.NewMessageBus(100)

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

	manager := core.NewManager(msgBus, dataStorage)
	defer manager.Stop()
	// 界面工具（ui_observe / ui_act）：必须在 InitFromConfig 之前注册，
	// 工具组是 agent 创建时统一挂载的。传输层要等 ws 起来后再注入。
	uiBridge := core.NewUIBridge()
	uiBridge.SetAgentTmpDir(manager.AgentTmpDir)
	uiApprovalGate := core.NewUIActionApprovalGate(msgBus)
	uiBridge.SetActionApprover(uiApprovalGate)
	core.RegisterUITools(uiBridge)
	err = manager.InitFromConfig(ctx, &runtimeCfg.ManagerConfig)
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

	// WS 与通道管理器先完成装配，外部通道最后启动；数字分身实现可通过
	// channel.Manager.SetDelegator 在 StartAll 之前注入。
	channelManager := channel.NewManager(msgBus)
	var wsServer *ws.Server
	var runnerClient *twinrunner.Client
	var idleManager *twinrunner.IdleManager
	if runtimeCfg.TwinRunner.IsEnabled() {
		runnerClient = twinrunner.NewClient(runtimeCfg.TwinRunner.BaseURL, runtimeCfg.TwinRunner.Secret, runtimeCfg.TwinRunner.RequestTimeout())
		closeTwinRunnerAll(runnerClient, "backend_restart", runtimeCfg.TwinRunner.RequestTimeout(), slog.Default())
		idleManager = twinrunner.NewIdleManager(twinrunner.IdleManagerOptions{
			Client:    runnerClient,
			IdleClose: runtimeCfg.TwinRunner.IdleClose(),
			HasActiveTask: func(userID string) bool {
				return wsServer != nil && wsServer.HasActiveDelegatedTask(userID)
			},
			Logger: slog.Default(),
		})
	}
	if runtimeCfg.WebSocket != nil && runtimeCfg.WebSocket.Enabled {
		wsOpts := ws.Options{
			Config:            runtimeCfg.WebSocket,
			Delegation:        runtimeCfg.Delegation,
			Bus:               msgBus,
			Canceller:         manager,
			Approver:          &uiAwareApprover{Manager: manager, gate: uiApprovalGate},
			Agents:            manager,
			Turns:             dataStorage.Session(),
			DelegationReplies: channelManager,
			// agent 工作区浏览（配置 websocket.agent_files 才生效）
			AgentFiles: manager,
			Logger:     slog.Default(),
		}
		if idleManager != nil {
			wsOpts.DelegationObserver = idleManager
		}
		wsServer = ws.New(wsOpts)
	}

	if runnerClient != nil {
		defer closeTwinRunnerAll(runnerClient, "shutdown", runtimeCfg.TwinRunner.RequestTimeout(), slog.Default())
	}
	if idleManager != nil {
		idleCtx, stopIdle := context.WithCancel(context.Background())
		defer stopIdle()
		go idleManager.Run(idleCtx)
	}
	delegationBus := delegation.NewBus()
	if wsServer != nil {
		if err = registerWebDelegation(delegationBus, wsServer, runtimeCfg.TwinRunner, runnerClient, twinrunner.EDPTokenProvider(), idleManager, slog.Default()); err != nil {
			slog.Error("register web delegation executor failed", "error", err)
			return
		}
	}
	channelManager.SetDelegator(delegationBus)
	channelManager.SetApprovalResolver(uiApprovalGate)
	if err = channelManager.InitializeFromConfig(ctx, runtimeCfg.Channels); err != nil {
		slog.Error("init channel failed", "error", err)
		return
	}
	defer channelManager.StopAll()
	// 定时任务只是触发来源：产生的消息重新进入来源渠道的入站链路。
	if cronManager := manager.CronManager(); cronManager != nil {
		cronManager.SetInboundRouter(channelManager)
	}
	if adminServer != nil && hotRestartDigest != nil {
		adminServer.SetHotApplier(newRuntimeHotApplier(
			loaded.RunningRevision,
			hotRestartDigest,
			hotConfigDigest,
			loaded.AdminService,
			wsServer,
			channelManager,
			ms,
		))
	}

	if isDev {
		go devLog(ctx, msgBus)
	}
	err = manager.Start(ctx)
	if err != nil {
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
		uiBridge.SetTransport(wsServer)
		defer func() {
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			_ = wsServer.Stop(shutdownCtx)
		}()
	}

	if err = channelManager.StartAll(ctx); err != nil {
		slog.Error("start channel failed", "error", err)
		return
	}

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
		if err := reloadWxComDigitalTwinSwitches(cfgPath, channelManager); err != nil {
			slog.Error("reload wxcom digital twin switches failed", "error", err)
			continue
		}
		slog.Info("wxcom digital twin switches reloaded")
	}
	fmt.Println("\n正在安全关闭 Go 服务与 app-server 进程...")
}

func reloadWxComDigitalTwinSwitches(cfgPath string, manager *channel.Manager) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if cfg.Channels == nil || cfg.Channels.WxCom == nil {
		return nil
	}
	for accountID, accountCfg := range cfg.Channels.WxCom.Accounts {
		channelName := channel.WxComChannel
		if accountID != "" {
			channelName += ":" + accountID
		}
		if _, ok := manager.Get(channelName); !ok {
			// 启动时未注册的账号无法在运行中补建，只能更新已存在账号。
			continue
		}
		if err := manager.SetDigitalTwinEnabled(channelName, accountCfg.DigitalTwinEnabled()); err != nil {
			return fmt.Errorf("update %s digital twin switch: %w", channelName, err)
		}
	}
	return nil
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

func devLog(ctx context.Context, msgBus *bus.MessageBus) {
	echan, err := msgBus.SubscribeEvent()
	if err != nil {
		slog.Error("msgBus.SubscribeEvent failed", "error", err)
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
				case types.EventUserMessageStart:
					fmt.Println("\n⌛️ 用户提问: [" + event.EventID + "]")
				case types.EventUserMessageCompleted:
					fmt.Println("\n☑️ 提问接受: [" + event.Message.Content + "]")
				case types.EventReasoningStart:
					fmt.Println("\n🤔思考中...[" + event.EventID + "]")
				case types.EventReasoningDelta:
					//fmt.Print(event.Message.ReasoningContent)
				case types.EventReasoningCompleted:
					fmt.Println("\n😊思考完成：[" + event.EventID + "] \n" + event.Message.ReasoningContent)
				case types.EventToolStart:
					for _, tool := range event.Message.ToolCalls {
						fmt.Printf("🔧工具调用: [%s]%s\n", tool.Type, tool.Params)
					}
				case types.EventToolCompleted:
					for _, tool := range event.Message.ToolCalls {
						fmt.Printf("🔧工具调用结束: [%s]%s => %s\n", tool.Type, tool.Params, tool.Result)
					}
				case types.EventError:
					slog.Error("🙅 error: " + event.Message.Content)
				case types.EventMessageStart:
					fmt.Println("\n↩️ 回复开始: [" + event.EventID + "]")
				case types.EventMessageDelta:
					//fmt.Print(event.Message.Content)
				case types.EventMessageCompleted:
					fmt.Println("\n✅ 完整回复: [" + event.EventID + "]\n" + event.Message.Content)
				}
			}
		}
	}
}
