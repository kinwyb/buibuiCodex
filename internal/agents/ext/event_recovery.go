package ext

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

var _ agents.Extension = (*EventRecoveryExtension)(nil)

// TurnEventReader 由支持回读 app-server turn 历史的 agent 实现（如 codex.Agent），
// 用于在事件丢失后补全真实的 completed 事件。
type TurnEventReader interface {
	ReadTurnEvents(ctx context.Context, threadID, turnID string) ([]*messages.Event, error)
}

// EventRecoveryExtension 事件恢复扩展：补齐 started 之后丢失的 completed 事件。
//
// 轮次结束时，对仍未收敛的 item：
//  1. 优先回读 app-server 上该 turn 的真实 items，用真实的 completed 事件补发；
//  2. 回读不可用或 app-server 中缺少该 item 时，用本轮累计的增量文本兜底补发。
//
// 补发的事件通过 state.EventHandler 进入 Manager 的统一事件链路（补充、落库、发布）。
type EventRecoveryExtension struct {
	agents.BaseExtension

	itemMu sync.Mutex
	open   map[string]*openItem // sessionID + "\x00" + eventID -> 未收敛 item
	meta   map[string]*turnMeta // sessionID -> 本轮的 thread / codex turn 标识

	now func() time.Time
}

type openItem struct {
	start *messages.Event
	text  strings.Builder
}

type turnMeta struct {
	threadID string
	turnID   string
}

// RecoveryEventOption 是 EventRecoveryExtension 的构造选项。
type RecoveryEventOption func(*EventRecoveryExtension)

// WithRecoveryEventClock 注入时钟（测试用）。
func WithRecoveryEventClock(now func() time.Time) RecoveryEventOption {
	return func(e *EventRecoveryExtension) {
		if now != nil {
			e.now = now
		}
	}
}

// NewEventRecoveryExtension 创建事件恢复扩展。
func NewEventRecoveryExtension(opts ...RecoveryEventOption) *EventRecoveryExtension {
	e := &EventRecoveryExtension{
		open: make(map[string]*openItem),
		meta: make(map[string]*turnMeta),
		now:  time.Now,
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// SupplementEvent 跟踪尚未收敛的 item 与 codex 定位信息。
func (e *EventRecoveryExtension) SupplementEvent(ctx context.Context, state *common.AgentMessage, agent common.IAgent, event *messages.Event) {
	if e == nil || state == nil || event == nil {
		return
	}
	e.recordTurnMeta(state, event)
	e.trackLifecycle(state, event)
}

func (e *EventRecoveryExtension) recordTurnMeta(state *common.AgentMessage, event *messages.Event) {
	threadID := ""
	turnID := ""
	if event.Metadata != nil {
		threadID = event.Metadata.ThreadID()
		turnID = event.Metadata.GetString(messages.MetaDataTurnID)
	}
	if threadID == "" && state.Input != nil {
		threadID = state.Input.ThreadID()
	}
	if threadID == "" && turnID == "" {
		return
	}
	e.itemMu.Lock()
	if e.meta == nil {
		e.meta = make(map[string]*turnMeta)
	}
	meta := e.meta[state.SessionID]
	if meta == nil {
		meta = &turnMeta{}
		e.meta[state.SessionID] = meta
	}
	if threadID != "" {
		meta.threadID = threadID
	}
	if turnID != "" {
		meta.turnID = turnID
	}
	e.itemMu.Unlock()
}

func itemKey(sessionID, eventID string) string {
	return sessionID + "\x00" + eventID
}

func (e *EventRecoveryExtension) trackLifecycle(state *common.AgentMessage, event *messages.Event) {
	if event.EventID == "" {
		return
	}
	key := itemKey(state.SessionID, event.EventID)
	switch event.Type {
	case messages.EventReasoningStart, messages.EventMessageStart,
		messages.EventToolStart, messages.EventUserMessageStart:
		e.itemMu.Lock()
		if e.open == nil {
			e.open = make(map[string]*openItem)
		}
		e.open[key] = &openItem{start: snapshotEvent(event)}
		e.itemMu.Unlock()
	case messages.EventMessageDelta:
		if event.Message != nil {
			e.appendText(key, event.Message.Content)
		}
	case messages.EventReasoningDelta:
		if event.Message != nil {
			e.appendText(key, event.Message.ReasoningContent)
		}
	case messages.EventReasoningCompleted, messages.EventMessageCompleted,
		messages.EventToolCompleted, messages.EventUserMessageCompleted:
		e.itemMu.Lock()
		delete(e.open, key)
		e.itemMu.Unlock()
	}
}

func (e *EventRecoveryExtension) appendText(key, text string) {
	if text == "" {
		return
	}
	e.itemMu.Lock()
	if item := e.open[key]; item != nil {
		item.text.WriteString(text)
	}
	e.itemMu.Unlock()
}

// AfterPrompt 轮次结束时恢复仍未收敛的 item。
func (e *EventRecoveryExtension) AfterPrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent, err error) {
	if e == nil || state == nil || state.EventHandler == nil {
		return
	}
	open, meta := e.takeOpen(state.SessionID)
	if len(open) == 0 {
		return
	}

	// 1. 回读 app-server，用真实的 completed 事件补发
	if reader, ok := agent.(TurnEventReader); ok && meta != nil && meta.threadID != "" && meta.turnID != "" {
		readCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		events, readErr := reader.ReadTurnEvents(readCtx, meta.threadID, meta.turnID)
		cancel()
		if readErr != nil {
			slog.Warn("回读 turn 事件失败，使用本地增量兜底",
				"sessionID", state.SessionID, "turnID", meta.turnID, "error", readErr)
		} else {
			byID := make(map[string]*messages.Event, len(events))
			for _, ev := range events {
				if isCompletedEvent(ev) && ev.EventID != "" {
					byID[ev.EventID] = ev
				}
			}
			for id := range open {
				if ev := byID[id]; ev != nil {
					state.EventHandler(ev)
					delete(open, id)
				}
			}
		}
	}

	// 2. 剩余的用本轮累计增量兜底补发
	ids := make([]string, 0, len(open))
	for id := range open {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		state.EventHandler(completedEvent(open[id]))
	}
}

func isCompletedEvent(event *messages.Event) bool {
	if event == nil {
		return false
	}
	switch event.Type {
	case messages.EventReasoningCompleted, messages.EventMessageCompleted,
		messages.EventToolCompleted, messages.EventUserMessageCompleted:
		return true
	}
	return false
}

// takeOpen 取出并清空某会话未收敛的 item 与定位信息。
func (e *EventRecoveryExtension) takeOpen(sessionID string) (map[string]*openItem, *turnMeta) {
	e.itemMu.Lock()
	defer e.itemMu.Unlock()
	prefix := sessionID + "\x00"
	open := make(map[string]*openItem)
	for key, item := range e.open {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		delete(e.open, key)
		open[strings.TrimPrefix(key, prefix)] = item
	}
	meta := e.meta[sessionID]
	delete(e.meta, sessionID)
	return open, meta
}

// completedEvent 由 start 事件与累计增量构造对应的 completed 事件。
func completedEvent(item *openItem) *messages.Event {
	start := item.start
	event := snapshotEvent(start)
	if start.Message != nil && item.text.Len() > 0 {
		switch start.Type {
		case messages.EventReasoningStart:
			event.Message.ReasoningContent = item.text.String()
		case messages.EventMessageStart:
			event.Message.Content = item.text.String()
		}
	}
	if event.Message != nil {
		event.Message.IsDetla = false
	}
	switch start.Type {
	case messages.EventReasoningStart:
		event.Type = messages.EventReasoningCompleted
	case messages.EventMessageStart:
		event.Type = messages.EventMessageCompleted
	case messages.EventToolStart:
		event.Type = messages.EventToolCompleted
	case messages.EventUserMessageStart:
		event.Type = messages.EventUserMessageCompleted
	}
	// 与旧 db.TurnEvent 语义对齐：补发的事件同样携带 completed 对应的上游原始事件元数据。
	if event.Metadata != nil && event.Metadata.GetString(messages.MetaDataRawEventMethod) != "" {
		event.Metadata.SetValue(messages.MetaDataRawEventMethod, "item/completed")
		if raw := completedRawData(start, event); raw != "" {
			event.Metadata.SetValue(messages.MetaDataRawData, raw)
		}
	}
	event.ChunkIndex = 0
	event.Timestamp = time.Now()
	return event
}

// completedRawData 把 started 的原始 codex 载荷改写为 completed 终态，保留旧链路落库格式。
func completedRawData(start, completed *messages.Event) string {
	if start.Metadata == nil {
		return ""
	}
	raw := start.Metadata.GetString(messages.MetaDataRawData)
	if raw == "" {
		return ""
	}
	var payload map[string]any
	if json.Unmarshal([]byte(raw), &payload) != nil {
		return ""
	}
	item, ok := payload["item"].(map[string]any)
	if !ok {
		return ""
	}
	if status, _ := item["status"].(string); status == "inProgress" {
		item["status"] = "completed"
	}
	if _, exists := item["completedAtMs"]; !exists {
		item["completedAtMs"] = time.Now().UnixMilli()
	}
	switch itemType, _ := item["type"].(string); itemType {
	case "agentMessage":
		if completed.Message != nil {
			item["text"] = completed.Message.Content
		}
	case "reasoning":
		if completed.Message != nil && completed.Message.ReasoningContent != "" {
			item["summary"] = []string{completed.Message.ReasoningContent}
		}
	case "commandExecution":
		if completed.Message != nil && len(completed.Message.ToolCalls) > 0 {
			item["aggregatedOutput"] = completed.Message.ToolCalls[0].Result
		}
	}
	payload["item"] = item
	out, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return string(out)
}

func snapshotEvent(event *messages.Event) *messages.Event {
	ev := *event
	if event.Message != nil {
		msg := *event.Message
		ev.Message = &msg
	}
	if event.Metadata != nil {
		ev.Metadata = event.Metadata.Clone()
	}
	return &ev
}
