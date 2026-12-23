package codex

import (
	"encoding/json"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func newEventState() (*common.AgentMessage, *[]*messages.Event) {
	state := newTestMessage()
	events := make([]*messages.Event, 0, 4)
	state.EventHandler = func(event *messages.Event) {
		events = append(events, event)
	}
	return state, &events
}

func lifecycleNotification(method rpcitem.NotificationMethod, raw string) *clientEvent {
	var base struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
	}
	_ = json.Unmarshal([]byte(raw), &base)
	return &clientEvent{
		Method:   string(method),
		Type:     EventTypeNotification,
		ThreadID: base.ThreadID,
		TurnID:   base.TurnID,
		RawData:  json.RawMessage(raw),
	}
}

func TestParseItemEventCommandExecution(t *testing.T) {
	agent := &Agent{}
	state, events := newEventState()

	agent.parseEvent(state, lifecycleNotification(rpcitem.ItemStarted,
		`{"threadId":"th","turnId":"tu","item":{"id":"cmd-1","type":"commandExecution","command":"ls -l","status":"inProgress","commandActions":[{"type":"read","command":"ls -l"}]}}`))
	agent.parseEvent(state, lifecycleNotification(rpcitem.ItemCompleted,
		`{"threadId":"th","turnId":"tu","item":{"id":"cmd-1","type":"commandExecution","command":"ls -l","status":"completed","aggregatedOutput":"a.txt","commandActions":[{"type":"read","command":"ls -l"}]}}`))

	if len(*events) != 2 {
		t.Fatalf("应产生开始与完成两个事件，实际 %d", len(*events))
	}
	start, done := (*events)[0], (*events)[1]
	if start.Type != messages.EventToolStart || done.Type != messages.EventToolCompleted {
		t.Fatalf("事件类型不符: %s/%s", start.Type, done.Type)
	}
	if start.EventID != "cmd-1" || done.EventID != "cmd-1" {
		t.Fatalf("EventID 应为 item ID: %q/%q", start.EventID, done.EventID)
	}
	call := done.Message.ToolCalls[0]
	if done.Message.Role != messages.RoleTool ||
		call.ID != "cmd-1" ||
		call.Type != messages.ToolTypeCommand ||
		call.Name != "command" ||
		call.Params != "ls -l" ||
		call.Result != "a.txt" {
		t.Fatalf("命令工具载荷不符: %+v", call)
	}
	if call.Extra == nil || call.Extra.GetString("action_0") != "read_ls -l" {
		t.Fatalf("命令动作额外信息不符: %+v", call.Extra)
	}
	// codex 侧定位元数据 + 原始事件载荷（db.TurnEvent 按旧语义落库）
	if start.Metadata == nil ||
		start.Metadata.GetString(messages.MetaDataThreadID) != "th" ||
		start.Metadata.GetString(messages.MetaDataTurnID) != "tu" ||
		start.Metadata.GetString(messages.MetaDataRawEventType) != string(EventTypeNotification) ||
		start.Metadata.GetString(messages.MetaDataRawEventMethod) != string(rpcitem.ItemStarted) ||
		start.Metadata.GetString(messages.MetaDataItemType) != "commandExecution" ||
		start.Metadata.GetString(messages.MetaDataRawData) == "" {
		t.Fatalf("codex 元数据不符: %+v", start.Metadata)
	}
}

func TestMappedBusinessEventSkipsRawPersist(t *testing.T) {
	agent := &Agent{}
	var raw []*common.RawEvent
	agent.SetRawEventHandler(func(ev *common.RawEvent) {
		raw = append(raw, ev)
	})
	state, events := newEventState()

	// 已映射成业务帧：落库交给业务扩展，原始通道不再重复写
	mapped := lifecycleNotification(rpcitem.ItemStarted,
		`{"threadId":"th","turnId":"tu","item":{"id":"item-1","type":"agentMessage","text":""}}`)
	agent.parseEvent(state, mapped)
	agent.clientEvent(mapped)

	// 未识别的 item 类型映射不出业务帧：仍由原始通道落库
	unmapped := lifecycleNotification(rpcitem.ItemStarted,
		`{"threadId":"th","turnId":"tu","item":{"id":"item-2","type":"futureItem","text":""}}`)
	agent.parseEvent(state, unmapped)
	agent.clientEvent(unmapped)

	// turn/started 不产业务帧：走原始通道
	agent.clientEvent(lifecycleNotification(rpcitem.TurnStarted,
		`{"threadId":"th","turn":{"id":"tu","rootTurnId":"logical-1"}}`))

	if len(*events) != 1 || (*events)[0].Type != messages.EventMessageStart {
		t.Fatalf("业务帧不符: %+v", *events)
	}
	if len(raw) != 2 || raw[0].ItemID != "item-2" || raw[1].Method != string(rpcitem.TurnStarted) {
		t.Fatalf("原始事件落库范围不符: %+v", raw)
	}
}

func TestParseItemEventFunctionAndMCPToolCall(t *testing.T) {
	agent := &Agent{}
	state, events := newEventState()

	agent.parseEvent(state, lifecycleNotification(rpcitem.ItemCompleted,
		`{"threadId":"th","turnId":"tu","item":{"id":"call_1","type":"dynamicToolCall","callId":"call_1","namespace":"heldiamorder","tool":"order_query","arguments":{"id":"A1"},"status":"completed","success":true,"contentItems":[{"type":"inputText","text":"订单进度正常"}]}}`))
	agent.parseEvent(state, lifecycleNotification(rpcitem.ItemCompleted,
		`{"threadId":"th","turnId":"tu","item":{"id":"call_2","type":"mcpToolCall","server":"plm","tool":"search","arguments":{"q":"面料"},"status":"completed","result":{"content":[{"type":"text","text":"MCP结果"}]}}}`))

	if len(*events) != 2 {
		t.Fatalf("应产生两个事件，实际 %d", len(*events))
	}
	fn := (*events)[0].Message.ToolCalls[0]
	if fn.Type != messages.ToolTypeFunction || fn.Name != "order_query" ||
		fn.Params != `{"id":"A1"}` || fn.Result != "订单进度正常" {
		t.Fatalf("动态工具载荷不符: %+v", fn)
	}
	if fn.Extra == nil || fn.Extra.GetString("namespace") != "heldiamorder" || !fn.Extra.GetBool("success") {
		t.Fatalf("动态工具额外信息不符: %+v", fn.Extra)
	}

	mcp := (*events)[1].Message.ToolCalls[0]
	if mcp.Type != messages.ToolTypeMCP || mcp.Name != "search" || mcp.Result != "MCP结果" {
		t.Fatalf("MCP 工具载荷不符: %+v", mcp)
	}
	if mcp.Extra == nil || mcp.Extra.GetString("server") != "plm" {
		t.Fatalf("MCP 工具额外信息不符: %+v", mcp.Extra)
	}
}

func TestParseItemEventUserMessageWithAttachments(t *testing.T) {
	agent := &Agent{}
	state, events := newEventState()

	agent.parseEvent(state, lifecycleNotification(rpcitem.ItemCompleted,
		`{"threadId":"th","turnId":"tu","item":{"id":"u1","type":"userMessage","content":[{"type":"text","text":"看下这个文件"},{"type":"text","text":"文件[报价.xlsx]地址:/tmp/a.xlsx"},{"type":"localImage","path":"/tmp/b.png"}]}}`))

	if len(*events) != 1 {
		t.Fatalf("应产生一个事件，实际 %d", len(*events))
	}
	event := (*events)[0]
	if event.Type != messages.EventUserMessageCompleted {
		t.Fatalf("用户消息类型不符: %s", event.Type)
	}
	if event.Message.Role != messages.RoleUser || event.Message.Content != "看下这个文件" {
		t.Fatalf("用户正文不符: %+v", event.Message)
	}
	if len(event.Message.Media) != 2 {
		t.Fatalf("应还原两个附件，实际 %+v", event.Message.Media)
	}
	file := event.Message.Media[0]
	if file.Type != messages.MediaTypeFile || file.URL != "/tmp/a.xlsx" ||
		file.Metadata == nil || file.Metadata.FileName() != "报价.xlsx" {
		t.Fatalf("文件附件不符: %+v", file)
	}
	if event.Message.Media[1].Type != messages.MediaTypeImage || event.Message.Media[1].URL != "/tmp/b.png" {
		t.Fatalf("图片附件不符: %+v", event.Message.Media[1])
	}
}

// 带 <ui_events> 的 userMessage 由 agent 原样回显，页面事件解析属于上层转换层职责。
func TestParseItemEventUserMessageKeepsUIEventContentRaw(t *testing.T) {
	agent := &Agent{}
	state, events := newEventState()

	raw := `<ui_events>{"v":1,"events":[{"ts":1,"view":"V1","event":"selection.change"}]}</ui_events>看下这张图`
	agent.parseEvent(state, lifecycleNotification(rpcitem.ItemCompleted,
		`{"threadId":"th","turnId":"tu","item":{"id":"u2","type":"userMessage","text":"<ui_events>{\"v\":1,\"events\":[{\"ts\":1,\"view\":\"V1\",\"event\":\"selection.change\"}]}</ui_events>看下这张图"}}`))

	if len(*events) != 1 {
		t.Fatalf("应产生一个事件，实际 %d", len(*events))
	}
	event := (*events)[0]
	if event.Type != messages.EventUserMessageCompleted || event.Message.Role != messages.RoleUser {
		t.Fatalf("应原样回显为用户消息: %+v", event)
	}
	if event.Message.Content != raw {
		t.Fatalf("页面事件内容不应在 agent 层解析: %q", event.Message.Content)
	}
	if len(event.Message.ToolCalls) != 0 {
		t.Fatalf("agent 层不应把页面事件改写成工具调用: %+v", event.Message.ToolCalls)
	}
}

func TestParseTextDeltaEvent(t *testing.T) {
	agent := &Agent{}
	state, events := newEventState()

	agent.parseEvent(state, &clientEvent{
		Method: string(rpcitem.ItemAgentMessageDelta),
		Type:   EventTypeNotification,
		Raw: rpcitem.TextDeltaEvent{
			DeltaType: rpcitem.AgentMessage,
			ItemID:    "item-1",
			Delta:     "你好",
		},
	})
	agent.parseEvent(state, &clientEvent{
		Method: string(rpcitem.ItemReasoningTextDelta),
		Type:   EventTypeNotification,
		Raw: rpcitem.TextDeltaEvent{
			DeltaType: rpcitem.Reasoning,
			ItemID:    "item-2",
			Delta:     "思考中",
		},
	})

	if len(*events) != 2 {
		t.Fatalf("应产生两个增量事件，实际 %d", len(*events))
	}
	msgEvt := (*events)[0]
	if msgEvt.Type != messages.EventMessageDelta || !msgEvt.Message.IsDetla ||
		msgEvt.EventID != "item-1" || msgEvt.Message.Content != "你好" {
		t.Fatalf("正文增量不符: %+v", msgEvt)
	}
	reasonEvt := (*events)[1]
	if reasonEvt.Type != messages.EventReasoningDelta || reasonEvt.Message.ReasoningContent != "思考中" {
		t.Fatalf("思考增量不符: %+v", reasonEvt)
	}
}

func TestParseTokenUsageEvent(t *testing.T) {
	agent := &Agent{}
	state, events := newEventState()

	agent.parseEvent(state, lifecycleNotification(rpcitem.ThreadTokenUsageUpdated,
		`{"threadId":"th","turnId":"tu-9","tokenUsage":{"total":{"totalTokens":100,"inputTokens":80,"outputTokens":20},"last":{"totalTokens":10,"inputTokens":8,"outputTokens":2},"modelContextWindow":200000}}`))

	if len(*events) != 1 {
		t.Fatalf("应产生一个用量事件，实际 %d", len(*events))
	}
	event := (*events)[0]
	if event.Type != messages.EventTokenUsage || event.EventID != "tu-9" || event.Usage == nil {
		t.Fatalf("用量事件不符: %+v", event)
	}
	if event.Usage.Total.TotalTokens != 100 || event.Usage.Last.TotalTokens != 10 ||
		event.Usage.ModelContextWindow != 200000 {
		t.Fatalf("用量载荷不符: %+v", event.Usage)
	}
}

// approval 事件登记挂起请求，serverRequest/resolved 收卡后不应重复下发。
func TestServerRequestResolvedOnlyOnce(t *testing.T) {
	conn := newStubRPC()
	agent := newTestAgent(newTestClient(t, conn))
	state, events := newEventState()

	agent.parseEvent(state, &clientEvent{
		ID:     77,
		Method: string(rpcitem.ItemPermissionsRequestApproval),
		Type:   EventTypeRequest,
		RawData: json.RawMessage(
			`{"threadId":"th","turnId":"tu","reason":"需要文件权限","cwd":"/workspace"}`),
	})
	if len(*events) != 1 || (*events)[0].Type != messages.EventApproval {
		t.Fatalf("应下发审批事件: %+v", *events)
	}

	agent.serverRequestResolved(&clientEvent{RawData: json.RawMessage(`{"requestId":77}`)})
	agent.serverRequestResolved(&clientEvent{RawData: json.RawMessage(`{"requestId":77}`)})
	if len(*events) != 2 {
		t.Fatalf("挂起请求只应收敛一次，实际事件数 %d", len(*events))
	}
	if (*events)[1].Type != messages.EventRequestResolved || (*events)[1].EventID != "77" {
		t.Fatalf("收敛事件不符: %+v", (*events)[1])
	}
}
