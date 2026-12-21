package base

import (
	"context"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type TypeName string

// IChannel 通道接口
type IChannel interface {
	// Name 返回通道实例的唯一名称（多账号场景形如 "wxcom:<account>"）
	Name() string

	// TypeName 返回通道类型标识
	TypeName() TypeName

	// AccountID 返回账号ID（多账号场景）
	AccountID() string

	// Start 启动通道
	Start(ctx context.Context) error

	// Stop 停止通道
	Stop() error

	// IsRunning 是否运行中
	IsRunning() bool

	// IsAllowed 检查发送者是否允许
	IsAllowed(senderID string) bool

	// SendMessage 发送消息
	SendMessage(ctx context.Context, event *messages.Event) error

	// HandleEvent 处理聊天事件 (start, tool, complete, error, interrupt 等)
	HandleEvent(ctx context.Context, event *messages.Event) error

	// HandleRequest 处理同步消息请求,tp消息类型
	// 返回响应消息，nil 表示不处理该请求类型
	HandleRequest(ctx context.Context, tp messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error)
}
