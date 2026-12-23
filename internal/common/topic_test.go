package common

import (
	"context"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestTopicCloseWithSubscriberDoesNotDeadlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tp := NewTopic[messages.Event](ctx, 4)
	sub := tp.Subscriber()

	done := make(chan struct{})
	go func() {
		tp.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("存在订阅者时 Topic.Close 死锁")
	}

	if _, ok := sub.Consume(ctx); ok {
		t.Fatal("Topic 关闭后订阅不应再返回消息")
	}
}

func TestTopicPushAfterSubscriberClose(t *testing.T) {
	ctx := context.Background()
	tp := NewTopic[messages.Event](ctx, 4)
	sub := tp.Subscriber()
	sub.Close()

	// 订阅已移除：推送被丢弃且不会向已关闭 channel 发送
	if err := tp.Push(ctx, &messages.Event{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := sub.Consume(ctx); ok {
		t.Fatal("已关闭订阅不应再消费到消息")
	}
	tp.Close()
}

func TestTopicPushAfterCloseReturnsError(t *testing.T) {
	ctx := context.Background()
	tp := NewTopic[messages.Event](ctx, 4)
	tp.Close()
	if err := tp.Push(ctx, &messages.Event{}); err == nil {
		t.Fatal("Topic 关闭后 Push 应返回错误")
	}
}

func TestTopicPushNotBlockedBySlowSubscriber(t *testing.T) {
	ctx := context.Background()
	tp := NewTopic[messages.Event](ctx, 2)
	defer tp.Close()
	tp.Subscriber() // 永远不消费
	tp.Subscriber()

	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			if err := tp.Push(ctx, &messages.Event{}); err != nil {
				t.Error(err)
				break
			}
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("慢订阅者阻塞了总线")
	}
}

func TestSubscriptionDropsDeltaBeforeTerminal(t *testing.T) {
	sub := newSubscription[messages.Event](2, func(event *messages.Event) bool {
		return event.Message != nil && event.Message.IsDetla
	}, nil)

	for i := 0; i < 5; i++ {
		sub.push(&messages.Event{Message: &messages.Message{IsDetla: true}})
	}
	sub.push(&messages.Event{Type: messages.EventFinished, Message: &messages.Message{}})

	ctx := context.Background()
	last := &messages.Event{}
	for i := 0; i < 2; i++ {
		evt, ok := sub.Consume(ctx)
		if !ok {
			t.Fatalf("第 %d 条消费失败", i)
		}
		last = evt
	}
	if last.Type != messages.EventFinished {
		t.Fatalf("终态帧应保留，实际最后一条是 %+v", last)
	}
	sub.Close()
	if sub.dropped == 0 {
		t.Fatal("队列满时应记录丢弃数")
	}
}

func TestSubscriptionCloseWakesConsumer(t *testing.T) {
	sub := newSubscription[messages.Event](2, nil, nil)
	done := make(chan struct{})
	go func() {
		sub.Consume(context.Background())
		close(done)
	}()
	time.Sleep(10 * time.Millisecond)
	sub.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close 应唤醒阻塞的 Consume")
	}
}
