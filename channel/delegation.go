package channel

import (
	"context"

	"github.com/kinwyb/buibuiCodex/core/types"
)

// Delegator 是消息渠道向 Web 数字分身提交任务的窄接口。
//
// 具体实现由 WebSocket 服务提供；通道层不依赖连接、Hub 或协议细节。
type Delegator interface {
	Delegate(ctx context.Context, req types.DelegationRequest) (*types.DelegationResult, error)
	CancelLatest(ctx context.Context, executor types.ExecutorType, origin types.DelegationOrigin) (bool, error)
}

// TextSender 向通道主动发送一段最终文本。
type TextSender interface {
	SendText(ctx context.Context, chatID string, content string) error
}

// DigitalTwinSwitch 支持运行时启停数字分身的通道。
type DigitalTwinSwitch interface {
	SetDigitalTwinEnabled(enabled bool)
}
