package base

import (
	"context"
	"log/slog"
	"sync"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// StreamSender 实际发送回调
type StreamSender func(ctx context.Context, msg *messages.Event) error

// StreamDoneFunc 单个 ReqID 的流式发送结束后回调（用于清理该 ReqID 的流式状态）
type StreamDoneFunc func(reqID string)

// StreamBuffer 流式消息缓冲投递（只处理流式消息）
// 每个 ReqID 独立 buffer + worker，多路并发互不干扰。
// Push 非阻塞（只写缓存），实际 API 调用由 per-ReqID worker 异步完成。
type StreamBuffer struct {
	mu            sync.Mutex
	buffers       map[string]*replyBuffer // key = event.ReqID
	sendFunc      StreamSender
	doneFunc      StreamDoneFunc
	ctx           context.Context
	cancel        context.CancelFunc
	streamingMode messages.StreamingMode
}

// replyBuffer 单个 ReqID 的缓冲
type replyBuffer struct {
	key            string
	latest         *messages.Event // 最新事件；累积模式下复用为累积载体
	lastSent       int             // 已取走发送的最大 ChunkIndex；latest.ChunkIndex > lastSent 表示有新内容待发
	pendingFinal   bool            // 已收到 EventFinished，待发送内容清空后 worker 退出
	isAccumulateOn bool            // true: 上游下发增量，由本缓冲累积成完整内容再发送
	wake           chan struct{}   // buffered 1，仅用于唤醒 worker
}

// NewStreamBuffer 创建 StreamBuffer
func NewStreamBuffer(streamingMode messages.StreamingMode, sendFunc StreamSender) *StreamBuffer {
	return NewStreamBufferWithDone(streamingMode, sendFunc, nil)
}

func NewStreamBufferWithDone(streamingMode messages.StreamingMode, sendFunc StreamSender, doneFunc StreamDoneFunc) *StreamBuffer {
	ctx, cancel := context.WithCancel(context.Background())
	return &StreamBuffer{
		buffers:       make(map[string]*replyBuffer),
		sendFunc:      sendFunc,
		doneFunc:      doneFunc,
		ctx:           ctx,
		cancel:        cancel,
		streamingMode: streamingMode,
	}
}

// Push 非阻塞写入缓冲（仅流式消息调用）。
// 事件会被总线上的多个订阅者共享，这里不修改入参：累积结果写在事件副本上。
func (b *StreamBuffer) Push(event *messages.Event) {
	if event == nil || event.Message == nil {
		return
	}
	key := event.ReqID
	if key == "" { // 无法分组，直接发送
		b.send(event)
		return
	}

	b.mu.Lock()
	rb, ok := b.buffers[key]
	if !ok {
		// 没有进行中的流，且是完整消息：不需要开缓冲，直接发送
		if !event.Message.IsDetla {
			b.mu.Unlock()
			b.send(event)
			return
		}
		rb = &replyBuffer{
			key:            key,
			lastSent:       -1,
			isAccumulateOn: b.streamingMode == messages.StreamingModeAccumulate,
			wake:           make(chan struct{}, 1),
		}
		b.buffers[key] = rb
	}

	msg := event.Message
	switch {
	case event.Type == messages.EventFinished:
		// EventFinished 没有正文，只表示本轮结束：不覆盖还没发出的完整消息，
		// 等 worker 把当前待发内容发完再退出。
		rb.pendingFinal = true
	case event.ChunkIndex <= rb.lastSent:
		// 比已取走的更旧，丢弃
		b.mu.Unlock()
		return
	case rb.isAccumulateOn && msg.IsDetla:
		// 累积模式：直接把增量追加到上一帧的副本上，不单独另存一份累积内容。
		// 事件被总线共享，只有拷贝出来的 Message 才能改。
		if rb.latest != nil && rb.latest.Message.IsDetla {
			carrier := rb.latest.Message
			*rb.latest = *event // 事件信封（ChunkIndex/Type/Metadata 等）取最新一帧
			rb.latest.Message = carrier
			carrier.ReasoningContent += msg.ReasoningContent
			carrier.Content += msg.Content
		} else {
			// 首帧或上一帧是完整消息：从空内容开始新的累积
			cp := *event
			m := *msg
			cp.Message = &m
			rb.latest = &cp
		}
	case !msg.IsDetla && msg.Content == "":
		// 思考结束等无正文的完成帧不能结束流，按增量帧处理，等正文帧到达；
		// 内容和思考都为空则无需发送，也不影响已有累积。
		if msg.ReasoningContent != "" {
			cp := *event
			m := *msg
			m.IsDetla = true
			cp.Message = &m
			rb.latest = &cp
		}
	default:
		// 完整消息 / 增量模式透传。完整消息 IsDetla=false，下一次增量进来时自然重新累积。
		rb.latest = event
	}
	b.mu.Unlock()

	if !ok {
		go b.work(rb)
		return
	}
	// 非阻塞唤醒 worker
	select {
	case rb.wake <- struct{}{}:
	default:
	}
}

// send 直接发送（不经过缓冲）
func (b *StreamBuffer) send(event *messages.Event) {
	if err := b.sendFunc(b.ctx, event); err != nil {
		slog.Warn("streamBuffer send failed", "reqID", event.ReqID, "error", err)
	}
}

// Stop 停止所有 worker（channel 关闭时调用）
func (b *StreamBuffer) Stop() {
	b.cancel()
}

// work per-ReqID worker goroutine：有数据就发送最新一帧，结束后清理缓冲
func (b *StreamBuffer) work(rb *replyBuffer) {
	defer func() {
		b.mu.Lock()
		delete(b.buffers, rb.key)
		b.mu.Unlock()
		if b.doneFunc != nil {
			b.doneFunc(rb.key)
		}
		slog.Info("streamBuffer work end", "reqID", rb.key)
	}()

	for {
		b.mu.Lock()
		var event *messages.Event
		if rb.latest != nil && rb.latest.ChunkIndex > rb.lastSent {
			// 出队即推进 lastSent：发送期间到达的旧块在 Push 阶段就会被丢掉，不会污染累积
			rb.lastSent = rb.latest.ChunkIndex
			// 拷贝一份再发：累积模式下 Push 会继续在原事件上追加内容
			cp := *rb.latest
			m := *rb.latest.Message
			cp.Message = &m
			event = &cp
		}
		done := rb.pendingFinal && event == nil
		b.mu.Unlock()

		if done {
			return
		}
		if event == nil {
			select {
			case <-rb.wake:
			case <-b.ctx.Done():
				return
			}
			continue
		}

		// 有消息内容才发送（如无正文的完成帧只用于保持流开启）
		if event.Message.Content != "" || event.Message.ReasoningContent != "" {
			if err := b.sendFunc(b.ctx, event); err != nil {
				slog.Warn("streamBuffer send failed", "reqID", rb.key, "error", err)
			}
		}
	}
}
