package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

func TestSendFileToolDelegationSendsWebAndOrigin(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	var webEvent, originEvent *messages.Event
	if err := msgBus.SubscribeSyncHandler("ws", func(_ context.Context, _ messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error) {
		webEvent = event
		return &messages.InputMessage{Content: "✅ 文件已发送: report.csv"}, nil
	}); err != nil {
		t.Fatalf("注册 Web 文件处理器失败: %v", err)
	}
	if err := msgBus.SubscribeSyncHandler("wxcom:work", func(_ context.Context, _ messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error) {
		originEvent = event
		return &messages.InputMessage{Content: "✅ 文件已成功发送"}, nil
	}); err != nil {
		t.Fatalf("注册来源渠道文件处理器失败: %v", err)
	}
	filePath := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(filePath, []byte("id,name\n1,test\n"), 0o644); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}
	state := common.NewAgentMessage(&messages.InputMessage{
		Sender: &messages.Sender{
			Channel:   "ws",
			AccountID: "u1",
			SenderID:  "u1",
			ChatID:    "twin_viewer-a",
		},
		Delegation: &messages.DelegationContext{
			Origin: &messages.DelegationOrigin{
				Channel:   "wxcom:work",
				AccountID: "bot-1",
				ChatID:    "wx-u1",
				SenderID:  "wx-u1",
			},
		},
	})

	result, err := NewSendFileTool(msgBus, files.NewPathMapper(nil)).Execute(context.Background(), state, map[string]any{
		"file_path": filePath,
	})
	if err != nil {
		t.Fatalf("发送文件失败: %v", err)
	}
	if result != "✅ 文件已成功发送" {
		t.Fatalf("双投递结果不正确: %q", result)
	}
	if webEvent == nil || webEvent.Sender == nil || webEvent.Sender.Channel != "ws" || webEvent.Sender.ChatID != "twin_viewer-a" {
		t.Fatalf("Web 投递事件不正确: %+v", webEvent)
	}
	if originEvent == nil || originEvent.Sender == nil || originEvent.Sender.Channel != "wxcom:work" || originEvent.Sender.AccountID != "bot-1" ||
		originEvent.Sender.ChatID != "wx-u1" || originEvent.Sender.SenderID != "wx-u1" {
		t.Fatalf("来源渠道投递事件不正确: %+v", originEvent)
	}
	if len(originEvent.Message.Media) != 1 || originEvent.Message.Media[0].URL != filePath {
		t.Fatalf("来源渠道应收到同一文件: %+v", originEvent.Message.Media)
	}
}

func TestSendFileToolDelegationIgnoresWebFailure(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	if err := msgBus.SubscribeSyncHandler("ws", func(context.Context, messages.SyncEventType, *messages.Event) (*messages.InputMessage, error) {
		return nil, errors.New("web observer failed")
	}); err != nil {
		t.Fatalf("注册 Web 文件处理器失败: %v", err)
	}
	if err := msgBus.SubscribeSyncHandler("wxcom:work", func(context.Context, messages.SyncEventType, *messages.Event) (*messages.InputMessage, error) {
		return &messages.InputMessage{Content: "✅ 文件已成功发送"}, nil
	}); err != nil {
		t.Fatalf("注册来源渠道文件处理器失败: %v", err)
	}
	filePath := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(filePath, []byte("id,name\n1,test\n"), 0o644); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}
	state := common.NewAgentMessage(&messages.InputMessage{
		Sender: &messages.Sender{
			Channel: "ws",
			ChatID:  "twin_viewer-a",
		},
		Delegation: &messages.DelegationContext{
			Origin: &messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "wx-u1"},
		},
	})

	result, err := NewSendFileTool(msgBus, files.NewPathMapper(nil)).Execute(context.Background(), state, map[string]any{
		"file_path": filePath,
	})
	if err != nil {
		t.Fatalf("Web 观测失败不应影响来源渠道发送: %v", err)
	}
	if result != "✅ 文件已成功发送" {
		t.Fatalf("应以来源渠道结果为准: %q", result)
	}
}

func TestSendFileToolDelegationAttemptsBothTargets(t *testing.T) {
	msgBus := bus.NewMessageBus(4)
	defer msgBus.Close()
	webCalls := 0
	originCalls := 0
	if err := msgBus.SubscribeSyncHandler("ws", func(context.Context, messages.SyncEventType, *messages.Event) (*messages.InputMessage, error) {
		webCalls++
		return &messages.InputMessage{Content: "ok"}, nil
	}); err != nil {
		t.Fatalf("注册 Web 文件处理器失败: %v", err)
	}
	originErr := errors.New("wx upload failed")
	if err := msgBus.SubscribeSyncHandler("wxcom:work", func(context.Context, messages.SyncEventType, *messages.Event) (*messages.InputMessage, error) {
		originCalls++
		return nil, originErr
	}); err != nil {
		t.Fatalf("注册来源渠道文件处理器失败: %v", err)
	}
	filePath := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(filePath, []byte("id,name\n1,test\n"), 0o644); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}
	state := common.NewAgentMessage(&messages.InputMessage{
		Sender: &messages.Sender{
			Channel: "ws",
			ChatID:  "twin_viewer-a",
		},
		Delegation: &messages.DelegationContext{
			Origin: &messages.DelegationOrigin{Channel: "wxcom:work", ChatID: "wx-u1"},
		},
	})

	_, err := NewSendFileTool(msgBus, files.NewPathMapper(nil)).Execute(context.Background(), state, map[string]any{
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
	var got *messages.Event
	if err := msgBus.SubscribeSyncHandler("ws", func(_ context.Context, _ messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error) {
		got = event
		return &messages.InputMessage{Content: "✅ 文件已发送: report.csv"}, nil
	}); err != nil {
		t.Fatalf("注册 Web 文件处理器失败: %v", err)
	}
	filePath := filepath.Join(t.TempDir(), "report.csv")
	if err := os.WriteFile(filePath, []byte("id,name\n1,test\n"), 0o644); err != nil {
		t.Fatalf("写测试文件失败: %v", err)
	}
	state := common.NewAgentMessage(&messages.InputMessage{
		Sender: &messages.Sender{
			Channel: "ws",
			ChatID:  "chat-1",
		},
	})

	result, err := NewSendFileTool(msgBus, files.NewPathMapper(nil)).Execute(context.Background(), state, map[string]any{
		"file_path": filePath,
	})
	if err != nil {
		t.Fatalf("发送文件失败: %v", err)
	}
	if got == nil || got.Sender == nil || got.Sender.Channel != "ws" || got.Sender.ChatID != "chat-1" {
		t.Fatalf("普通 Web 会话路由发生变化: %+v", got)
	}
	if !strings.Contains(result, "report.csv") {
		t.Fatalf("普通 Web 会话应返回原处理器结果: %q", result)
	}
}
