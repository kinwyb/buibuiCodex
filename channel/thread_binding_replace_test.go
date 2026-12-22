package channel

import (
	"testing"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/common"
)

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
}
