package ext

import (
	"context"
	"log/slog"
	"sync"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

var _ agents.Extension = (*EventSupplementExtension)(nil)

// EventSupplementExtension 事件补充扩展：非交互渠道无法作答结构化提问，
// 收到 user_input 事件时自动以空答案落掉，避免 turn 挂死。
type EventSupplementExtension struct {
	agents.BaseExtension

	mu          sync.RWMutex
	interactive map[string]bool
}

// SupplementOption 是 EventSupplementExtension 的构造选项。
type SupplementOption func(*EventSupplementExtension)

// WithInteractiveChannels 标记具备结构化提问作答能力的渠道。
func WithInteractiveChannels(channels ...string) SupplementOption {
	return func(e *EventSupplementExtension) {
		for _, ch := range channels {
			e.MarkInteractive(ch)
		}
	}
}

// NewEventSupplementExtension 创建事件补充扩展。
func NewEventSupplementExtension(opts ...SupplementOption) *EventSupplementExtension {
	e := &EventSupplementExtension{interactive: make(map[string]bool)}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// MarkInteractive 标记渠道具备结构化提问的作答能力（如 ws 前端）。
func (e *EventSupplementExtension) MarkInteractive(channel string) {
	if e == nil || channel == "" {
		return
	}
	e.mu.Lock()
	if e.interactive == nil {
		e.interactive = make(map[string]bool)
	}
	e.interactive[channel] = true
	e.mu.Unlock()
}

func (e *EventSupplementExtension) isInteractive(channel string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.interactive[channel]
}

// SupplementEvent 在事件发布前补充处理。
func (e *EventSupplementExtension) SupplementEvent(ctx context.Context, state *common.AgentMessage, agent common.IAgent, event *messages.Event) {
	if e == nil || state == nil || event == nil {
		return
	}
	e.autoAnswerUserInput(state, agent, event)
}

// autoAnswerUserInput 非交互渠道无法作答结构化提问，直接以空答案落掉避免 turn 挂死。
func (e *EventSupplementExtension) autoAnswerUserInput(state *common.AgentMessage, agent common.IAgent, event *messages.Event) {
	if event.Type != messages.EventUserInput || event.Message == nil ||
		event.Message.UserInput == nil || agent == nil {
		return
	}
	channel := ""
	if event.Sender != nil {
		channel = event.Sender.Channel
	}
	if e.isInteractive(channel) {
		return
	}
	if err := agent.AnswerUserInput(event.Message.UserInput.ID, nil); err != nil {
		slog.Error("auto skip user input failed",
			"sessionID", state.SessionID, "requestID", event.Message.UserInput.ID, "error", err)
	}
}
