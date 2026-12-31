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

// StreamReplySender 支持按原消息以流式消息原地更新同一条回复气泡的通道（如企业微信智能机器人）。
// 同一个 reqID + streamID 的首次发送（finish=false）与终态（finish=true）是同一条消息。
type StreamReplySender interface {
	SendStream(ctx context.Context, reqID, streamID, content string, finish bool) error
}

// DigitalTwinSwitch 支持运行时启停数字分身的通道。
type DigitalTwinSwitch interface {
	SetDigitalTwinEnabled(enabled bool)
}

// DigitalTwinPolicySwitch 支持运行时替换完整数字分身策略的通道。
type DigitalTwinPolicySwitch interface {
	SetPolicy(policy *messages.DigitalTwinPolicy)
}
