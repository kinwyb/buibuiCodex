package ext

import (
	"context"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

var _ agents.Extension = (*UIEventExtension)(nil)

// UIEventExtension 页面事件扩展：把 userMessage 里携带的 <ui_events> 批次
// 转换成前端可渲染的 ui_event 工具调用事件。
//
// 页面事件属于前端协议语义，解析放在扩展层统一处理，具体 agent（codex）不感知；
// 输出形态与旧 cdm / ws replay 保持同构：ToolCalls[0].Name 为 ui_event，
// Params 是事件批次 JSON，Extra 携带 eventCount 与可选 userText，
// 事件 Metadata 打上 ui_event 标记。
type UIEventExtension struct {
	agents.BaseExtension
}

// NewUIEventExtension 创建页面事件扩展。
func NewUIEventExtension() *UIEventExtension {
	return &UIEventExtension{}
}

// SupplementEvent 把携带页面事件批次的 userMessage 事件改写成工具调用事件。
func (e *UIEventExtension) SupplementEvent(_ context.Context, _ *common.AgentMessage, _ common.IAgent, event *messages.Event) {
	if event == nil || event.Message == nil {
		return
	}
	switch event.Type {
	case messages.EventUserMessageStart:
		convertUIEventMessage(event, messages.EventToolStart)
	case messages.EventUserMessageCompleted:
		convertUIEventMessage(event, messages.EventToolCompleted)
	}
}

func convertUIEventMessage(event *messages.Event, target messages.EventType) {
	batch, userText, ok := messages.ParseUIEventContent(event.Message.Content)
	if !ok {
		return
	}
	extra := messages.NewMetaData()
	extra.SetValue("uiEvent", true)
	extra.SetValue("eventCount", len(batch.Events))
	if userText != "" {
		extra.SetValue("userText", userText)
	}
	event.Type = target
	event.Message.Role = messages.RoleTool
	event.Message.Content = ""
	event.Message.ToolCalls = []messages.ToolCall{{
		ID:     event.EventID,
		Type:   messages.ToolTypeFunction,
		Name:   "ui_event",
		Params: messages.UIEventToolParams(batch),
		Extra:  extra,
	}}
	if event.Metadata == nil {
		event.Metadata = messages.NewMetaData()
	}
	event.Metadata.SetValue("ui_event", true)
}
