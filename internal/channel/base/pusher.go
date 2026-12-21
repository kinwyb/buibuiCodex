package base

import (
	"context"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type InputMessagePusher interface {
	// PushInptMessage 输入消息
	PushInptMessage(ctx context.Context, msg *messages.InputMessage) error
	// SyncInput 输入同步事件
	SyncInput(ctx context.Context, event *messages.InputEvent) (*messages.InputEventResult, error)
}

type CommonConfig struct {
	Pusher InputMessagePusher
}

type Pusher interface {
	PushInputMessage(ctx context.Context, msg *messages.InputMessage) error
}

type TextSender interface {
	SendText(ctx context.Context, chatID string, content string) error
}
