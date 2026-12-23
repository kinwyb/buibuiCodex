package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// clientEvent 是 client 的默认事件回调：处理不挂在具体 turn 上的全局通知，
// 并把所有原始协议事件交给落库通道（与旧版 clientEvent 的全量落库语义一致）。
func (a *Agent) clientEvent(event *clientEvent) {
	if event == nil {
		return
	}
	if event.Method == string(rpcitem.ServerRequestResolved) {
		a.serverRequestResolved(event)
		return
	}
	a.persistRawEvent(event)
}

// unknownTurnEventHandler 处理无法路由到运行中 turn 的 thread 事件（如重启后仍活跃的旧 turn、
// turn 结束后迟到的事件）。上层按逻辑 TurnID 从历史记录重建 state，再走与正常 turn 相同的解析：
// 动态工具会真正执行并回包，审批/提问会下发到用户，其余业务事件照常发布。
func (a *Agent) unknownTurnEventHandler(event *clientEvent) {
	if event == nil {
		return
	}
	resolver := a.currentUnknownTurnStateResolver()
	if resolver == nil {
		return
	}
	logical := a.logicalTurnID(event)
	if logical == "" {
		logical = event.TurnID
	}
	state := resolver(logical, event.TurnID)
	if state == nil {
		slog.Warn("未知 turn 事件未匹配到会话",
			"threadID", event.ThreadID, "runTurnID", event.TurnID, "logicalTurnID", logical,
			"method", event.Method)
		return
	}
	a.parseEvent(state, event)
}

// persistRawEvent 把没有映射成业务帧的原始 codex 协议事件交给上层落库通道。
// 已映射的事件由业务扩展统一落库，这里跳过以避免同一行写两遍；
// 未订阅、映射不出业务帧、迟到事件和 error 通知仍走这里。
func (a *Agent) persistRawEvent(event *clientEvent) {
	if event == nil || event.mapped {
		return
	}
	handler := a.currentRawEventHandler()
	if handler == nil {
		return
	}
	itemID := ""
	if event.Method == string(rpcitem.ItemStarted) || event.Method == string(rpcitem.ItemCompleted) {
		itemID = rawItemID(event)
	}
	handler(&common.RawEvent{
		ThreadID:  event.ThreadID,
		TurnID:    a.logicalTurnID(event),
		RunTurnID: event.TurnID,
		SessionID: a.sessionForTurn(event.TurnID),
		Type:      string(event.Type),
		Method:    event.Method,
		RawData:   string(event.RawData),
		ItemID:    itemID,
		Timestamp: time.Now(),
	})
	if event.Method == string(rpcitem.TurnCompleted) && event.TurnID != "" {
		// 与旧版 turnRootMap 一致：turn 完成后回收映射。
		a.runMu.Lock()
		delete(a.turnRoots, event.TurnID)
		a.runMu.Unlock()
	}
}

// sessionForTurn 用运行中的 turn 反查会话，供原始事件按会话串行落库。
func (a *Agent) sessionForTurn(runTurnID string) string {
	if runTurnID == "" {
		return ""
	}
	a.runMu.Lock()
	defer a.runMu.Unlock()
	for sessionID, lt := range a.turns {
		if lt != nil && lt.turn != nil && lt.turn.TurnID() == runTurnID {
			return sessionID
		}
	}
	return ""
}

// logicalTurnID 把实际 run turn ID 映射回首次问答的逻辑 TurnID（与旧 turnRootMap 一致）。
func (a *Agent) logicalTurnID(event *clientEvent) string {
	if event == nil {
		return ""
	}
	runTurnID := event.TurnID
	if runTurnID != "" {
		a.runMu.Lock()
		logical := a.turnRoots[runTurnID]
		a.runMu.Unlock()
		if logical != "" {
			return logical
		}
	}
	if event.Method == string(rpcitem.TurnStarted) || event.Method == string(rpcitem.TurnCompleted) {
		var turnEvt rpcitem.TurnEvent
		if err := json.Unmarshal(event.RawData, &turnEvt); err == nil && turnEvt.Turn.RootTurnID != "" {
			logical := turnEvt.Turn.RootTurnID
			if runTurnID != "" {
				a.runMu.Lock()
				if a.turnRoots == nil {
					a.turnRoots = make(map[string]string)
				}
				a.turnRoots[runTurnID] = logical
				a.runMu.Unlock()
			}
			return logical
		}
	}
	return runTurnID
}

func rawItemID(event *clientEvent) string {
	if event == nil {
		return ""
	}
	if itemEvt, ok := event.Raw.(rpcitem.ItemLifecycleEvent); ok {
		return itemEvt.Item.ID
	}
	var payload struct {
		Item struct {
			ID string `json:"id"`
		} `json:"item"`
	}
	if len(event.RawData) > 0 && json.Unmarshal(event.RawData, &payload) == nil {
		return payload.Item.ID
	}
	return ""
}

// turnEventHandler 把 codex turn 事件转成对外消息事件，并在 turn 结束时通知 Prompt。
func (a *Agent) turnEventHandler(state *common.AgentMessage, finish func(error)) clientEventHandler {
	return func(event *clientEvent) {
		if event == nil {
			return
		}
		a.parseEvent(state, event)
		if event.Method != string(rpcitem.TurnCompleted) {
			return
		}
		turnEvent, err := event.To[rpcitem.TurnEvent]()
		if err == nil {
			if turnEvent.Turn.Status == "interrupted" {
				state.Interrupted = true
			}
			if turnEvent.Turn.Error != nil {
				finish(errors.New(turnEvent.Turn.Error.Message))
				return
			}
		}
		finish(nil)
	}
}

// parseEvent 把单个 codex 事件解析成消息事件并下发给 state.EventHandler。
func (a *Agent) parseEvent(state *common.AgentMessage, notification *clientEvent) {
	if state == nil {
		return
	}
	// 服务端请求（动态工具/审批/提问）需要应答才能让 turn 继续，不依赖事件出口是否存在。
	if notification.Type == EventTypeRequest {
		a.parseRequestEvent(state, notification)
		return
	}
	// turn/started、turn/completed 不产出业务帧；原始事件已由 clientEvent → RecordRawEvent 落库。
	if notification.Method == string(rpcitem.TurnStarted) ||
		notification.Method == string(rpcitem.TurnCompleted) {
		return
	}
	if state.EventHandler == nil {
		return
	}
	event := state.BuildEvent()
	setCodexMetadata(event, notification)
	event.Message = &messages.Message{Role: messages.RoleAssistant}
	switch rpcitem.NotificationMethod(notification.Method) {
	case rpcitem.ItemStarted, rpcitem.ItemCompleted:
		parseItemEvent(event, notification)
		if event.Type == messages.EventMessageCompleted {
			state.AddNewMessage(event.Message)
		}
	case rpcitem.ItemReasoningSummaryTextDelta, rpcitem.ItemReasoningTextDelta, rpcitem.ItemAgentMessageDelta:
		parseTextDelta(event, notification)
	case rpcitem.ThreadTokenUsageUpdated:
		parseTokenUsage(event, notification)
	}
	if event.Type != "" {
		notification.mapped = true
		state.EventHandler(event)
	}
}

// parseItemEvent 解析 item/started 与 item/completed：item 类型决定事件类型与载荷，
// 同一处判断避免类型与载荷来自两份映射。
func parseItemEvent(event *messages.Event, notification *clientEvent) {
	itemEvt, err := notification.To[rpcitem.ItemLifecycleEvent]()
	if err != nil {
		slog.Warn("item lifecycle event error", "error", err)
		return
	}
	item := itemEvt.Item
	event.EventID = item.ID
	if event.Metadata == nil {
		event.Metadata = messages.NewMetaData()
	}
	event.Metadata.SetValue(messages.MetaDataItemType, string(item.Type))
	msg := event.Message

	var eType messages.EventType
	switch item.Type {
	case rpcitem.Reasoning:
		msg.ReasoningContent = strings.Join(item.ReasoningItemDetail.Summary, "\n")
		eType = messages.EventReasoningStart
	case rpcitem.AgentMessage:
		msg.Content = item.AgentMessageItemDetail.Text
		eType = messages.EventMessageStart
	case rpcitem.CommandExecution:
		msg.Role = messages.RoleTool
		extra := messages.NewMetaData()
		for i, v := range item.CommandActions {
			extra.SetValue(fmt.Sprintf("action_%d", i), fmt.Sprintf("%s_%s", v.Type, v.Command))
		}
		msg.ToolCalls = append(msg.ToolCalls, messages.ToolCall{
			ID:     item.ID,
			Type:   messages.ToolTypeCommand,
			Name:   "command",
			Params: item.Command,
			Result: item.CommandExecutionItemDetail.AggregatedOutput,
			Extra:  extra,
		})
		eType = messages.EventToolStart
	case rpcitem.WebSearch:
		msg.Role = messages.RoleTool
		extra := messages.NewMetaData()
		for i, v := range item.WebSearchItemDetail.Action.Queries {
			extra.SetValue(fmt.Sprintf("query_%d", i), v)
		}
		msg.ToolCalls = append(msg.ToolCalls, messages.ToolCall{
			ID:     item.ID,
			Type:   messages.ToolTypeWebSearch,
			Name:   "web_search",
			Params: item.Query,
			Result: rawJSONText(item.WebSearchItemDetail.Results),
			Extra:  extra,
		})
		eType = messages.EventToolStart
	// MCP 工具调用与本地动态工具走同一条渲染分支：都是「函数型工具 + 入参 + 结果」，
	// 差别只在结果载体（result / contentItems）与来源标识（server / namespace）。
	case rpcitem.DynamicToolCall, rpcitem.MCPToolCall:
		msg.Role = messages.RoleTool
		toolType := messages.ToolTypeFunction
		if item.Type == rpcitem.MCPToolCall {
			toolType = messages.ToolTypeMCP
		}
		extra := messages.NewMetaData()
		for key, value := range item.ToolExtras() {
			extra.SetValue(key, value)
		}
		msg.ToolCalls = append(msg.ToolCalls, messages.ToolCall{
			ID:     item.ID,
			Type:   toolType,
			Name:   item.ToolCallItemDetail.Tool,
			Params: toolParamsText(item.ToolCallItemDetail.Arguments),
			Result: item.ToolCallItemDetail.ResultOrError(),
			Extra:  extra,
		})
		eType = messages.EventToolStart
	case rpcitem.UserMessage:
		// userMessage 按原样回显（正文 + 附件）；页面事件批次（ui_event）属于前端协议语义，
		// 由上层 UIEventExtension 解析，agent 不感知。
		msg.Media = mediaFromAttachments(item.UserAttachments)
		msg.Role = messages.RoleUser
		msg.Content = item.Text
		eType = messages.EventUserMessageStart
	default:
		slog.Warn("unsupported item lifecycle event",
			"method", notification.Method, "type", item.Type)
	}

	// item/completed 是条目的结束帧：起始类型统一收敛为对应的完成类型。
	if eType != "" && rpcitem.NotificationMethod(notification.Method) == rpcitem.ItemCompleted {
		switch eType {
		case messages.EventReasoningStart:
			eType = messages.EventReasoningCompleted
		case messages.EventMessageStart:
			eType = messages.EventMessageCompleted
		case messages.EventToolStart:
			eType = messages.EventToolCompleted
		case messages.EventUserMessageStart:
			eType = messages.EventUserMessageCompleted
		}
	}
	event.Type = eType
}

func parseTextDelta(event *messages.Event, notification *clientEvent) {
	itemEvt, err := notification.To[rpcitem.TextDeltaEvent]()
	if err != nil {
		slog.Warn("text delta event error", "error", err)
		return
	}
	msg := event.Message
	msg.IsDetla = true
	event.EventID = itemEvt.ItemID
	switch itemEvt.DeltaType {
	case rpcitem.AgentMessage:
		event.Type = messages.EventMessageDelta
		msg.Content = itemEvt.Delta
	case rpcitem.Reasoning:
		event.Type = messages.EventReasoningDelta
		msg.ReasoningContent = itemEvt.Delta
	}
}

func parseTokenUsage(event *messages.Event, notification *clientEvent) {
	itemEvt, err := notification.To[rpcitem.TokenUsageNotification]()
	if err != nil {
		slog.Warn("token usage event error", "error", err)
		return
	}
	// 同一轮内可能多次推送，EventID 固定用 turnID，前端据此覆盖而不是追加。
	event.Type = messages.EventTokenUsage
	event.EventID = itemEvt.TurnID
	event.Usage = tokenUsageOf(itemEvt.TokenUsage)
}

func tokenUsageOf(usage rpcitem.ThreadTokenUsage) *messages.TokenUsage {
	return &messages.TokenUsage{
		Total:              tokenDetailOf(usage.Total),
		Last:               tokenDetailOf(usage.Last),
		ModelContextWindow: usage.ModelContextWindow,
	}
}

func tokenDetailOf(detail rpcitem.TokenDetail) messages.TokenDetail {
	return messages.TokenDetail{
		TotalTokens:           detail.TotalTokens,
		InputTokens:           detail.InputTokens,
		CachedInputTokens:     detail.CachedInputTokens,
		CacheWriteInputTokens: detail.CacheWriteInputTokens,
		OutputTokens:          detail.OutputTokens,
		ReasoningOutputTokens: detail.ReasoningOutputTokens,
	}
}

// parseRequestEvent 处理 model 发起的服务端请求（动态工具、审批、结构化提问）。
func (a *Agent) parseRequestEvent(state *common.AgentMessage, request *clientEvent) {
	switch rpcitem.ServerRequestMethod(request.Method) {
	case rpcitem.ItemToolCall:
		toolCall, err := request.To[rpcitem.ToolCall]()
		if err != nil {
			slog.Error("request tool call error", "error", err)
			return
		}
		slog.Info("request tool call", "requestID", request.ID, "call_id", toolCall.CallId)
		a.dispatchDynamicTool(state, request.ID, &toolCall)
	case rpcitem.ItemCommandExecutionRequestApproval, rpcitem.ExecCommandApproval,
		rpcitem.ItemPermissionsRequestApproval, rpcitem.ItemFileChangeRequestApproval:
		itemEvt, err := request.To[rpcitem.BaseApprovalEvent]()
		if err != nil {
			slog.Error("request approval event error", "error", err)
			return
		}
		event := state.BuildEvent()
		setCodexMetadata(event, request)
		event.EventID = fmt.Sprintf("%v", request.ID)
		event.Type = messages.EventApproval
		event.Metadata.SetValue("approval_request", string(request.RawData))
		content := itemEvt.Reason
		if strings.Contains(strings.ToLower(request.Method), "command") {
			content = fmt.Sprintf("执行命令：%v,理由：%s", itemEvt.Command, itemEvt.Reason)
		}
		event.Message = &messages.Message{
			Role:       messages.RoleSystem,
			Content:    content,
			ApprovalID: request.ID,
			Approval: &messages.MessageApproval{
				Method:   request.Method,
				Reason:   itemEvt.Reason,
				Commands: itemEvt.Command,
				Cwd:      itemEvt.Cwd,
			},
		}
		if state.EventHandler != nil {
			a.setPending(request.ID, state)
			state.EventHandler(event)
		}
	case rpcitem.ItemToolRequestUserInput:
		itemEvt, err := request.To[rpcitem.RequestUserInputEvent]()
		if err != nil {
			slog.Error("request user input event error", "error", err)
			return
		}
		event := state.BuildEvent()
		setCodexMetadata(event, request)
		event.EventID = fmt.Sprintf("%v", request.ID)
		event.Type = messages.EventUserInput
		questions := make([]messages.UserInputQuestion, 0, len(itemEvt.Questions))
		texts := make([]string, 0, len(itemEvt.Questions))
		for _, q := range itemEvt.Questions {
			options := make([]messages.UserInputOption, 0, len(q.Options))
			for _, opt := range q.Options {
				options = append(options, messages.UserInputOption{Label: opt.Label, Description: opt.Description})
			}
			questions = append(questions, messages.UserInputQuestion{
				ID: q.ID, Header: q.Header, Question: q.Question, Options: options,
			})
			texts = append(texts, q.Question)
		}
		event.Message = &messages.Message{
			Role:    messages.RoleSystem,
			Content: strings.Join(texts, "\n"),
			UserInput: &messages.UserInputRequest{
				ID:               request.ID,
				Questions:        questions,
				AutoResolutionMs: itemEvt.AutoResolutionMs,
			},
		}
		if state.EventHandler != nil {
			a.setPending(request.ID, state)
			state.EventHandler(event)
		}
	}
}

func (a *Agent) setPending(requestID any, state *common.AgentMessage) {
	a.runMu.Lock()
	if a.pending == nil {
		a.pending = make(map[string]*common.AgentMessage)
	}
	a.pending[fmt.Sprint(requestID)] = state
	a.runMu.Unlock()
}

// serverRequestResolved 上游「挂起请求已落定」通知（已作答 / 超时自动落空 / turn 中断）。
// 该通知不带 turnId，走不了 turn 路由，用挂起表找回发起该请求的消息后转发给前端收起卡片。
func (a *Agent) serverRequestResolved(event *clientEvent) {
	var resolved struct {
		RequestID any `json:"requestId"`
	}
	if err := json.Unmarshal(event.RawData, &resolved); err != nil {
		slog.Error("server request resolved unmarshal failed", "error", err)
		return
	}
	key := fmt.Sprint(resolved.RequestID)
	a.runMu.Lock()
	state := a.pending[key]
	delete(a.pending, key)
	a.runMu.Unlock()
	if state == nil || state.EventHandler == nil {
		return
	}
	forward := state.BuildEvent()
	forward.Type = messages.EventRequestResolved
	forward.EventID = key
	state.EventHandler(forward)
}

// mediaFromAttachments 把 userMessage 回显解析出的附件还原成 Media。
func mediaFromAttachments(items []rpcitem.InputItem) []messages.Media {
	if len(items) == 0 {
		return nil
	}
	out := make([]messages.Media, 0, len(items))
	for _, item := range items {
		switch item.Type {
		case "image":
			out = append(out, messages.ImageMedia(item.URL))
		case "localImage":
			out = append(out, messages.Media{Type: messages.MediaTypeImage, URL: item.Path})
		default:
			meta := messages.NewMediaMetaData()
			meta.SetFileName(item.Name)
			out = append(out, messages.Media{
				Type:     messages.MediaTypeFile,
				URL:      item.URL,
				Metadata: meta,
			})
		}
	}
	return out
}

// rawJSONText 把 json.RawMessage 转成前端可读文本：
// null / 空给空串，JSON 字符串去引号，结构化内容保留原文。
func rawJSONText(raw json.RawMessage) string {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return ""
	}
	if unquoted, err := strconv.Unquote(text); err == nil {
		return unquoted
	}
	return text
}

// toolParamsText 序列化工具入参，空参数给空串而不是 "null"。
func toolParamsText(args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	params, err := json.Marshal(args)
	if err != nil {
		return fmt.Sprint(args)
	}
	return string(params)
}

// setCodexMetadata 补充 codex 侧的定位信息（事件补充扩展看不到的协议细节）。
func setCodexMetadata(event *messages.Event, notification *clientEvent) {
	if event == nil || notification == nil {
		return
	}
	if event.Metadata == nil {
		event.Metadata = messages.NewMetaData()
	}
	if notification.Type != "" {
		event.Metadata.SetValue(messages.MetaDataRawEventType, string(notification.Type))
	}
	if notification.Method != "" {
		event.Metadata.SetValue(messages.MetaDataRawEventMethod, notification.Method)
	}
	if notification.ThreadID != "" {
		event.Metadata.SetValue(messages.MetaDataThreadID, notification.ThreadID)
	}
	if notification.TurnID != "" {
		event.Metadata.SetValue(messages.MetaDataTurnID, notification.TurnID)
	}
	// turn 事件原始载荷里带 rootTurnId，补全逻辑 TurnID（首次问答的 codex turn ID）。
	switch notification.Method {
	case string(rpcitem.TurnStart), string(rpcitem.TurnStarted), string(rpcitem.TurnCompleted):
		var turnEvt rpcitem.TurnEvent
		if err := json.Unmarshal(notification.RawData, &turnEvt); err == nil && turnEvt.Turn.RootTurnID != "" {
			event.Metadata.SetValue(messages.MetaDataRootTurnID, turnEvt.Turn.RootTurnID)
		}
	}
	// 原始通知载荷随事件透传，供会话扩展按原语义落库（db.TurnEvent.RawData）。
	if len(notification.RawData) > 0 {
		event.Metadata.SetValue(messages.MetaDataRawData, string(notification.RawData))
	}
}

// dispatchDynamicTool 把动态工具执行移出 RPC 读循环。
//
// 工具可能等待浏览器回执、人工审批（分钟级）或远程文件下载，读循环里同步执行会让
// 同一 agent 上所有会话的事件、审批和取消全部停住。这里用有界 goroutine 执行，完成后异步回包。
func (a *Agent) dispatchDynamicTool(state *common.AgentMessage, requestID any, call *rpcitem.ToolCall) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("dynamic tool panic", "requestID", requestID, "panic", r)
				a.respondTool(requestID, &rpcitem.ToolResponse{
					Success: false,
					Content: []rpcitem.InputItem{{Type: "inputText", Text: "工具执行异常"}},
				})
			}
		}()
		select {
		case a.toolSem <- struct{}{}:
		case <-a.stopSignal.Done():
			return
		}
		defer func() { <-a.toolSem }()

		resp, err := a.dynamicToolDo(context.Background(), state, call)
		if err != nil {
			slog.Error("dynamic tool do error", "error", err)
			resp = &rpcitem.ToolResponse{
				Success: false,
				Content: []rpcitem.InputItem{{
					Type: "inputText",
					Text: "工具执行错误：" + err.Error(),
				}},
			}
		}
		a.respondTool(requestID, resp)
	}()
}

// respondTool 把工具结果异步回给 app-server；连接已切换或已关闭时只记日志。
func (a *Agent) respondTool(requestID any, resp *rpcitem.ToolResponse) {
	clientObj := a.currentClient()
	if clientObj == nil {
		return
	}
	if err := clientObj.Response(requestID, resp); err != nil {
		slog.Error("response tool request error", "error", err)
	}
}

// dynamicToolDo 执行模型发起的本地动态工具调用。
func (a *Agent) dynamicToolDo(ctx context.Context, state *common.AgentMessage, call *rpcitem.ToolCall) (*rpcitem.ToolResponse, error) {
	namespace := strings.TrimPrefix(call.Namespace, "heldiam")
	group, ok := a.tools.Group(namespace)
	if !ok {
		return nil, fmt.Errorf("dynamic tool namespace %s not found", call.Namespace)
	}
	name := call.Tool
	if after, ok := strings.CutPrefix(name, call.Namespace+"__"); ok {
		name = after
	}
	for _, tool := range group.Tools {
		if tool.Name() != name {
			continue
		}
		result, err := tool.Execute(ctx, state, call.Arguments)
		if err != nil {
			return nil, err
		}
		var content []rpcitem.InputItem
		if result != "" {
			content = append(content, rpcitem.InputItem{Type: "inputText", Text: result})
		}
		return &rpcitem.ToolResponse{Success: true, Content: content}, nil
	}
	var sb strings.Builder
	sb.WriteString("tool [" + call.Tool + "] is not found," + call.Namespace + " namespace available tools: ")
	for _, tool := range group.Tools {
		sb.WriteString("\n" + tool.Name() + ":" + tool.Description() + "\n")
	}
	sb.WriteString("Please select the available tools. ")
	errMsg := sb.String()
	return &rpcitem.ToolResponse{
		Success: false,
		Content: []rpcitem.InputItem{{Type: "inputText", Text: errMsg}},
	}, errors.New(errMsg)
}

// parseTurnItems 把 app-server 返回的 turn 原始 items 解析成 completed 消息事件（事件恢复用）。
func parseTurnItems(items []rpcitem.ThreadItem, threadID, turnID string) []*messages.Event {
	out := make([]*messages.Event, 0, len(items))
	for _, raw := range items {
		if len(raw) == 0 {
			continue
		}
		wrapped, err := json.Marshal(map[string]any{
			"item":     json.RawMessage(raw),
			"threadId": threadID,
			"turnId":   turnID,
		})
		if err != nil {
			continue
		}
		notification := &clientEvent{
			Type:     EventTypeNotification,
			Method:   string(rpcitem.ItemCompleted),
			RawData:  wrapped,
			ThreadID: threadID,
			TurnID:   turnID,
		}
		event := &messages.Event{
			Message:   &messages.Message{Role: messages.RoleAssistant},
			Metadata:  messages.NewMetaData(),
			Timestamp: time.Now(),
		}
		setCodexMetadata(event, notification)
		parseItemEvent(event, notification)
		if event.Type != "" {
			out = append(out, event)
		}
	}
	return out
}
