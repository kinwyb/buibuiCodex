package ext

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestMetadataExtensionSupplementsAgentInfo(t *testing.T) {
	ext := NewMetadataExtension()
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	state.Input.Metadata.SetThreadID("th-1")

	event := state.BuildEvent()
	event.Type = messages.EventMessageCompleted
	event.Message = &messages.Message{Role: messages.RoleAssistant, Content: "回答"}
	ext.SupplementEvent(context.Background(), state, agent, event)

	if got := event.Metadata.GetString("agent"); got != "codex" {
		t.Fatalf("agent 元数据不符: %q", got)
	}
	if got := event.Metadata.GetString(messages.MetaDataThreadID); got != "th-1" {
		t.Fatalf("codex_thread_id 元数据不符: %q", got)
	}
	// 不应污染输入消息的元数据
	if got := state.Input.Metadata.GetString("agent"); got != "" {
		t.Fatalf("事件元数据不应污染输入: %q", got)
	}

	usage := state.BuildEvent()
	usage.Type = messages.EventTokenUsage
	usage.Usage = &messages.TokenUsage{
		Total: messages.TokenDetail{TotalTokens: 100},
		Last:  messages.TokenDetail{TotalTokens: 10},
	}
	ext.SupplementEvent(context.Background(), state, agent, usage)
	if got := usage.Metadata.GetInt(messages.MetaDataTokenTotal); got != 100 {
		t.Fatalf("codex_token_total 不符: %d", got)
	}
	if got := usage.Metadata.GetInt(messages.MetaDataTokenLast); got != 10 {
		t.Fatalf("codex_token_last 不符: %d", got)
	}
}
