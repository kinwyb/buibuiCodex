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

// subscription 消息订阅结构体。
//
// 队列用切片而不是 channel：fanout 投递必须是非阻塞的，队列满时按丢弃策略腾位置，
// 绝不能因为某个订阅者消费慢把整个 Topic 卡住（channel 满时发送会堵住分发协程）。
type subscription[T any] struct {
	subID     string
	limit     int
	droppable func(*T) bool
	closeCall func(string)
	closeOnce sync.Once

	mu      sync.Mutex
	pending []*T
	closed  bool
	dropped int64

	signal chan struct{}
}

// push 非阻塞投递一条消息：队列满时优先丢弃可丢的（如流式增量帧），
// 没有可丢的就丢最旧的一条——宁可丢历史，也不让总线停摆。
func (o *subscription[T]) push(msg *T) {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	if len(o.pending) >= o.limit && !o.dropOneLocked(msg) {
		o.mu.Unlock()
		return
	}
	o.pending = append(o.pending, msg)
	o.mu.Unlock()
	select {
	case o.signal <- struct{}{}:
	default:
	}
}

// dropOneLocked 队列满时腾一个位置；返回 false 表示连新消息一起丢掉（新消息本身可丢）。
func (o *subscription[T]) dropOneLocked(incoming *T) bool {
	if o.droppable != nil && o.droppable(incoming) {
		atomic.AddInt64(&o.dropped, 1)
		return false
	}
	idx := -1
	if o.droppable != nil {
		for i, item := range o.pending {
			if o.droppable(item) {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		idx = 0
	}
	o.pending = append(o.pending[:idx], o.pending[idx+1:]...)
	atomic.AddInt64(&o.dropped, 1)
	return true
}

// Consume 消费一条信息,bool标记是否还有后续消息
func (o *subscription[T]) Consume(ctx context.Context) (*T, bool) {
	for {
		o.mu.Lock()
		if len(o.pending) > 0 {
			msg := o.pending[0]
			o.pending[0] = nil
			o.pending = o.pending[1:]
			o.mu.Unlock()
			return msg, true
		}
		if o.closed {
			o.mu.Unlock()
			return nil, false
		}
		o.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, false
		case <-o.signal:
		}
	}
}

func (o *subscription[T]) Close() {
	o.closeOnce.Do(func() {
		o.mu.Lock()
		o.closed = true
		o.pending = nil
		o.mu.Unlock()
		// 先从 topic 移除再唤醒等待方，避免 distribute 继续向已关闭订阅投递
		if o.closeCall != nil {
			o.closeCall(o.subID)
		}
		select {
		case o.signal <- struct{}{}:
		default:
		}
	})
}

func newSubscription[T any](bufferSize int, droppable func(*T) bool, closeCall func(string)) *subscription[T] {
	if bufferSize <= 0 {
		bufferSize = 1
	}
	return &subscription[T]{
		limit:     bufferSize,
		droppable: droppable,
		closeCall: closeCall,
		signal:    make(chan struct{}, 1),
	}
}

// TopicOption 定制 Topic 行为。
type TopicOption[T any] func(*topicOptions[T])

type topicOptions[T any] struct {
	droppable func(*T) bool
}

// WithDropPolicy 指定队列满时可以优先丢弃的消息类型（例如流式增量帧）。
// 未指定时队列满会丢最旧的一条，保证订阅者再慢也不会阻塞总线。
func WithDropPolicy[T any](droppable func(*T) bool) TopicOption[T] {
	return func(o *topicOptions[T]) {
		o.droppable = droppable
	}
}

// Topic 订阅消费队列
type Topic[T any] struct {
	ctx        context.Context
	msg        chan *T
	bufferSize int
	droppable  func(*T) bool
	subsriber  map[string]*subscription[T]
	subMu      sync.RWMutex
	mu         sync.Mutex
	closed     bool
}

// NewTopic 订阅消费通道，一发送多消费
func NewTopic[T any](ctx context.Context, bufferSize int, opts ...TopicOption[T]) *Topic[T] {
	var options topicOptions[T]
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}
	t := &Topic[T]{
		ctx:        ctx,
		bufferSize: bufferSize,
		droppable:  options.droppable,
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
	sub := newSubscription[T](t.bufferSize, t.droppable, t.removeSubscriber)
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
			// 转发到匹配的订阅者；push 不阻塞，慢订阅者只会丢自己的消息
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

// NewEventTopic 输出事件订阅。
// 队列满时优先丢弃流式增量帧：终态帧（completed/finished/error）丢了前端会一直转圈，
// 增量帧丢了只是少一段字符，后续 completed 帧会带来完整内容。
func NewEventTopic(ctx context.Context, bufferSize int) *EventTopic {
	return NewTopic[messages.Event](ctx, bufferSize, WithDropPolicy(
		func(event *messages.Event) bool {
			return event != nil && event.Message != nil && event.Message.IsDetla
		},
	))
}

// LogMessageTopic 日志消息订阅
type LogMessageTopic = Topic[messages.LogMessage]
type LogMessageSubscriber = ISubscriber[messages.LogMessage]

func NewLogMessageTopic(ctx context.Context, bufferSize int) *LogMessageTopic {
	return NewTopic[messages.LogMessage](ctx, bufferSize)
}
