package base

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type capturePusher struct {
	pushed []*messages.InputMessage
}

func (c *capturePusher) PushInptMessage(ctx context.Context, msg *messages.InputMessage) error {
	c.pushed = append(c.pushed, msg)
	return nil
}

func (c *capturePusher) SyncInput(ctx context.Context, event *messages.InputEvent) (*messages.InputEventResult, error) {
	return nil, nil
}

func TestPushInputMessageFillsSender(t *testing.T) {
	pusher := &capturePusher{}
	ch := NewBaseChannel("wxcom:work", "bot_1", []string{"u1"}, "main", pusher)

	msg := &messages.InputMessage{
		Sender:  &messages.Sender{SenderID: "u1", ChatID: "chat-1"},
		Content: "hello",
	}
	if err := ch.PushInputMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if len(pusher.pushed) != 1 {
		t.Fatalf("应推送 1 条消息，实际 %d", len(pusher.pushed))
	}
	got := pusher.pushed[0]
	if got.Sender.Channel != "wxcom:work" || got.Sender.AccountID != "bot_1" {
		t.Fatalf("Sender 来源信息未回填: %+v", got.Sender)
	}
	if got.AgentName != "main" {
		t.Fatalf("默认 agent 未写入: %q", got.AgentName)
	}
	if got.DelegationPolicy != nil {
		t.Fatalf("数字分身未启用时不应携带 DelegationPolicy: %+v", got.DelegationPolicy)
	}
	if got.Delegation != nil {
		t.Fatalf("渠道层不应设置委派上下文 Delegation: %+v", got.Delegation)
	}
}

func TestPushInputMessageCarriesPolicyOnlyWhenEnabled(t *testing.T) {
	pusher := &capturePusher{}
	ch := NewBaseChannel("wxcom:work", "bot_1", nil, "", pusher)
	ch.SetPolicy(&messages.DigitalTwinPolicy{Enabled: true, Mode: messages.DelegationModeRead})

	msg := &messages.InputMessage{Sender: &messages.Sender{SenderID: "u1"}, Content: "hello"}
	if err := ch.PushInputMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if len(pusher.pushed) != 1 || pusher.pushed[0].DelegationPolicy == nil ||
		!pusher.pushed[0].DelegationPolicy.Enabled {
		t.Fatalf("数字分身启用时应携带 DelegationPolicy: %+v", pusher.pushed)
	}
	if pusher.pushed[0].Delegation != nil {
		t.Fatalf("渠道层不应设置委派上下文 Delegation: %+v", pusher.pushed[0].Delegation)
	}
}

func TestPushInputEventDoesNotCarryPolicy(t *testing.T) {
	pusher := &capturePusher{}
	ch := NewBaseChannel("wxcom:work", "bot_1", nil, "", pusher)
	ch.SetPolicy(&messages.DigitalTwinPolicy{Enabled: true, Mode: messages.DelegationModeRead})

	msg := &messages.InputMessage{Sender: &messages.Sender{SenderID: "u1"}, Content: "模板卡片事件: accept"}
	if err := ch.PushInputEvent(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if len(pusher.pushed) != 1 {
		t.Fatalf("应推送 1 条事件消息，实际 %d", len(pusher.pushed))
	}
	if pusher.pushed[0].DelegationPolicy != nil {
		t.Fatalf("事件类消息不应携带 DelegationPolicy: %+v", pusher.pushed[0].DelegationPolicy)
	}
	if pusher.pushed[0].Sender.Channel != "wxcom:work" || pusher.pushed[0].Sender.AccountID != "bot_1" {
		t.Fatalf("Sender 来源信息未回填: %+v", pusher.pushed[0].Sender)
	}
}

func TestPushInputMessageRejectsDisallowedSender(t *testing.T) {
	pusher := &capturePusher{}
	ch := NewBaseChannel("wxcom:work", "bot_1", []string{"u1"}, "", pusher)
	msg := &messages.InputMessage{Sender: &messages.Sender{SenderID: "u2"}, Content: "hello"}
	if err := ch.PushInputMessage(context.Background(), msg); err == nil {
		t.Fatal("白名单外用户应被拒绝")
	}
	if len(pusher.pushed) != 0 {
		t.Fatalf("被拒绝的消息不应推送: %+v", pusher.pushed)
	}
}

func TestSetDigitalTwinEnabledKeepsPolicySnapshot(t *testing.T) {
	pusher := &capturePusher{}
	ch := NewBaseChannel("wxcom:work", "bot_1", nil, "", pusher)
	ch.SetPolicy(&messages.DigitalTwinPolicy{
		Enabled:        true,
		Mode:           messages.DelegationModeAction,
		AllowedSenders: []string{"u1"},
	})

	push := func(content string) *messages.InputMessage {
		msg := &messages.InputMessage{Sender: &messages.Sender{SenderID: "u1"}, Content: content}
		if err := ch.PushInputMessage(context.Background(), msg); err != nil {
			t.Fatal(err)
		}
		return msg
	}
	first := push("first")
	ch.SetDigitalTwinEnabled(false)
	second := push("second")
	ch.SetDigitalTwinEnabled(true)
	third := push("third")

	if first.DelegationPolicy == nil || !first.DelegationPolicy.Enabled ||
		first.DelegationPolicy.Mode != messages.DelegationModeAction {
		t.Fatalf("首次消息应保留原策略快照: %+v", first.DelegationPolicy)
	}
	if second.DelegationPolicy != nil {
		t.Fatalf("关闭后不应携带策略: %+v", second.DelegationPolicy)
	}
	if third.DelegationPolicy == nil || !third.DelegationPolicy.Enabled ||
		third.DelegationPolicy.Mode != messages.DelegationModeAction ||
		len(third.DelegationPolicy.AllowedSenders) != 1 {
		t.Fatalf("重新开启后应恢复完整策略: %+v", third.DelegationPolicy)
	}
}
