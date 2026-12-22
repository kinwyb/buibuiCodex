package ext

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestUIEventExtensionConvertsStartedEvent(t *testing.T) {
	ctx := context.Background()
	uiExt := NewUIEventExtension()
	agent := &fakeAgent{id: "codex"}
	content := `<ui_events>{"v":1,"events":[{"ts":1,"view":"V1","event":"selection.change","payload":{"rowId":"9"}}]}</ui_events>`
	state := newTestState("req-ui", "s-1", content)

	event := state.BuildEvent()
	event.EventID = "item-1"
	event.Type = messages.EventUserMessageStart
	event.Message = &messages.Message{Role: messages.RoleUser, Content: content}
	uiExt.SupplementEvent(ctx, state, agent, event)

	if event.Type != messages.EventToolStart {
		t.Fatalf("userMessage start 应转为 tool_start，实际 %s", event.Type)
	}
	if event.Message.Role != messages.RoleTool || event.Message.Content != "" {
		t.Fatalf("UI 事件应转为工具调用，实际 %+v", event.Message)
	}
	if len(event.Message.ToolCalls) != 1 {
		t.Fatalf("应生成 1 个 ui_event 工具调用，实际 %+v", event.Message.ToolCalls)
	}
	call := event.Message.ToolCalls[0]
	if call.ID != "item-1" || call.Name != "ui_event" || call.Type != messages.ToolTypeFunction {
		t.Fatalf("工具调用不符: %+v", call)
	}
	batch, _, _ := messages.ParseUIEventContent(content)
	if call.Params != messages.UIEventToolParams(batch) {
		t.Fatalf("事件批次参数不符: %q", call.Params)
	}
	if call.Extra == nil || !call.Extra.GetBool("uiEvent") || call.Extra.GetInt("eventCount") != 1 {
		t.Fatalf("Extra 元数据不符: %+v", call.Extra)
	}
	if !event.Metadata.GetBool("ui_event") {
		t.Fatalf("事件 Metadata 应标记 ui_event: %+v", event.Metadata)
	}
}

func TestUIEventExtensionConvertsCompletedWithUserText(t *testing.T) {
	ctx := context.Background()
	uiExt := NewUIEventExtension()
	agent := &fakeAgent{id: "codex"}
	content := `<ui_events>{"v":1,"events":[{"ts":1,"view":"V1","event":"selection.change"}]}</ui_events>
请分析`
	state := newTestState("req-ui", "s-1", content)

	event := state.BuildEvent()
	event.EventID = "item-2"
	event.Type = messages.EventUserMessageCompleted
	event.Message = &messages.Message{Role: messages.RoleUser, Content: content}
	uiExt.SupplementEvent(ctx, state, agent, event)

	if event.Type != messages.EventToolCompleted {
		t.Fatalf("userMessage completed 应转为 tool_completed，实际 %s", event.Type)
	}
	if len(event.Message.ToolCalls) != 1 {
		t.Fatalf("应生成 1 个 ui_event 工具调用，实际 %+v", event.Message.ToolCalls)
	}
	if got := event.Message.ToolCalls[0].Extra.GetString("userText"); got != "请分析" {
		t.Fatalf("userText 应保留在 Extra 中，实际 %q", got)
	}
}

func TestUIEventExtensionIgnoresNormalUserMessage(t *testing.T) {
	ctx := context.Background()
	uiExt := NewUIEventExtension()
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")

	event := state.BuildEvent()
	event.EventID = "item-3"
	event.Type = messages.EventUserMessageStart
	event.Message = &messages.Message{Role: messages.RoleUser, Content: "你好"}
	uiExt.SupplementEvent(ctx, state, agent, event)

	if event.Type != messages.EventUserMessageStart || event.Message.Role != messages.RoleUser ||
		event.Message.Content != "你好" || len(event.Message.ToolCalls) != 0 {
		t.Fatalf("普通用户消息不应被改写: %+v", event.Message)
	}
	if event.Metadata != nil && event.Metadata.GetBool("ui_event") {
		t.Fatal("普通用户消息不应打 ui_event 标记")
	}
}
