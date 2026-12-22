package core

import (
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/channel"
	channelconfig "github.com/kinwyb/buibuiCodex/internal/channel/config"
	_ "github.com/kinwyb/buibuiCodex/internal/channel/wxcom"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

func TestNewManager(t *testing.T) {
	//// 1. 定义 Handler 选项，将日志级别设置为 LevelDebug
	//opts := &slog.HandlerOptions{
	//	Level: slog.LevelDebug, // 开启 Debug 级别（会输出 Debug, Info, Warn, Error）
	//}
	//// 2. 使用选项创建 Handler（可选 slog.NewTextHandler 或 slog.NewJSONHandler）
	//handler := slog.NewTextHandler(os.Stdout, opts)
	//// 3. 构建并设置为默认 Logger
	//logger := slog.New(handler)
	//slog.SetDefault(logger)

	ctx := t.Context()
	cfg, err := config.Load("/Users/wangyingbin/Developer/go/src/bgAgent/buibuiCodex/buibui.json")
	if err != nil {
		slog.Error("load config failed: ", "error", err)
		return
	}
	msgBus := common.NewMessageBus(100)

	channelManager := channel.NewManager(msgBus)
	err = channelManager.InitializeFromConfig(ctx, testChannelConfig(cfg.Channels))
	if err != nil {
		slog.Error("init channel failed", "error", err)
		return
	}
	err = channelManager.StartAll(ctx)
	if err != nil {
		slog.Error("start channel failed", "error", err)
		return
	}
	defer channelManager.StopAll()
	sqlite, err := db.NewSQLiteStorage(filepath.Join(cfg.Workspace, "buibui.db"))
	if err != nil {
		t.Fatal(err)
	}
	dataStorage := db.NewData(sqlite)
	manager := NewManager(msgBus, dataStorage)
	defer manager.Stop()
	err = manager.InitFromConfig(ctx, &cfg.ManagerConfig)
	if err != nil {
		slog.Error("register agents failed ", "error", err)
		return
	}
	go func() {
		echan, err := msgBus.SubEvent()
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
					case messages.EventMessageStart:
						fmt.Println("\n↩️ 回复开始: [" + event.EventID + "]")
					case messages.EventMessageDelta:
						//fmt.Print(event.Message.Content)
					case messages.EventMessageCompleted:
						fmt.Println("\n✅ 完整回复: [" + event.EventID + "]\n" + event.Message.Content)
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
					}
				}
			}
		}
	}()
	err = manager.Start(ctx)
	if err != nil {
		slog.Error("manager.Start failed", "error", err)
		return
	}
	slog.Info("manager.Start ok")
	//input := &messages.InputMessage{
	//	ID:        uuid.NewV4().String(),
	//	Channel:   "wxcom",
	//	AccountID: "007928",
	//	SenderID:  "000001",
	//	ChatID:    "Gourp1",
	//	Content:   "获取当前用户的ID，使用get_user_id工具,并介绍你的身份",
	//	Timestamp: time.Now(),
	//}
	//err = msgBus.PushInptMessage(ctx, input)
	//if err != nil {
	//	slog.Error("msgBus.PublishInput failed", "error", err)
	//	return
	//}
	// 5. 监听系统中断信号（Ctrl+C 或 SIGTERM），实现优雅退出
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan

	fmt.Println("\n正在安全关闭 Go 服务与 app-server 进程...")
}

func testChannelConfig(cfg *config.ChannelsConfig) *channel.ChannelsConfig {
	if cfg == nil {
		return nil
	}
	out := &channel.ChannelsConfig{
		ThreadBindings: make([]channelconfig.ThreadBindingConfig, 0, len(cfg.ThreadBindings)),
	}
	for _, b := range cfg.ThreadBindings {
		out.ThreadBindings = append(out.ThreadBindings, channelconfig.ThreadBindingConfig{
			SessionKey:    b.SessionKey,
			TargetChannel: b.TargetChannel,
			TargetAgent:   b.TargetAgent,
			Priority:      b.Priority,
		})
	}
	if cfg.WxCom != nil {
		accounts := make(map[string]channelconfig.WxComAccountConfig, len(cfg.WxCom.Accounts))
		for id, acc := range cfg.WxCom.Accounts {
			var twin *channelconfig.DigitalTwinConfig
			if acc.DigitalTwin != nil {
				twin = &channelconfig.DigitalTwinConfig{
					Enabled:         acc.DigitalTwin.Enabled,
					Mode:            acc.DigitalTwin.Mode,
					PrivateChatOnly: acc.DigitalTwin.PrivateChatOnly,
					AllowedSenders:  acc.DigitalTwin.AllowedSenders,
					UserMap:         acc.DigitalTwin.UserMap,
				}
			}
			accounts[id] = channelconfig.WxComAccountConfig{
				Enabled:           acc.Enabled,
				BotID:             acc.BotID,
				Secret:            acc.Secret,
				WSURL:             acc.WSURL,
				HeartbeatInterval: acc.HeartbeatInterval,
				ReconnectInterval: acc.ReconnectInterval,
				MaxReconnect:      acc.MaxReconnect,
				RequestTimeout:    acc.RequestTimeout,
				AllowedIDs:        acc.AllowedIDs,
				DefaultAgent:      acc.DefaultAgent,
				DigitalTwin:       twin,
			}
		}
		out.WxCom = &channelconfig.WxComChannelConfig{Enabled: cfg.WxCom.Enabled, Accounts: accounts}
	}
	return out
}
