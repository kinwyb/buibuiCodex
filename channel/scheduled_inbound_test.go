package channel

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestScheduledInboundStopContentIsNotTreatedAsStopCommand(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	sub, err := msgBus.SubInputMessage()
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	canceller := &recordingCanceller{}
	source := &textSenderChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot-1", BaseChannelConfig{Enabled: true}, msgBus, ""),
	}
	source.ConfigureDigitalTwin(nil, canceller, source, DigitalTwinPolicy{})

	if err := source.PublishInbound(context.Background(), &messages.InputMessage{
		Sender: &messages.Sender{
			SenderID: "wx-u1",
			ChatID:   "wx-u1",
			ChatType: messages.ChatTypeDirect,
		},
		Content:  "停止",
		Metadata: taskMeta("task-1"),
	}); err != nil {
		t.Fatalf("发布定时任务消息失败: %v", err)
	}
	if len(canceller.sessions) != 0 {
		t.Fatalf("定时任务内容不应取消普通会话: %v", canceller.sessions)
	}
	if source.gotText != "" {
		t.Fatalf("定时任务内容不应回复停止提示: %q", source.gotText)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	msg, ok := sub.Consume(ctx)
	if !ok || msg == nil || msg.Content != "停止" {
		t.Fatalf("定时任务消息应继续进入普通流程: %#v", msg)
	}
}

func TestManagerPublishInboundRepliesWhenSenderNotAllowed(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	manager := NewManager(msgBus)
	source := &textSenderChannel{
		BaseChannel: NewChannelBase("wxcom:work", "bot-1", BaseChannelConfig{
			Enabled:    true,
			AllowedIDs: []string{"wx-u1"},
		}, msgBus, ""),
	}
	if err := manager.Register(source); err != nil {
		t.Fatal(err)
	}

	err := manager.PublishInbound(context.Background(), &messages.InputMessage{
		Sender: &messages.Sender{
			Channel:  "wxcom:work",
			SenderID: "wx-stranger",
			ChatID:   "wx-stranger",
			ChatType: messages.ChatTypeDirect,
		},
		Content:  "定时任务",
		Metadata: taskMeta("task-1"),
	})
	if !errors.Is(err, ErrSenderNotAllowed) {
		t.Fatalf("err = %v, want ErrSenderNotAllowed", err)
	}
	if source.gotChatID != "wx-stranger" || source.gotText != SenderNotAllowedText {
		t.Fatalf("白名单拒绝提示 = %q/%q", source.gotChatID, source.gotText)
	}
}

func taskMeta(taskID string) *messages.MetaData {
	meta := messages.NewMetaData()
	meta.SetTaskID(taskID)
	return meta
}
