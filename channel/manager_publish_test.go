package channel

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestManagerPublishInboundRoutesToRegisteredChannel(t *testing.T) {
	msgBus := common.NewMessageBus(8)
	defer msgBus.Close()
	sub, err := msgBus.SubInputMessage()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	manager := NewManager(msgBus)
	base := NewChannelBase("wxcom:bot", "bot", BaseChannelConfig{Enabled: true}, msgBus, "")
	if err := manager.Register(base); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if err := manager.PublishInbound(ctx, &messages.InputMessage{
		Sender: &messages.Sender{
			Channel:  "wxcom:bot",
			SenderID: "user-1",
			ChatID:   "user-1",
			ChatType: messages.ChatTypeDirect,
		},
		Content: "定时任务",
	}); err != nil {
		t.Fatal(err)
	}
	msg, ok := sub.Consume(ctx)
	if !ok || msg == nil {
		t.Fatal("消息没有进入注册渠道")
	}
	if msg.Content != "定时任务" || msg.Sender.Channel != "wxcom:bot" || msg.Sender.AccountID != "bot" {
		t.Fatalf("routed message = %#v", msg)
	}

	// 非注册渠道（如 ws）沿用原路径直接投递消息总线。
	if err := manager.PublishInbound(ctx, &messages.InputMessage{
		Sender: &messages.Sender{
			Channel:  "ws",
			SenderID: "user-1",
			ChatID:   "ws_user-1",
			ChatType: messages.ChatTypeDirect,
		},
		Content: "web",
	}); err != nil {
		t.Fatal(err)
	}
	msg, ok = sub.Consume(ctx)
	if !ok || msg == nil || msg.Content != "web" {
		t.Fatalf("fallback message = %#v", msg)
	}
}
