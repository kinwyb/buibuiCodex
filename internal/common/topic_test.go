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
