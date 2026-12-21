package channel

import (
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/channel/config"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestThreadBindingService(t *testing.T) {
	service := NewThreadBindingService()

	if err := service.Bind("tui:chat1", "telegram"); err != nil {
		t.Fatalf("Bind failed: %v", err)
	}
	if service.BindingCount() != 1 {
		t.Fatalf("BindingCount = %d, 期望 1", service.BindingCount())
	}

	binding, ok := service.GetBinding("tui:chat1")
	if !ok || binding.TargetChan != "telegram" {
		t.Fatalf("GetBinding = %+v, ok=%v", binding, ok)
	}
	if got := service.GetChannelForSession("tui:chat1"); got != "telegram" {
		t.Fatalf("GetChannelForSession = %q", got)
	}

	if err := service.Bind("tui:chat2", "slack", WithAgent("work-agent"), WithPriority(10)); err != nil {
		t.Fatalf("Bind with options failed: %v", err)
	}
	binding2, _ := service.GetBinding("tui:chat2")
	if binding2.AgentName != "work-agent" || binding2.Priority != 10 {
		t.Fatalf("options 未生效: %+v", binding2)
	}
	if got := service.GetAgentForSession("tui:chat2"); got != "work-agent" {
		t.Fatalf("GetAgentForSession = %q", got)
	}

	if err := service.Unbind("tui:chat1"); err != nil {
		t.Fatalf("Unbind failed: %v", err)
	}
	if service.BindingCount() != 1 {
		t.Fatalf("BindingCount = %d, 期望 1", service.BindingCount())
	}
	if err := service.Unbind("nonexistent"); err == nil {
		t.Fatal("解绑不存在的绑定应返回错误")
	}

	// 绑定命中时按绑定路由，否则回落来源通道
	bound := &messages.Event{Sender: &messages.Sender{Channel: "tui", ChatID: "chat2"}}
	if got := service.ResolveChannel(bound); got != "slack" {
		t.Fatalf("ResolveChannel = %q, 期望 slack", got)
	}
	if got := service.ResolveAgent(bound); got != "work-agent" {
		t.Fatalf("ResolveAgent = %q, 期望 work-agent", got)
	}
	unbound := &messages.Event{Sender: &messages.Sender{Channel: "tui", ChatID: "chat3"}}
	if got := service.ResolveChannel(unbound); got != "tui" {
		t.Fatalf("ResolveChannel = %q, 期望 tui", got)
	}
	if got := service.ResolveAgent(unbound); got != "" {
		t.Fatalf("ResolveAgent = %q, 期望空", got)
	}
	if got := service.ResolveChannel(&messages.Event{}); got != "" {
		t.Fatalf("缺少 Sender 时应返回空，实际 %q", got)
	}

	if len(service.ListBindings()) != 1 {
		t.Fatalf("ListBindings = %d, 期望 1", len(service.ListBindings()))
	}
	service.Clear()
	if service.BindingCount() != 0 {
		t.Fatal("Clear 后应无绑定")
	}
}

func TestManagerReplacesThreadBindings(t *testing.T) {
	msgBus := common.NewMessageBus(4)
	defer msgBus.Close()
	manager := NewManager(msgBus)

	manager.ReplaceThreadBindings([]config.ThreadBindingConfig{{
		SessionKey:    "wxcom:chat",
		TargetChannel: "wxcom:work",
		TargetAgent:   "review",
		Priority:      7,
	}})

	binding, ok := manager.GetBindingService().GetBinding("wxcom:chat")
	if !ok {
		t.Fatal("binding not found after replace")
	}
	if binding.TargetChan != "wxcom:work" || binding.AgentName != "review" || binding.Priority != 7 {
		t.Fatalf("binding = %#v", binding)
	}

	manager.ReplaceThreadBindings(nil)
	if _, ok := manager.GetBindingService().GetBinding("wxcom:chat"); ok {
		t.Fatal("stale binding remains after replace")
	}

	if err := manager.BindSession("wxcom:chat2", "wxcom:work"); err != nil {
		t.Fatal(err)
	}
	if manager.GetBindingService().BindingCount() != 1 {
		t.Fatal("BindSession 未生效")
	}
	if err := manager.UnbindSession("wxcom:chat2"); err != nil {
		t.Fatal(err)
	}
	if manager.GetBindingService().BindingCount() != 0 {
		t.Fatal("UnbindSession 未生效")
	}
}
