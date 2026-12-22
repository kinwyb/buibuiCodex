package ext

import (
	"context"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

var _ agents.Extension = (*MetadataExtension)(nil)

// MetadataExtension 事件元数据扩展：把 agent 侧运行信息补进事件 Metadata。
//
// 只补充 agent 功能范围内的信息（agent 名、线程标识、token 用量）；
// 页面事件（ui_event）等前端协议语义由 UIEventExtension 统一转换，不在这里嵌入。
type MetadataExtension struct {
	agents.BaseExtension
}

// NewMetadataExtension 创建事件元数据扩展。
func NewMetadataExtension() *MetadataExtension {
	return &MetadataExtension{}
}

// SupplementEvent 补充事件元数据。
func (e *MetadataExtension) SupplementEvent(ctx context.Context, state *common.AgentMessage, agent common.IAgent, event *messages.Event) {
	if e == nil || event == nil {
		return
	}
	if event.Metadata == nil {
		event.Metadata = messages.NewMetaData()
	}
	if agent != nil {
		event.Metadata.SetValue("agent", agent.AgentID())
	}
	if state != nil && state.Input != nil {
		if threadID := state.Input.ThreadID(); threadID != "" {
			if event.Metadata.ThreadID() == "" {
				event.Metadata.SetThreadID(threadID)
			}
			event.Metadata.SetValue("codex_thread_id", threadID)
		}
	}
	if event.Type == messages.EventTokenUsage && event.Usage != nil {
		event.Metadata.SetValue("codex_token_total", event.Usage.Total.TotalTokens)
		event.Metadata.SetValue("codex_token_last", event.Usage.Last.TotalTokens)
	}
}
