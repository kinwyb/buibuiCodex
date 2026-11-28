package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/pathmap"
	"github.com/kinwyb/buibuiCodex/core/types"
)

func TestSendFileToolDelegationSendsWebAndOrigin(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	var webEvent, originEvent *types.Event
	if err := msgBus.SubscribeSyncHandler("ws", func(_ context.Context, _ types.SyncMessageType, event *types.Event) (*types.InputMessage, error) {
		webEvent = event
		return &types.InputMessage{Content: "✅ 文件已发送: report.csv"}, nil
	}); err != nil {
		t.Fatalf("注册 Web 文件处理器失败: %v", err)
	}
	if err := msgBus.SubscribeSyncHandler("wxcom:work", func(_ context.Context, _ types.SyncMessageType, event *types.Event) (*types.InputMessage, error) {
		originEvent = event
		return &types.InputMessage{Content: "✅ 文件已成功发送"}, nil
	}); err != nil {
		t.Fatalf("注册来源渠道文件处理器失败: %v", err)
	}
	filePath := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(filePath, []byte("id,name\n1,test\n"), 0o644); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}
	state := types.NewState(&types.InputMessage{
		Channel:   "ws",
		AccountID: "u1",
		SenderID:  "u1",
		ChatID:    "twin_viewer-a",
		Delegation: &types.DelegationContext{
			Origin: types.DelegationOrigin{
				Channel:   "wxcom:work",
				AccountID: "bot-1",
				ChatID:    "wx-u1",
				SenderID:  "wx-u1",
			},
		},
	})

	result, err := NewSendFileTool(msgBus, pathmap.New(nil)).Execute(context.Background(), state, map[string]any{
		"file_path": filePath,
	})
	if err != nil {
		t.Fatalf("发送文件失败: %v", err)
	}
	if result == nil || result.Content != "✅ 文件已成功发送" {
		t.Fatalf("双投递结果不正确: %+v", result)
	}
	if webEvent == nil || webEvent.Channel != "ws" || webEvent.ChatID != "twin_viewer-a" {
		t.Fatalf("Web 投递事件不正确: %+v", webEvent)
	}
	if originEvent == nil || originEvent.Channel != "wxcom:work" || originEvent.AccountID != "bot-1" ||
		originEvent.ChatID != "wx-u1" || originEvent.SenderID != "wx-u1" {
		t.Fatalf("来源渠道投递事件不正确: %+v", originEvent)
	}
	if len(originEvent.Message.Media) != 1 || originEvent.Message.Media[0].URL != filePath {
		t.Fatalf("来源渠道应收到同一文件: %+v", originEvent.Message.Media)
	}
}

func TestSendFileToolDelegationIgnoresWebFailure(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	if err := msgBus.SubscribeSyncHandler("ws", func(context.Context, types.SyncMessageType, *types.Event) (*types.InputMessage, error) {
		return nil, errors.New("web observer failed")
	}); err != nil {
		t.Fatalf("注册 Web 文件处理器失败: %v", err)
	}
	if err := msgBus.SubscribeSyncHandler("wxcom:work", func(context.Context, types.SyncMessageType, *types.Event) (*types.InputMessage, error) {
		return &types.InputMessage{Content: "✅ 文件已成功发送"}, nil
	}); err != nil {
		t.Fatalf("注册来源渠道文件处理器失败: %v", err)
	}
	filePath := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(filePath, []byte("id,name\n1,test\n"), 0o644); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}
	state := types.NewState(&types.InputMessage{
		Channel: "ws",
		ChatID:  "twin_viewer-a",
		Delegation: &types.DelegationContext{
			Origin: types.DelegationOrigin{Channel: "wxcom:work", ChatID: "wx-u1"},
		},
	})

	result, err := NewSendFileTool(msgBus, pathmap.New(nil)).Execute(context.Background(), state, map[string]any{
		"file_path": filePath,
	})
	if err != nil {
		t.Fatalf("Web 观测失败不应影响来源渠道发送: %v", err)
	}
	if result == nil || result.Content != "✅ 文件已成功发送" {
		t.Fatalf("应以来源渠道结果为准: %+v", result)
	}
}

func TestSendFileToolDelegationAttemptsBothTargets(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	webCalls := 0
	originCalls := 0
	if err := msgBus.SubscribeSyncHandler("ws", func(context.Context, types.SyncMessageType, *types.Event) (*types.InputMessage, error) {
		webCalls++
		return &types.InputMessage{Content: "ok"}, nil
	}); err != nil {
		t.Fatalf("注册 Web 文件处理器失败: %v", err)
	}
	originErr := errors.New("wx upload failed")
	if err := msgBus.SubscribeSyncHandler("wxcom:work", func(context.Context, types.SyncMessageType, *types.Event) (*types.InputMessage, error) {
		originCalls++
		return nil, originErr
	}); err != nil {
		t.Fatalf("注册来源渠道文件处理器失败: %v", err)
	}
	filePath := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(filePath, []byte("id,name\n1,test\n"), 0o644); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}
	state := types.NewState(&types.InputMessage{
		Channel: "ws",
		ChatID:  "twin_viewer-a",
		Delegation: &types.DelegationContext{
			Origin: types.DelegationOrigin{Channel: "wxcom:work", ChatID: "wx-u1"},
		},
	})

	_, err := NewSendFileTool(msgBus, pathmap.New(nil)).Execute(context.Background(), state, map[string]any{
		"file_path": filePath,
	})
	if !errors.Is(err, originErr) {
		t.Fatalf("应返回来源渠道发送错误，实际 %v", err)
	}
	if webCalls != 1 || originCalls != 1 {
		t.Fatalf("两个目标都应尝试发送，实际 web=%d origin=%d", webCalls, originCalls)
	}
}

func TestSendFileToolOrdinaryChatKeepsWebRoute(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	var got *types.Event
	if err := msgBus.SubscribeSyncHandler("ws", func(_ context.Context, _ types.SyncMessageType, event *types.Event) (*types.InputMessage, error) {
		got = event
		return &types.InputMessage{Content: "✅ 文件已发送: report.csv"}, nil
	}); err != nil {
		t.Fatalf("注册 Web 文件处理器失败: %v", err)
	}
	filePath := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(filePath, []byte("id,name\n1,test\n"), 0o644); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}
	state := types.NewState(&types.InputMessage{
		Channel: "ws",
		ChatID:  "chat-1",
	})

	result, err := NewSendFileTool(msgBus, pathmap.New(nil)).Execute(context.Background(), state, map[string]any{
		"file_path": filePath,
	})
	if err != nil {
		t.Fatalf("发送文件失败: %v", err)
	}
	if got == nil || got.Channel != "ws" || got.ChatID != "chat-1" {
		t.Fatalf("普通 Web 会话路由发生变化: %+v", got)
	}
	if result == nil || !strings.Contains(result.Content, "report.csv") {
		t.Fatalf("普通 Web 会话应返回原处理器结果: %+v", result)
	}
}
