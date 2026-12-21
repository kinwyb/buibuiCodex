package base

import (
	"context"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func recvStreamEvent(t *testing.T, ch <-chan *messages.Event) *messages.Event {
	t.Helper()
	select {
	case ev := <-ch:
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("等待发送事件超时")
		return nil
	}
}

func waitStreamDone(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case reqID := <-ch:
		return reqID
	case <-time.After(2 * time.Second):
		t.Fatal("等待流式结束回调超时")
		return ""
	}
}

func deltaEvent(reqID string, chunk int, content string) *messages.Event {
	return &messages.Event{
		ReqID:      reqID,
		ChunkIndex: chunk,
		Type:       messages.EventMessageDelta,
		Message:    &messages.Message{IsDetla: true, Content: content},
	}
}

func finishedEvent(reqID string, chunk int) *messages.Event {
	return &messages.Event{
		ReqID:      reqID,
		ChunkIndex: chunk,
		Type:       messages.EventFinished,
		Message:    &messages.Message{},
	}
}

func TestStreamBufferAccumulate(t *testing.T) {
	sent := make(chan *messages.Event, 8)
	done := make(chan string, 1)
	buf := NewStreamBufferWithDone(messages.StreamingModeAccumulate, func(ctx context.Context, ev *messages.Event) error {
		sent <- ev
		return nil
	}, func(reqID string) { done <- reqID })
	defer buf.Stop()

	first := deltaEvent("req-1", 1, "你")
	buf.Push(first)
	if ev := recvStreamEvent(t, sent); ev.Message.Content != "你" {
		t.Fatalf("首帧内容 = %q, 期望 %q", ev.Message.Content, "你")
	}
	if first.Message.Content != "你" {
		t.Fatalf("Push 不应修改入参事件，Content = %q", first.Message.Content)
	}

	buf.Push(deltaEvent("req-1", 2, "好"))
	if ev := recvStreamEvent(t, sent); ev.Message.Content != "你好" {
		t.Fatalf("累积内容 = %q, 期望 %q", ev.Message.Content, "你好")
	}

	// 完整消息结束本段流式输出并重置累积，后续增量重新开始
	buf.Push(&messages.Event{
		ReqID:      "req-1",
		ChunkIndex: 3,
		Type:       messages.EventMessageCompleted,
		Message:    &messages.Message{Content: "你好！"},
	})
	if ev := recvStreamEvent(t, sent); ev.Message.IsDetla || ev.Message.Content != "你好！" {
		t.Fatalf("完整消息应原样发送: %+v", ev.Message)
	}

	buf.Push(deltaEvent("req-1", 4, "再来"))
	if ev := recvStreamEvent(t, sent); ev.Message.Content != "再来" {
		t.Fatalf("完整消息后的累积未重置，内容 = %q", ev.Message.Content)
	}

	buf.Push(finishedEvent("req-1", 5))
	if got := waitStreamDone(t, done); got != "req-1" {
		t.Fatalf("doneFunc reqID = %q, 期望 %q", got, "req-1")
	}
	buf.mu.Lock()
	defer buf.mu.Unlock()
	if len(buf.buffers) != 0 {
		t.Fatalf("流结束后缓冲未清理，剩余 %d 个", len(buf.buffers))
	}
}

func TestStreamBufferDropsOlderChunks(t *testing.T) {
	sent := make(chan *messages.Event, 8)
	buf := NewStreamBuffer(messages.StreamingModeAccumulate, func(ctx context.Context, ev *messages.Event) error {
		sent <- ev
		return nil
	})
	defer buf.Stop()

	buf.Push(deltaEvent("req-2", 2, "你好"))
	if ev := recvStreamEvent(t, sent); ev.Message.Content != "你好" {
		t.Fatalf("内容 = %q, 期望 %q", ev.Message.Content, "你好")
	}

	buf.Push(deltaEvent("req-2", 1, "你"))
	buf.Push(deltaEvent("req-2", 3, "！"))
	if ev := recvStreamEvent(t, sent); ev.Message.Content != "你好！" {
		t.Fatalf("旧块不应参与累积，内容 = %q, 期望 %q", ev.Message.Content, "你好！")
	}
	buf.Push(finishedEvent("req-2", 4))
}

func TestStreamBufferKeepsStreamOnEmptyCompleted(t *testing.T) {
	sent := make(chan *messages.Event, 8)
	buf := NewStreamBuffer(messages.StreamingModeAccumulate, func(ctx context.Context, ev *messages.Event) error {
		sent <- ev
		return nil
	})
	defer buf.Stop()

	buf.Push(&messages.Event{
		ReqID:      "req-3",
		ChunkIndex: 1,
		Type:       messages.EventReasoningDelta,
		Message:    &messages.Message{IsDetla: true, ReasoningContent: "先"},
	})
	if ev := recvStreamEvent(t, sent); ev.Message.ReasoningContent != "先" {
		t.Fatalf("思考内容 = %q, 期望 %q", ev.Message.ReasoningContent, "先")
	}

	completed := &messages.Event{
		ReqID:      "req-3",
		ChunkIndex: 2,
		Type:       messages.EventReasoningCompleted,
		Message:    &messages.Message{ReasoningContent: "先看"},
	}
	buf.Push(completed)
	if ev := recvStreamEvent(t, sent); !ev.Message.IsDetla {
		t.Fatalf("无正文的完成帧应转为增量帧，避免提前结束流")
	}
	if completed.Message.IsDetla {
		t.Fatalf("Push 不应修改入参事件")
	}

	buf.Push(deltaEvent("req-3", 3, "好"))
	ev := recvStreamEvent(t, sent)
	if ev.Message.ReasoningContent != "先看" || ev.Message.Content != "好" {
		t.Fatalf("内容 = (%q, %q), 期望 (%q, %q)",
			ev.Message.ReasoningContent, ev.Message.Content, "先看", "好")
	}

	// 内容和思考都为空的完成帧直接忽略，不影响已有累积
	buf.Push(&messages.Event{
		ReqID:      "req-3",
		ChunkIndex: 4,
		Type:       messages.EventReasoningCompleted,
		Message:    &messages.Message{},
	})
	buf.Push(deltaEvent("req-3", 5, "！"))
	ev = recvStreamEvent(t, sent)
	if ev.Message.ReasoningContent != "先看" || ev.Message.Content != "好！" {
		t.Fatalf("内容 = (%q, %q), 期望 (%q, %q)",
			ev.Message.ReasoningContent, ev.Message.Content, "先看", "好！")
	}
	buf.Push(finishedEvent("req-3", 6))
}

func TestStreamBufferFinishesAfterPendingComplete(t *testing.T) {
	sent := make(chan *messages.Event, 4)
	done := make(chan string, 1)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	buf := NewStreamBufferWithDone(messages.StreamingModeDelta, func(ctx context.Context, ev *messages.Event) error {
		if ev.Message.IsDetla {
			started <- struct{}{}
			<-release
		}
		sent <- ev
		return nil
	}, func(reqID string) { done <- reqID })
	defer buf.Stop()

	buf.Push(deltaEvent("req-4", 1, "片段"))
	<-started // worker 正在发送增量帧

	buf.Push(&messages.Event{
		ReqID:      "req-4",
		ChunkIndex: 2,
		Type:       messages.EventMessageCompleted,
		Message:    &messages.Message{Content: "片段完整"},
	})
	buf.Push(finishedEvent("req-4", 3))
	close(release)

	if ev := recvStreamEvent(t, sent); ev.Message.Content != "片段" {
		t.Fatalf("增量内容 = %q, 期望 %q", ev.Message.Content, "片段")
	}
	ev := recvStreamEvent(t, sent)
	if ev.Message.IsDetla || ev.Message.Content != "片段完整" {
		t.Fatalf("EventFinished 不应覆盖未发送的完整消息: %+v", ev.Message)
	}
	if got := waitStreamDone(t, done); got != "req-4" {
		t.Fatalf("doneFunc reqID = %q, 期望 %q", got, "req-4")
	}
}
