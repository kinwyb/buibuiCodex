package common

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// Error 总线错误
type Error struct {
	Message string
}

func (e *Error) Error() string {
	return e.Message
}

// Errors
var (
	ErrBusClosed               = &Error{Message: "message bus is closed"}
	ChannelSyncHandlerNotExist = &Error{Message: "channel has no sync handler"}
	ErrSubClosed               = &Error{Message: "subscriber is closed"}
	SyncInputHandlerNotExist   = &Error{Message: "sync input has no handler"}
)

// MessageBus 消息总线
type MessageBus struct {
	cancel           context.CancelFunc
	inputs           *InputMessageTopic         // channel输入的消息，供agent消费
	syncInputHandler messages.InputEventHandler // 同步输入事件
	events           *EventTopic                // agent产生的事件，供channel消费
	logs             *LogMessageTopic
	syncEventHandler map[string]messages.SyncEventHandler
	mu               sync.RWMutex
	closed           bool
}

// NewMessageBus 创建消息总线
func NewMessageBus(bufferSize int) *MessageBus {
	ctx, cancel := context.WithCancel(context.Background())
	b := &MessageBus{
		inputs: NewInputMessageTopic(ctx, bufferSize),
		events: NewEventTopic(ctx, bufferSize),
		logs:   NewLogMessageTopic(ctx, bufferSize),
		closed: false,
		cancel: cancel,
	}
	return b
}

// PushInptMessage 发布输入消息
func (b *MessageBus) PushInptMessage(ctx context.Context, msg *messages.InputMessage) error {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.closed {
		return ErrBusClosed
	}

	// 设置ID和时间戳
	if msg.ID == "" {
		msg.ID = uuid.New().String()
	}
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}
	return b.inputs.Push(ctx, msg)
}

// SubInputMessage 消费入站消息
func (b *MessageBus) SubInputMessage() (InputMessageSubscriber, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.closed {
		return nil, ErrBusClosed
	}

	sub := b.inputs.Subscriber()
	return sub, nil
}

// InputMessageWaitCount 获取入站待消费消息数量
func (b *MessageBus) InputMessageWaitCount() int {
	return len(b.inputs.msg)
}

// PushEvent 发布事件
func (b *MessageBus) PushEvent(ctx context.Context, event *messages.Event) error {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.closed {
		return ErrBusClosed
	}

	// 设置默认值
	if event.EventID == "" {
		event.EventID = uuid.New().String()
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now()
	}
	return b.events.Push(ctx, event)

}

// SubEvent 订阅聊天事件
func (b *MessageBus) SubEvent() (EventSubscriber, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return nil, ErrBusClosed
	}

	sub := b.events.Subscriber()
	return sub, nil
}

// PushLog 发布日志消息
func (b *MessageBus) PushLog(ctx context.Context, logMsg *messages.LogMessage) error {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.closed {
		return ErrBusClosed
	}

	// 设置默认值
	if logMsg.ID == "" {
		logMsg.ID = uuid.New().String()
	}
	if logMsg.Timestamp.IsZero() {
		logMsg.Timestamp = time.Now()
	}
	return b.logs.Push(ctx, logMsg)
}

// SubLogMessage 订阅日志事件
func (b *MessageBus) SubLogMessage() (LogMessageSubscriber, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return nil, ErrBusClosed
	}

	sub := b.logs.Subscriber()
	return sub, nil
}

// RegisterSyncEventHandler 注册同步消息处理机制
func (b *MessageBus) RegisterSyncEventHandler(channel string, handler messages.SyncEventHandler) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrBusClosed
	}
	if b.syncEventHandler == nil {
		b.syncEventHandler = make(map[string]messages.SyncEventHandler)
	}
	b.syncEventHandler[channel] = handler
	return nil
}

// RemoveSyncEventHandler 取消订阅同步消息处理机制
func (b *MessageBus) RemoveSyncEventHandler(channel string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrBusClosed
	}
	if b.syncEventHandler == nil {
		return nil
	}
	delete(b.syncEventHandler, channel)
	return nil
}

// SyncEvent 同步消息处理,tp消息类型
func (b *MessageBus) SyncEvent(ctx context.Context, tp messages.SyncEventType, msg *messages.Event) (*messages.InputMessage, error) {
	if msg == nil || msg.Sender == nil {
		return nil, ChannelSyncHandlerNotExist
	}
	b.mu.RLock()
	handler := b.syncEventHandler[msg.Sender.Channel]
	b.mu.RUnlock()
	if handler == nil {
		return nil, ChannelSyncHandlerNotExist
	}
	return handler(ctx, tp, msg)
}

// RegisterSyncInput 注册同步输入事件处理机制
func (b *MessageBus) RegisterSyncInput(handler messages.InputEventHandler) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrBusClosed
	}
	b.syncInputHandler = handler
	return nil
}

// RemoveSyncInput 取消订阅同步输入处理机制
func (b *MessageBus) RemoveSyncInput() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrBusClosed
	}
	if b.syncInputHandler == nil {
		return nil
	}
	b.syncInputHandler = nil
	return nil
}

// SyncInput 同步输入处理,tp消息类型
func (b *MessageBus) SyncInput(ctx context.Context, event *messages.InputEvent) (*messages.InputEventResult, error) {
	b.mu.RLock()
	handler := b.syncInputHandler
	b.mu.RUnlock()
	if handler == nil {
		return nil, SyncInputHandlerNotExist
	}
	return handler(ctx, event)
}

// Close 关闭消息总线
func (b *MessageBus) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	b.cancel()
	return nil
}

// IsClosed 检查是否已关闭
func (b *MessageBus) IsClosed() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.closed
}
