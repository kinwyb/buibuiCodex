package core

import (
	"context"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type filterSequenceHandler struct {
	filtered   chan string
	dispatched chan *common.AgentMessage
}

func (h *filterSequenceHandler) messageHandler(_ context.Context, state *common.AgentMessage) {
	h.dispatched <- state
}
func (h *filterSequenceHandler) busyNotification(context.Context, *messages.InputMessage, bool) {}
func (h *filterSequenceHandler) agentSteer(context.Context, *common.AgentMessage)               {}
func (h *filterSequenceHandler) agentUIEventSteer(context.Context, *common.AgentMessage) bool {
	return false
}
func (h *filterSequenceHandler) log(context.Context, string, string, string) {}

func (h *filterSequenceHandler) filterInbound(_ context.Context, msg *messages.InputMessage) bool {
	if msg.Content != "delegated" {
		return false
	}
	h.filtered <- msg.Content
	return true
}

func TestSessionSequenceInboundFilterConsumesBeforeDispatch(t *testing.T) {
	ctx := t.Context()
	msgBus := common.NewMessageBus(8)
	defer msgBus.Close()

	sub, err := msgBus.SubInputMessage()
	if err != nil {
		t.Fatal(err)
	}
	seq := newSessionSequence(ctx, sub)
	handler := &filterSequenceHandler{
		filtered:   make(chan string, 1),
		dispatched: make(chan *common.AgentMessage, 1),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = seq.Start(handler)
	}()

	if err := msgBus.PushInptMessage(ctx, &messages.InputMessage{
		ID:      "req-delegated",
		Content: "delegated",
		Sender:  &messages.Sender{Session: "s-1", Channel: "wxcom:work", ChatID: "c1"},
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-handler.filtered:
	case <-time.After(time.Second):
		t.Fatal("过滤消息未进入前置过滤器")
	}

	if err := msgBus.PushInptMessage(ctx, &messages.InputMessage{
		ID:      "req-normal",
		Content: "normal",
		Sender:  &messages.Sender{Session: "s-1", Channel: "wxcom:work", ChatID: "c1"},
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case state := <-handler.dispatched:
		if state.Input.ID != "req-normal" {
			t.Fatalf("应继续调度未消费消息，实际 %q", state.Input.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("未消费消息应进入常规调度")
	}

	seq.cancel()
	<-done
	seq.wg.Wait()
}
