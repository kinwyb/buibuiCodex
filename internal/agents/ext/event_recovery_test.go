package ext

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// readerAgent 模拟支持回读 app-server turn 的 agent。
type readerAgent struct {
	*fakeAgent
	events []*messages.Event
	err    error
}

func (a *readerAgent) ReadTurnEvents(context.Context, string, string) ([]*messages.Event, error) {
	return a.events, a.err
}

func completedMessageEvent(state *common.AgentMessage, eventID, content string) *messages.Event {
	ev := state.BuildEvent()
	ev.Type = messages.EventMessageCompleted
	ev.EventID = eventID
	ev.Message = &messages.Message{Role: messages.RoleAssistant, Content: content}
	return ev
}

func TestEventRecoveryCompletesFromAppServer(t *testing.T) {
	ctx := context.Background()
	ext := NewEventRecoveryExtension()
	state := newTestState("req-1", "s-1", "你好")
	state.Input.Metadata.SetThreadID("th-1")
	var emitted []*messages.Event
	state.EventHandler = func(event *messages.Event) { emitted = append(emitted, event) }

	// 带 codex 定位信息的 start 事件，让扩展知道回读哪个 turn
	start := state.BuildEvent()
	start.Type = messages.EventMessageStart
	start.EventID = "item-1"
	start.Message = &messages.Message{Role: messages.RoleAssistant}
	start.Metadata.SetValue(messages.MetaDataThreadID, "th-1")
	start.Metadata.SetValue(messages.MetaDataTurnID, "turn-codex-1")
	ext.SupplementEvent(ctx, state, &fakeAgent{id: "codex"}, start)

	agent := &readerAgent{
		fakeAgent: &fakeAgent{id: "codex"},
		events:    []*messages.Event{completedMessageEvent(state, "item-1", "app-server 完整回答")},
	}
	ext.AfterPrompt(ctx, state, agent, errors.New("turn interrupted"))

	if len(emitted) != 1 {
		t.Fatalf("应补发一个 completed 事件，实际 %d", len(emitted))
	}
	ev := emitted[0]
	if ev.Type != messages.EventMessageCompleted || ev.EventID != "item-1" ||
		ev.Message.Content != "app-server 完整回答" {
		t.Fatalf("应使用 app-server 回读的完成事件: %+v", ev)
	}
}

func TestEventRecoveryFallsBackToDeltas(t *testing.T) {
	ctx := context.Background()
	ext := NewEventRecoveryExtension()
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	var emitted []*messages.Event
	state.EventHandler = func(event *messages.Event) { emitted = append(emitted, event) }

	start := state.BuildEvent()
	start.Type = messages.EventMessageStart
	start.EventID = "item-1"
	start.Message = &messages.Message{Role: messages.RoleAssistant}
	ext.SupplementEvent(ctx, state, agent, start)
	for _, content := range []string{"你", "好"} {
		delta := state.BuildEvent()
		delta.Type = messages.EventMessageDelta
		delta.EventID = "item-1"
		delta.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: content}
		ext.SupplementEvent(ctx, state, agent, delta)
	}

	// 轮次中断，started 没有等来 completed
	ext.AfterPrompt(ctx, state, agent, errors.New("turn interrupted"))

	if len(emitted) != 1 {
		t.Fatalf("应补发一个 completed 事件，实际 %d", len(emitted))
	}
	ev := emitted[0]
	if ev.Type != messages.EventMessageCompleted || ev.EventID != "item-1" ||
		ev.Message == nil || ev.Message.Content != "你好" || ev.Message.IsDetla {
		t.Fatalf("补发的完成事件不符: %+v", ev)
	}
	// 已补发过，再次收尾不应重复下发
	ext.AfterPrompt(ctx, state, agent, nil)
	if len(emitted) != 1 {
		t.Fatalf("不应重复补发: %d", len(emitted))
	}
}

func TestEventRecoveryCompletesToolAndReasoningItems(t *testing.T) {
	ctx := context.Background()
	ext := NewEventRecoveryExtension()
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "")
	var emitted []*messages.Event
	state.EventHandler = func(event *messages.Event) { emitted = append(emitted, event) }

	toolStart := state.BuildEvent()
	toolStart.Type = messages.EventToolStart
	toolStart.EventID = "call-1"
	toolStart.Message = &messages.Message{
		Role:      messages.RoleTool,
		ToolCalls: []messages.ToolCall{{ID: "call-1", Type: messages.ToolTypeCommand, Name: "command", Params: "ls"}},
	}
	ext.SupplementEvent(ctx, state, agent, toolStart)

	reasonStart := state.BuildEvent()
	reasonStart.Type = messages.EventReasoningStart
	reasonStart.EventID = "reason-1"
	reasonStart.Message = &messages.Message{Role: messages.RoleAssistant, ReasoningContent: "摘要"}
	ext.SupplementEvent(ctx, state, agent, reasonStart)
	reasonDelta := state.BuildEvent()
	reasonDelta.Type = messages.EventReasoningDelta
	reasonDelta.EventID = "reason-1"
	reasonDelta.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, ReasoningContent: "增量"}
	ext.SupplementEvent(ctx, state, agent, reasonDelta)

	ext.AfterPrompt(ctx, state, agent, nil)

	if len(emitted) != 2 {
		t.Fatalf("应补发两个 completed 事件，实际 %d", len(emitted))
	}
	if emitted[0].Type != messages.EventToolCompleted || emitted[0].EventID != "call-1" ||
		len(emitted[0].Message.ToolCalls) != 1 || emitted[0].Message.ToolCalls[0].Params != "ls" {
		t.Fatalf("工具完成事件不符: %+v", emitted[0])
	}
	if emitted[1].Type != messages.EventReasoningCompleted || emitted[1].EventID != "reason-1" ||
		emitted[1].Message.ReasoningContent != "增量" {
		t.Fatalf("思考完成事件不符: %+v", emitted[1])
	}
}

func TestEventRecoveryNormalCompletionLeavesNothing(t *testing.T) {
	ctx := context.Background()
	ext := NewEventRecoveryExtension()
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "")
	var emitted []*messages.Event
	state.EventHandler = func(event *messages.Event) { emitted = append(emitted, event) }

	start := state.BuildEvent()
	start.Type = messages.EventMessageStart
	start.EventID = "item-1"
	start.Message = &messages.Message{Role: messages.RoleAssistant}
	ext.SupplementEvent(ctx, state, agent, start)

	done := state.BuildEvent()
	done.Type = messages.EventMessageCompleted
	done.EventID = "item-1"
	done.Message = &messages.Message{Role: messages.RoleAssistant, Content: "完整回答"}
	ext.SupplementEvent(ctx, state, agent, done)

	ext.AfterPrompt(ctx, state, agent, nil)
	if len(emitted) != 0 {
		t.Fatalf("正常完成的 item 不应补发: %+v", emitted)
	}
}

// 回读失败时兜底用本地增量。
func TestEventRecoveryReaderErrorFallsBack(t *testing.T) {
	ctx := context.Background()
	ext := NewEventRecoveryExtension()
	state := newTestState("req-1", "s-1", "")
	state.Input.Metadata.SetThreadID("th-1")
	var emitted []*messages.Event
	state.EventHandler = func(event *messages.Event) { emitted = append(emitted, event) }

	start := state.BuildEvent()
	start.Type = messages.EventMessageStart
	start.EventID = "item-1"
	start.Message = &messages.Message{Role: messages.RoleAssistant}
	start.Metadata.SetValue(messages.MetaDataTurnID, "turn-1")
	ext.SupplementEvent(ctx, state, &fakeAgent{id: "codex"}, start)
	delta := state.BuildEvent()
	delta.Type = messages.EventMessageDelta
	delta.EventID = "item-1"
	delta.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "兜底"}
	ext.SupplementEvent(ctx, state, &fakeAgent{id: "codex"}, delta)

	agent := &readerAgent{fakeAgent: &fakeAgent{id: "codex"}, err: errors.New("app-server 不可达")}
	ext.AfterPrompt(ctx, state, agent, nil)
	if len(emitted) != 1 || !strings.Contains(emitted[0].Message.Content, "兜底") {
		t.Fatalf("回读失败应使用本地增量兜底: %+v", emitted)
	}
}

func TestEventRecoveryFallbackKeepsCodexRawSemantics(t *testing.T) {
	ctx := context.Background()
	ext := NewEventRecoveryExtension()
	agent := &fakeAgent{id: "codex"}
	state := newTestState("req-1", "s-1", "你好")
	var emitted []*messages.Event
	state.EventHandler = func(event *messages.Event) { emitted = append(emitted, event) }

	start := state.BuildEvent()
	start.Type = messages.EventMessageStart
	start.EventID = "item-1"
	start.Message = &messages.Message{Role: messages.RoleAssistant}
	start.Metadata.SetValue(messages.MetaDataRawEventType, "notification")
	start.Metadata.SetValue(messages.MetaDataRawEventMethod, "item/started")
	start.Metadata.SetValue(messages.MetaDataTurnID, "tu-1")
	start.Metadata.SetValue(messages.MetaDataThreadID, "th-1")
	start.Metadata.SetValue(messages.MetaDataRawData,
		`{"threadId":"th-1","turnId":"tu-1","item":{"id":"item-1","type":"agentMessage","text":""}}`)
	ext.SupplementEvent(ctx, state, agent, start)

	delta := state.BuildEvent()
	delta.Type = messages.EventMessageDelta
	delta.EventID = "item-1"
	delta.Message = &messages.Message{Role: messages.RoleAssistant, IsDetla: true, Content: "兜底回答"}
	ext.SupplementEvent(ctx, state, agent, delta)

	ext.AfterPrompt(ctx, state, agent, nil)
	if len(emitted) != 1 {
		t.Fatalf("应补发一个 completed 事件，实际 %d", len(emitted))
	}
	got := emitted[0]
	if got.Metadata.GetString(messages.MetaDataRawEventMethod) != "item/completed" {
		t.Fatalf("补发事件的方法应更新为 completed: %+v", got.Metadata)
	}
	var payload struct {
		Item struct {
			Text string `json:"text"`
		} `json:"item"`
	}
	if err := json.Unmarshal([]byte(got.Metadata.GetString(messages.MetaDataRawData)), &payload); err != nil ||
		payload.Item.Text != "兜底回答" {
		t.Fatalf("补发事件原始载荷应更新为终态: %+v err=%v", payload, err)
	}
}
