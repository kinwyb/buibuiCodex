package bus

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type subscriber[T any] interface {
	ignore(msg *T) bool
	push(msg *T)
	Close()
}

// subscription 消息订阅结构体
type subscription[T any] struct {
	subID    string
	Channel  chan *T
	channels []string // 过滤的 channels，空切片表示订阅所有
	fanout   *fanoutMessage[T]
	closed   atomic.Bool
	mu       sync.Mutex
}

func (o *subscription[T]) push(msg *T) {
	o.Channel <- msg
}

// Consume 消费一条信息,bool标记是否还有后续消息
func (o *subscription[T]) Consume(ctx context.Context) (*T, bool) {
	if o.closed.Load() {
		return nil, false
	}
	select {
	case <-ctx.Done():
		return nil, false
	case msg, ok := <-o.Channel:
		return msg, ok && msg != nil
	}
}

func (o *subscription[T]) Close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed.Load() {
		return
	}
	o.closed.Store(true)
	o.fanout.Unsubscriber(o.subID)
	close(o.Channel)
}

func newSubscription[T any](bufferSize int, fanout *fanoutMessage[T]) *subscription[T] {
	s := &subscription[T]{
		Channel: make(chan *T, bufferSize),
		fanout:  fanout,
	}
	return s
}

// InboundSubscription 输入消息订阅
type InboundSubscription struct {
	*subscription[messages.InputMessage]
}

func (o *InboundSubscription) ignore(msg *messages.InputMessage) bool {
	if len(o.subscription.channels) == 0 {
		return false
	}
	if msg.Sender == nil {
		return true
	}
	return !slices.Contains(o.subscription.channels, msg.Sender.Channel)
}

func newInboundSubscription(bufferSize int, fanout *fanoutMessage[messages.InputMessage]) *InboundSubscription {
	s := newSubscription[messages.InputMessage](bufferSize, fanout)
	o := &InboundSubscription{
		subscription: s,
	}
	o.subID = fanout.Subscriber(o)
	return o
}

// EventSubscription 事件订阅
type EventSubscription struct {
	*subscription[messages.Event]
}

func (e *EventSubscription) ignore(msg *messages.Event) bool {
	if len(e.subscription.channels) == 0 {
		return false
	}
	if msg.Sender == nil {
		return true
	}
	return !slices.Contains(e.subscription.channels, msg.Sender.Channel)
}

func newEventSubscription(bufferSize int, fanout *fanoutMessage[messages.Event]) *EventSubscription {
	s := newSubscription[messages.Event](bufferSize, fanout)
	o := &EventSubscription{
		subscription: s,
	}
	o.subID = fanout.Subscriber(o)
	return o
}

// LogSubscription 日志订阅
type LogSubscription struct {
	*subscription[Log]
}

func (o *LogSubscription) ignore(msg *Log) bool {
	return false
}

func newLogSubscription(bufferSize int, fanout *fanoutMessage[Log]) *LogSubscription {
	s := newSubscription[Log](bufferSize, fanout)
	o := &LogSubscription{
		subscription: s,
	}
	o.subID = fanout.Subscriber(o)
	return o
}
