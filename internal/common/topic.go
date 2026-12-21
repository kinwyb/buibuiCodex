package common

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"uuid"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type ISubscriber[T any] interface {
	Consume(ctx context.Context) (*T, bool)
	Close()
}

// subscription 消息订阅结构体
type subscription[T any] struct {
	subID     string
	Channel   chan *T
	closed    atomic.Bool
	mu        sync.Mutex
	closeCall func(string)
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
	// 先从 topic 移除再关闭 channel，避免 distribute 仍向已关闭的 channel 发送
	if o.closeCall != nil {
		o.closeCall(o.subID)
	}
	close(o.Channel)
}

func newSubscription[T any](bufferSize int, closeCall func(string)) *subscription[T] {
	s := &subscription[T]{
		Channel:   make(chan *T, bufferSize),
		closeCall: closeCall,
	}
	return s
}

// Topic 订阅消费队列
type Topic[T any] struct {
	ctx        context.Context
	msg        chan *T
	bufferSize int
	subsriber  map[string]*subscription[T]
	subMu      sync.RWMutex
	mu         sync.Mutex
	closed     bool
}

// NewTopic 订阅消费通道，一发送多消费
func NewTopic[T any](ctx context.Context, bufferSize int) *Topic[T] {
	t := &Topic[T]{
		ctx:        ctx,
		bufferSize: bufferSize,
		msg:        make(chan *T, bufferSize),
		subsriber:  make(map[string]*subscription[T]),
		subMu:      sync.RWMutex{},
	}
	go t.distribute()
	return t
}

func (t *Topic[T]) Push(ctx context.Context, msg *T) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return errors.New("topic closed")
	}
	t.subMu.RLock()
	subLen := len(t.subsriber)
	defer t.subMu.RUnlock()
	if subLen == 0 { //没有消费者数据直接丢弃
		slog.Warn("not subscribing to topic drop message")
		return nil
	}
	select {
	case <-t.ctx.Done():
		return t.ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	case t.msg <- msg:
		return nil
	}
}

func (t *Topic[T]) Subscriber() ISubscriber[T] {
	t.subMu.Lock()
	defer t.subMu.Unlock()
	subID := uuid.New().String()
	sub := newSubscription[T](t.bufferSize, t.removeSubscriber)
	sub.subID = subID
	t.subsriber[subID] = sub
	return sub
}

func (t *Topic[T]) removeSubscriber(subID string) {
	t.subMu.Lock()
	defer t.subMu.Unlock()
	delete(t.subsriber, subID)
}

func (t *Topic[T]) Close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	// 先快照再释放 subMu：sub.Close 内部会回调 removeSubscriber 重新加锁
	t.subMu.Lock()
	subs := make([]*subscription[T], 0, len(t.subsriber))
	for _, sub := range t.subsriber {
		subs = append(subs, sub)
	}
	t.subMu.Unlock()
	t.mu.Unlock()

	for _, sub := range subs {
		sub.Close()
	}
	close(t.msg)
}

func (t *Topic[T]) distribute() {
	defer func() {
		if err := recover(); err != nil {
			slog.Error("fanout messages recovered", err)
			go t.distribute()
		}
	}()
	for {
		select {
		case msg, ok := <-t.msg:
			if !ok {
				return
			}
			t.subMu.RLock()
			subCount := len(t.subsriber)
			t.subMu.RUnlock()

			if subCount == 0 {
				continue
			}
			// 转发到匹配的订阅者
			t.subMu.RLock()
			for _, sub := range t.subsriber {
				subMsg := *msg //拷贝一份避免消费通道内修改原始数据
				sub.push(&subMsg)
			}
			t.subMu.RUnlock()
		case <-t.ctx.Done():
			t.Close()
			slog.Info("fanout messages stopped")
			return
		}
	}
}

type InputMessageTopic = Topic[messages.InputMessage]
type InputMessageSubscriber = ISubscriber[messages.InputMessage]

// NewInputMessageTopic 输入消息订阅
func NewInputMessageTopic(ctx context.Context, bufferSize int) *InputMessageTopic {
	return NewTopic[messages.InputMessage](ctx, bufferSize)
}

type EventTopic = Topic[messages.Event]
type EventSubscriber = ISubscriber[messages.Event]

// NewEventTopic 输出事件订阅
func NewEventTopic(ctx context.Context, bufferSize int) *EventTopic {
	return NewTopic[messages.Event](ctx, bufferSize)
}

// LogMessageTopic 日志消息订阅
type LogMessageTopic = Topic[messages.LogMessage]
type LogMessageSubscriber = ISubscriber[messages.LogMessage]

func NewLogMessageTopic(ctx context.Context, bufferSize int) *LogMessageTopic {
	return NewTopic[messages.LogMessage](ctx, bufferSize)
}
