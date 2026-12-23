package codex

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// 启动、流式事件、turn/completed 收尾与本地 thread/turn 清理的完整链路。
func TestPromptStartsThreadStreamsEventsAndKeepsUnknownSubscription(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		switch method {
		case rpcitem.ThreadStart:
			return setResult(result, rpcitem.StartThreadResult{Thread: rpcitem.Thread{ID: "th-1"}})
		case rpcitem.TurnStart:
			return setResult(result, rpcitem.StartTurnResult{
				Turn: rpcitem.Turn{TurnID: "tu-1", RootTurnID: "tu-1"},
			})
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)
	state := newTestMessage()

	var mu sync.Mutex
	var events []*messages.Event
	state.EventHandler = func(event *messages.Event) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
	}

	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()

	// turn 注册完成后事件订阅才建立，后续通知不会丢。
	waitFor(t, func() bool {
		agent.runMu.Lock()
		defer agent.runMu.Unlock()
		return agent.turns[state.SessionID] != nil
	})

	conn.push(string(rpcitem.ItemStarted), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1",
		"item": map[string]any{"id": "item-1", "type": "reasoning", "summary": []string{"先想一想"}},
	})
	conn.push(string(rpcitem.ItemAgentMessageDelta), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1", "itemId": "item-2", "delta": "你",
	})
	conn.push(string(rpcitem.ItemCompleted), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1",
		"item": map[string]any{"id": "item-2", "type": "agentMessage", "text": "你好！"},
	})
	conn.push(string(rpcitem.TurnCompleted), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1",
		"turn": map[string]any{"id": "tu-1", "status": "completed"},
	})

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Prompt 应成功返回: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未在 turn/completed 后返回")
	}

	if got := state.Input.ThreadID(); got != "th-1" {
		t.Fatalf("新建 thread ID 应回写到输入元数据，实际 %q", got)
	}
	if got := state.Input.Metadata.GetString(messages.MetaDataRootTurnID); got != "tu-1" {
		t.Fatalf("逻辑 TurnID 应回写到输入元数据，实际 %q", got)
	}
	if got := state.Input.Metadata.GetString(messages.MetaDataTurnID); got != "tu-1" {
		t.Fatalf("RunTurnID 应回写到输入元数据，实际 %q", got)
	}
	if got := state.LastMessage(); got != "你好！" {
		t.Fatalf("完成消息应写入 NewMessage，实际 %q", got)
	}

	mu.Lock()
	var types []messages.EventType
	for _, event := range events {
		types = append(types, event.Type)
	}
	mu.Unlock()
	wantTypes := []messages.EventType{
		messages.EventReasoningStart,
		messages.EventMessageDelta,
		messages.EventMessageCompleted,
	}
	if len(types) != len(wantTypes) {
		t.Fatalf("事件数量不符: got %v want %v", types, wantTypes)
	}
	for i := range wantTypes {
		if types[i] != wantTypes[i] {
			t.Fatalf("第 %d 个事件类型不符: got %s want %s", i, types[i], wantTypes[i])
		}
	}

	// thread/start 参数应带工作区、模型与沙盒配置。
	startCalls := conn.callsOf(rpcitem.ThreadStart)
	if len(startCalls) != 1 {
		t.Fatalf("应调用一次 thread/start，实际 %d", len(startCalls))
	}
	startParams, ok := startCalls[0].params.(rpcitem.StartThreadParams)
	if !ok {
		t.Fatalf("thread/start 参数类型不符: %T", startCalls[0].params)
	}
	if startParams.Workspace != "/tmp/test-workspace/workspace" ||
		startParams.ModelProvider != "test-provider" ||
		startParams.Sandbox != rpcitem.SandboxModeDangerFullAccess ||
		startParams.Config == nil || startParams.Config.Model != "gpt-test" {
		t.Fatalf("thread/start 参数不符: %+v", startParams)
	}

	// turn/start 参数应带 thread ID 与正文输入。
	turnCalls := conn.callsOf(rpcitem.TurnStart)
	if len(turnCalls) != 1 {
		t.Fatalf("应调用一次 turn/start，实际 %d", len(turnCalls))
	}
	turnParams, ok := turnCalls[0].params.(rpcitem.StartTurnParams)
	if !ok {
		t.Fatalf("turn/start 参数类型不符: %T", turnCalls[0].params)
	}
	if turnParams.ThreadID != "th-1" || len(turnParams.Input) != 1 || turnParams.Input[0].Text != "你好" {
		t.Fatalf("turn/start 参数不符: %+v", turnParams)
	}

	// 本地运行态要清理；thread 订阅保留，供迟到/未知 turn 事件继续路由。
	agent.runMu.Lock()
	_, turnStill := agent.turns[state.SessionID]
	agent.runMu.Unlock()
	if turnStill {
		t.Fatal("Prompt 返回后不应保留本地 turn")
	}
	c.threadMu.Lock()
	_, subStill := c.threadSub["th-1"]
	c.threadMu.Unlock()
	if !subStill {
		t.Fatal("Prompt 返回后应保留 thread 订阅以接收迟到/未知 turn 事件")
	}
}

// 自动从会话最近记录选出的 thread 已无 rollout 时，应回退新建，而不是让会话永久失败。
func TestPromptAutoThreadWithoutRolloutCreatesNewThread(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		switch method {
		case rpcitem.ThreadStart:
			return setResult(result, rpcitem.StartThreadResult{Thread: rpcitem.Thread{ID: "th-new"}})
		case rpcitem.ThreadResume:
			return errors.New("no rollout found for thread id th-old")
		case rpcitem.TurnStart:
			return setResult(result, rpcitem.StartTurnResult{
				Turn: rpcitem.Turn{TurnID: "tu-1", RootTurnID: "tu-1"},
			})
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)
	state := newTestMessage()
	state.Input.Metadata.SetThreadID("th-old")
	state.Input.Metadata.SetValue(messages.MetaDataAutoThread, true)

	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	waitFor(t, func() bool {
		agent.runMu.Lock()
		defer agent.runMu.Unlock()
		return agent.turns[state.SessionID] != nil
	})
	conn.push(string(rpcitem.TurnCompleted), nil, map[string]any{
		"threadId": "th-new", "turnId": "tu-1",
		"turn": map[string]any{"id": "tu-1", "status": "completed"},
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("自动 thread 无 rollout 时应回退新建: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未返回")
	}
	if got := state.Input.ThreadID(); got != "th-new" {
		t.Fatalf("新 thread 应回写到输入元数据，实际 %q", got)
	}
	if len(conn.callsOf(rpcitem.ThreadStart)) != 1 {
		t.Fatalf("应调用一次 thread/start，实际 %d", len(conn.callsOf(rpcitem.ThreadStart)))
	}
}

// 显式指定的 thread 恢复失败时仍应报错，不能悄悄换新上下文。
func TestPromptExplicitThreadResumeFailureReturnsError(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		if method == rpcitem.ThreadResume {
			return errors.New("no rollout found for thread id th-explicit")
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)
	state := newTestMessage()
	state.Input.Metadata.SetThreadID("th-explicit")

	err := agent.Prompt(context.Background(), state)
	if err == nil || !strings.Contains(err.Error(), "恢复 thread th-explicit 失败") {
		t.Fatalf("显式 thread 恢复失败应返回错误，实际 %v", err)
	}
	if len(conn.callsOf(rpcitem.ThreadStart)) != 0 {
		t.Fatal("显式 thread 恢复失败时不应新建 thread")
	}
}

// 未订阅到运行中 turn 的迟到事件（如重启后仍活跃的旧 turn）经 resolver 重建状态后继续处理：
// 审批能下发到用户、动态工具能执行并回包。
func TestUnknownTurnEventUsesResolverAndAnswersRequest(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		switch method {
		case rpcitem.ThreadStart:
			return setResult(result, rpcitem.StartThreadResult{Thread: rpcitem.Thread{ID: "th-1"}})
		case rpcitem.TurnStart:
			return setResult(result, rpcitem.StartTurnResult{
				Turn: rpcitem.Turn{TurnID: "tu-1", RootTurnID: "tu-1"},
			})
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)
	state := newTestMessage()

	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	waitFor(t, func() bool {
		agent.runMu.Lock()
		defer agent.runMu.Unlock()
		return agent.turns[state.SessionID] != nil
	})
	conn.push(string(rpcitem.TurnCompleted), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1",
		"turn": map[string]any{"id": "tu-1", "status": "completed"},
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Prompt 应成功: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未返回")
	}

	// 用历史记录重建的 state 接住未知 turn 事件。
	unknownState := newTestMessage()
	unknownEvents := make(chan *messages.Event, 4)
	unknownState.EventHandler = func(event *messages.Event) { unknownEvents <- event }
	var gotTurnID, gotRunTurnID string
	agent.SetUnknownTurnStateResolver(func(turnID, runTurnID string) *common.AgentMessage {
		gotTurnID, gotRunTurnID = turnID, runTurnID
		return unknownState
	})

	conn.push(string(rpcitem.ItemCommandExecutionRequestApproval), 901, map[string]any{
		"threadId": "th-1", "turnId": "tu-old", "itemId": "call-old",
		"reason": "重启前遗留的审批", "command": []string{"ls"}, "cwd": "/workspace",
	})
	approval := receiveEvent(t, unknownEvents)
	if approval.Type != messages.EventApproval || approval.Message == nil || approval.Message.ApprovalID != 901 {
		t.Fatalf("未知 turn 的审批事件应下发: %+v", approval)
	}
	if gotTurnID != "tu-old" || gotRunTurnID != "tu-old" {
		t.Fatalf("resolver 入参不符: turnID=%q runTurnID=%q", gotTurnID, gotRunTurnID)
	}

	conn.push(string(rpcitem.ItemToolCall), 902, map[string]any{
		"threadId": "th-1", "turnId": "tu-old", "callId": "call-1",
		"namespace": "heldiamorder", "tool": "order_query", "arguments": map[string]any{},
	})
	waitFor(t, func() bool {
		for _, resp := range conn.recordedResponses() {
			if resp.id == 902 {
				return true
			}
		}
		return false
	})
}

func TestPromptResumesThreadAndReturnsTurnError(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		switch method {
		case rpcitem.ThreadResume:
			return setResult(result, rpcitem.StartThreadResult{Thread: rpcitem.Thread{ID: "th-old"}})
		case rpcitem.TurnStart:
			return setResult(result, rpcitem.StartTurnResult{
				Turn: rpcitem.Turn{TurnID: "tu-2", RootTurnID: "tu-2"},
			})
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)
	state := newTestMessage()
	state.Input.Metadata.SetThreadID("th-old")

	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	waitFor(t, func() bool {
		agent.runMu.Lock()
		defer agent.runMu.Unlock()
		return agent.turns[state.SessionID] != nil
	})

	conn.push(string(rpcitem.TurnCompleted), nil, map[string]any{
		"threadId": "th-old", "turnId": "tu-2",
		"turn": map[string]any{
			"id":     "tu-2",
			"status": "failed",
			"error":  map[string]any{"message": "模型超时"},
		},
	})

	select {
	case err := <-done:
		if err == nil || err.Error() != "模型超时" {
			t.Fatalf("turn 失败应返回上游错误，实际 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未返回")
	}

	resumeCalls := conn.callsOf(rpcitem.ThreadResume)
	if len(resumeCalls) != 1 {
		t.Fatalf("应调用一次 thread/resume，实际 %d", len(resumeCalls))
	}
	params, ok := resumeCalls[0].params.(map[string]string)
	if !ok || params["threadId"] != "th-old" {
		t.Fatalf("thread/resume 参数不符: %#v", resumeCalls[0].params)
	}
	if got := state.Input.ThreadID(); got != "th-old" {
		t.Fatalf("恢复的 thread ID 不应被改写，实际 %q", got)
	}
}

// turn 启动失败也要清理本地 thread 订阅与运行态。
func TestPromptTurnStartFailureClearsLocalTurn(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		switch method {
		case rpcitem.ThreadStart:
			return setResult(result, rpcitem.StartThreadResult{Thread: rpcitem.Thread{ID: "th-1"}})
		case rpcitem.TurnStart:
			return errors.New("turn busy")
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)
	state := newTestMessage()

	err := agent.Prompt(context.Background(), state)
	if err == nil || !strings.Contains(err.Error(), "turn start fail") {
		t.Fatalf("turn/start 失败应返回错误，实际 %v", err)
	}
	agent.runMu.Lock()
	turnCount := len(agent.turns)
	agent.runMu.Unlock()
	if turnCount != 0 {
		t.Fatalf("turn/start 失败后不应保留本地 turn，实际 %d", turnCount)
	}
}

// 审批与结构化提问：事件下发、回执回传、serverRequest/resolved 收卡。
func TestPromptApprovalUserInputAndResolved(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		switch method {
		case rpcitem.ThreadStart:
			return setResult(result, rpcitem.StartThreadResult{Thread: rpcitem.Thread{ID: "th-1"}})
		case rpcitem.TurnStart:
			return setResult(result, rpcitem.StartTurnResult{
				Turn: rpcitem.Turn{TurnID: "tu-1", RootTurnID: "tu-1"},
			})
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)
	state := newTestMessage()

	events := make(chan *messages.Event, 8)
	state.EventHandler = func(event *messages.Event) { events <- event }

	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	waitFor(t, func() bool {
		agent.runMu.Lock()
		defer agent.runMu.Unlock()
		return agent.turns[state.SessionID] != nil
	})

	conn.push(string(rpcitem.ItemCommandExecutionRequestApproval), 101, map[string]any{
		"threadId": "th-1", "turnId": "tu-1", "itemId": "call-1",
		"reason": "需要执行", "command": []string{"ls"}, "cwd": "/workspace",
	})
	approvalEvt := receiveEvent(t, events)
	if approvalEvt.Type != messages.EventApproval {
		t.Fatalf("应为审批事件，实际 %s", approvalEvt.Type)
	}
	if approvalEvt.Message == nil || approvalEvt.Message.Approval == nil {
		t.Fatalf("审批事件缺少 Approval 载荷: %+v", approvalEvt.Message)
	}
	if approvalEvt.Message.ApprovalID != 101 ||
		approvalEvt.Message.Approval.Method != string(rpcitem.ItemCommandExecutionRequestApproval) ||
		approvalEvt.Message.Approval.Reason != "需要执行" ||
		approvalEvt.Message.Approval.Cwd != "/workspace" ||
		len(approvalEvt.Message.Approval.Commands) != 1 ||
		approvalEvt.Message.Approval.Commands[0] != "ls" {
		t.Fatalf("审批载荷不符: %+v", approvalEvt.Message.Approval)
	}
	if !strings.Contains(approvalEvt.Message.Content, "ls") {
		t.Fatalf("命令审批正文应包含命令，实际 %q", approvalEvt.Message.Content)
	}

	conn.push(string(rpcitem.ItemToolRequestUserInput), 102, map[string]any{
		"threadId": "th-1", "turnId": "tu-1", "itemId": "ask-1",
		"questions": []map[string]any{{
			"id": "q1", "header": "确认", "question": "是否继续？",
			"options": []map[string]any{{"label": "是", "description": "继续执行"}},
		}},
		"autoResolutionMs": 5000,
	})
	inputEvt := receiveEvent(t, events)
	if inputEvt.Type != messages.EventUserInput || inputEvt.Message == nil || inputEvt.Message.UserInput == nil {
		t.Fatalf("应为结构化提问事件: %+v", inputEvt)
	}
	if inputEvt.Message.UserInput.ID != 102 ||
		len(inputEvt.Message.UserInput.Questions) != 1 ||
		inputEvt.Message.UserInput.Questions[0].Question != "是否继续？" ||
		inputEvt.Message.UserInput.Questions[0].Options[0].Label != "是" ||
		inputEvt.Message.UserInput.AutoResolutionMs != 5000 {
		t.Fatalf("提问载荷不符: %+v", inputEvt.Message.UserInput)
	}

	if err := agent.Approve(101, messages.ApprovalAccept); err != nil {
		t.Fatalf("回传审批失败: %v", err)
	}
	if err := agent.AnswerUserInput(102, map[string][]string{"q1": {"是"}}); err != nil {
		t.Fatalf("回传提问答案失败: %v", err)
	}
	responses := conn.recordedResponses()
	if len(responses) != 2 {
		t.Fatalf("应回传两个响应，实际 %d", len(responses))
	}
	if result, ok := responses[0].result.(*rpcitem.ApprovalResult); !ok || result.Decision != string(messages.ApprovalAccept) {
		t.Fatalf("审批响应不符: %#v", responses[0])
	}
	if result, ok := responses[1].result.(*rpcitem.UserInputResult); !ok ||
		len(result.Answers["q1"].Answers) != 1 || result.Answers["q1"].Answers[0] != "是" {
		t.Fatalf("提问响应不符: %#v", responses[1])
	}

	conn.push(string(rpcitem.ServerRequestResolved), nil, map[string]any{"requestId": 101})
	resolvedEvt := receiveEvent(t, events)
	if resolvedEvt.Type != messages.EventRequestResolved || resolvedEvt.EventID != "101" {
		t.Fatalf("应下发 request_resolved 且 EventID 为请求 ID: %+v", resolvedEvt)
	}

	conn.push(string(rpcitem.TurnCompleted), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1",
		"turn": map[string]any{"id": "tu-1", "status": "completed"},
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Prompt 应成功返回: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未返回")
	}
}

func TestSteerAndCancelRunningTurn(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		switch method {
		case rpcitem.ThreadStart:
			return setResult(result, rpcitem.StartThreadResult{Thread: rpcitem.Thread{ID: "th-1"}})
		case rpcitem.TurnStart:
			return setResult(result, rpcitem.StartTurnResult{
				Turn: rpcitem.Turn{TurnID: "tu-1", RootTurnID: "tu-1"},
			})
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)
	state := newTestMessage()

	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	waitFor(t, func() bool {
		agent.runMu.Lock()
		defer agent.runMu.Unlock()
		return agent.turns[state.SessionID] != nil
	})

	steerState := newTestMessage()
	steerState.SessionID = state.SessionID
	steerState.Input.Content = "补充信息"
	if err := agent.Steer(context.Background(), steerState); err != nil {
		t.Fatalf("Steer 失败: %v", err)
	}
	steerCalls := conn.callsOf(rpcitem.TurnSteer)
	if len(steerCalls) != 1 {
		t.Fatalf("应调用一次 turn/steer，实际 %d", len(steerCalls))
	}
	steerParams, ok := steerCalls[0].params.(rpcitem.TurnSteerParams)
	if !ok || steerParams.ThreadID != "th-1" || steerParams.TurnID != "tu-1" ||
		len(steerParams.Input) != 1 || steerParams.Input[0].Text != "补充信息" {
		t.Fatalf("turn/steer 参数不符: %#v", steerCalls[0].params)
	}

	if err := agent.Cancel(context.Background(), state.SessionID); err != nil {
		t.Fatalf("Cancel 失败: %v", err)
	}
	interruptCalls := conn.callsOf(rpcitem.TurnInterrupt)
	if len(interruptCalls) != 1 {
		t.Fatalf("应调用一次 turn/interrupt，实际 %d", len(interruptCalls))
	}
	interruptParams, ok := interruptCalls[0].params.(rpcitem.TurnInterruptParams)
	if !ok || interruptParams.ThreadID != "th-1" || interruptParams.TurnID != "tu-1" {
		t.Fatalf("turn/interrupt 参数不符: %#v", interruptCalls[0].params)
	}

	conn.push(string(rpcitem.TurnCompleted), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1",
		"turn": map[string]any{"id": "tu-1", "status": "interrupted"},
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("interrupted turn 应正常返回: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未返回")
	}
}

func TestSteerWithoutRunningTurn(t *testing.T) {
	agent := newTestAgent(newTestClient(t, newStubRPC()))
	if err := agent.Steer(context.Background(), newTestMessage()); err == nil {
		t.Fatal("无运行中的 turn 时 Steer 应报错")
	}
	if err := agent.Cancel(context.Background(), "session-1"); err != nil {
		t.Fatalf("无运行中的 turn 时 Cancel 应静默成功: %v", err)
	}
}

func TestBuildInputIncludesSkillsMediaAndLocale(t *testing.T) {
	turn := NewTurn(nil, nil)
	fileMeta := messages.NewMediaMetaData()
	fileMeta.SetFileName("报价汇总.xlsx")
	meta := messages.NewMetaData()
	meta.SetLocale("en-US")
	input := &messages.InputMessage{
		Content: "分析订单进度",
		Skills: []messages.Skill{{
			Name: "order-progress-analysis",
			Path: "/root/.codex/skills/order-progress-analysis/SKILL.md",
		}},
		Media: []messages.Media{
			{Type: messages.MediaTypeImage, URL: "https://example.com/a.png"},
			{Type: messages.MediaTypeImage, URL: "/tmp/b.png"},
			{Type: messages.MediaTypeImage, Base64: "aGVsbG8=", MimeType: "image/png"},
			{Type: messages.MediaTypeFile, URL: "/tmp/报价汇总.xlsx", Metadata: fileMeta},
		},
		Metadata: meta,
	}

	got := (&Agent{}).buildInput(turn, input)
	if len(got) != 7 {
		t.Fatalf("应生成 7 个输入项，实际 %d: %+v", len(got), got)
	}
	if got[0].Type != "skill" || got[0].Name != "order-progress-analysis" {
		t.Fatalf("技能输入项不符: %+v", got[0])
	}
	if got[1].Type != "text" || got[1].Text != "分析订单进度" {
		t.Fatalf("文本输入项不符: %+v", got[1])
	}
	if got[2].Type != "image" || got[2].URL != "https://example.com/a.png" {
		t.Fatalf("远程图片输入项不符: %+v", got[2])
	}
	if got[3].Type != "localImage" || got[3].Path != "/tmp/b.png" {
		t.Fatalf("本地图片输入项不符: %+v", got[3])
	}
	if got[4].Type != "image" || got[4].URL != "data:image/png;base64,aGVsbG8=" {
		t.Fatalf("base64 图片输入项不符: %+v", got[4])
	}
	if got[5].Type != "text" || got[5].Text != rpcitem.FileInputText("报价汇总.xlsx", "/tmp/报价汇总.xlsx") {
		t.Fatalf("文件输入项不符: %+v", got[5])
	}
	if got[6].Type != "text" || got[6].Text != rpcitem.LocaleInputText("en-US", "English") {
		t.Fatalf("语言指令应放在最后一条: %+v", got[6])
	}
}

func TestAgentStopWaitsForActiveTurn(t *testing.T) {
	a := NewAgent(&common.AgentConfig{Name: "codex"})
	if err := a.beginTurn(); err != nil {
		t.Fatalf("登记活跃 turn 失败: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- a.Stop() }()

	select {
	case err := <-done:
		t.Fatalf("活跃 turn 未结束时 Stop 不应返回: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	a.endTurn()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("正常 drain 后 Stop 不应报错: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("活跃 turn 结束后 Stop 应及时返回")
	}

	if err := a.beginTurn(); !errors.Is(err, errAgentStopping) {
		t.Fatalf("Stop 后不应再接收新 turn，实际 %v", err)
	}
}

func TestAgentStopForcesAfterDrainTimeout(t *testing.T) {
	a := NewAgent(&common.AgentConfig{Name: "codex"})
	a.stopDrain = 20 * time.Millisecond
	a.stopForceWait = 20 * time.Millisecond
	if err := a.beginTurn(); err != nil {
		t.Fatalf("登记活跃 turn 失败: %v", err)
	}
	defer a.endTurn()

	start := time.Now()
	err := a.Stop()
	if !errors.Is(err, errAgentStopping) {
		t.Fatalf("超时停止应返回中断错误，实际 %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("超时停止不应长时间阻塞，实际耗时 %s", elapsed)
	}
	select {
	case <-a.stopSignal.Done():
	default:
		t.Fatal("超时停止后应解除 Prompt 的停止等待")
	}
}

func receiveEvent(t *testing.T, events <-chan *messages.Event) *messages.Event {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("等待事件超时")
		return nil
	}
}

// turn 被中断时 Prompt 正常返回，但要在 state 上标记 Interrupted。
func TestPromptMarksInterruptedTurn(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		switch method {
		case rpcitem.ThreadStart:
			return setResult(result, rpcitem.StartThreadResult{Thread: rpcitem.Thread{ID: "th-1"}})
		case rpcitem.TurnStart:
			return setResult(result, rpcitem.StartTurnResult{
				Turn: rpcitem.Turn{TurnID: "tu-1", RootTurnID: "tu-1"},
			})
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)
	state := newTestMessage()

	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	waitFor(t, func() bool {
		agent.runMu.Lock()
		defer agent.runMu.Unlock()
		return agent.turns[state.SessionID] != nil
	})

	conn.push(string(rpcitem.TurnCompleted), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1",
		"turn": map[string]any{"id": "tu-1", "status": "interrupted"},
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("interrupted turn 不应视为失败: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未返回")
	}
	if !state.Interrupted {
		t.Fatal("interrupted turn 应在 state 上标记 Interrupted")
	}
}

func TestPromptRegistersAndExecutesDynamicTool(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		switch method {
		case rpcitem.ThreadStart:
			return setResult(result, rpcitem.StartThreadResult{Thread: rpcitem.Thread{ID: "th-1"}})
		case rpcitem.TurnStart:
			return setResult(result, rpcitem.StartTurnResult{
				Turn: rpcitem.Turn{TurnID: "tu-1", RootTurnID: "tu-1"},
			})
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)

	var gotParams map[string]any
	agent.RegisterTool("order", "订单工具", tools.NewBaseTool("order_query", "查询订单",
		tools.ToolInput{Type: "object"}, func(_ context.Context, params map[string]any) (string, error) {
			gotParams = params
			return "订单正常", nil
		}))

	state := newTestMessage()
	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	waitFor(t, func() bool {
		agent.runMu.Lock()
		defer agent.runMu.Unlock()
		return agent.turns[state.SessionID] != nil
	})

	startCalls := conn.callsOf(rpcitem.ThreadStart)
	startParams, ok := startCalls[0].params.(rpcitem.StartThreadParams)
	if !ok || len(startParams.DynamicTools) != 1 {
		t.Fatalf("thread/start 应带 dynamicTools: %+v", startCalls[0].params)
	}
	dt := startParams.DynamicTools[0]
	if dt.Name != "heldiamorder" || len(dt.Tools) != 1 || dt.Tools[0].Name != "order_query" ||
		dt.Tools[0].InputSchema.Type != "object" {
		t.Fatalf("dynamic tool 描述不符: %+v", dt)
	}

	conn.push(string(rpcitem.ItemToolCall), 501, map[string]any{
		"threadId": "th-1", "turnId": "tu-1", "callId": "call-1",
		"namespace": "heldiamorder", "tool": "order_query", "arguments": map[string]any{"id": "A-1"},
	})
	waitFor(t, func() bool { return len(conn.recordedResponses()) == 1 })
	resp := conn.recordedResponses()[0]
	if resp.id != 501 {
		t.Fatalf("工具响应 ID 不符: %v", resp.id)
	}
	toolResp, ok := resp.result.(*rpcitem.ToolResponse)
	if !ok || !toolResp.Success || len(toolResp.Content) != 1 || toolResp.Content[0].Text != "订单正常" {
		t.Fatalf("工具响应不符: %#v", resp.result)
	}
	if gotParams["id"] != "A-1" {
		t.Fatalf("工具参数不符: %+v", gotParams)
	}

	// 未注册的工具名回失败并列出可用工具
	conn.push(string(rpcitem.ItemToolCall), 502, map[string]any{
		"threadId": "th-1", "turnId": "tu-1", "callId": "call-2",
		"namespace": "heldiamorder", "tool": "missing", "arguments": map[string]any{},
	})
	waitFor(t, func() bool { return len(conn.recordedResponses()) == 2 })
	missingResp, ok := conn.recordedResponses()[1].result.(*rpcitem.ToolResponse)
	if !ok || missingResp.Success || len(missingResp.Content) == 0 ||
		!strings.Contains(missingResp.Content[0].Text, "order_query") {
		t.Fatalf("未知工具响应不符: %#v", conn.recordedResponses()[1].result)
	}

	conn.push(string(rpcitem.TurnCompleted), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1",
		"turn": map[string]any{"id": "tu-1", "status": "completed"},
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Prompt 应成功: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未返回")
	}

}

func TestInspectTurnReadsStatusAndAnswer(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		if method != rpcitem.ThreadResume {
			return nil
		}
		raw := `{"thread":{"id":"th-1","status":{"type":"idle"},"turns":[` +
			`{"id":"run-1","status":"interrupted","items":[{"id":"m1","type":"agentMessage","text":"部分回答"}]}]}}`
		return json.Unmarshal([]byte(raw), result)
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)

	got, err := agent.InspectTurn(context.Background(), "th-1", "run-1")
	if err != nil {
		t.Fatalf("InspectTurn 失败: %v", err)
	}
	if got.Status != "interrupted" || got.Active || got.Answer != "部分回答" {
		t.Fatalf("turn 状态回读不符: %+v", got)
	}
}

func TestReadTurnEventsParsesCompletedItems(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		if method != rpcitem.ThreadTurnsList {
			return nil
		}
		raw := `{"data":[{"id":"run-1","status":"interrupted","itemsView":"full","items":[` +
			`{"id":"m1","type":"agentMessage","text":"完整回答"}]}]}`
		return json.Unmarshal([]byte(raw), result)
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)

	events, err := agent.ReadTurnEvents(context.Background(), "th-1", "run-1")
	if err != nil {
		t.Fatalf("ReadTurnEvents 失败: %v", err)
	}
	if len(events) != 1 || events[0].Type != messages.EventMessageCompleted ||
		events[0].EventID != "m1" || events[0].Message.Content != "完整回答" {
		t.Fatalf("回读事件不符: %+v", events)
	}
	if events[0].Metadata.GetString(messages.MetaDataRawEventType) != string(EventTypeNotification) ||
		events[0].Metadata.GetString(messages.MetaDataRawEventMethod) != string(rpcitem.ItemCompleted) ||
		events[0].Metadata.GetString(messages.MetaDataTurnID) != "run-1" ||
		events[0].Metadata.GetString(messages.MetaDataThreadID) != "th-1" ||
		events[0].Metadata.GetString(messages.MetaDataRawData) == "" {
		t.Fatalf("回读事件应携带原始事件语义: %+v", events[0].Metadata)
	}
}

func TestPromptRecoveryLink(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		switch method {
		case rpcitem.ThreadStart:
			return setResult(result, rpcitem.StartThreadResult{Thread: rpcitem.Thread{ID: "th-1"}})
		case rpcitem.TurnStart:
			return setResult(result, rpcitem.StartTurnResult{
				Turn: rpcitem.Turn{TurnID: "tu-1", RootTurnID: "logical-1"},
			})
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)
	state := newTestMessage()
	state.Input.Metadata.SetValue(messages.MetaDataRecoveryTurnID, "logical-1")

	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	waitFor(t, func() bool {
		agent.runMu.Lock()
		defer agent.runMu.Unlock()
		return agent.turns[state.SessionID] != nil
	})

	turnCalls := conn.callsOf(rpcitem.TurnStart)
	turnParams, ok := turnCalls[0].params.(rpcitem.StartTurnParams)
	if !ok || turnParams.ParentTurnID != "logical-1" || turnParams.RootTurnID != "logical-1" {
		t.Fatalf("恢复续跑应携带 ParentTurnID/RootTurnID: %+v", turnCalls[0].params)
	}

	conn.push(string(rpcitem.TurnCompleted), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1",
		"turn": map[string]any{"id": "tu-1", "status": "completed"},
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Prompt 应成功: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未返回")
	}
	if got := state.Input.Metadata.GetString(messages.MetaDataRootTurnID); got != "logical-1" {
		t.Fatalf("恢复续跑应保留逻辑 TurnID，实际 %q", got)
	}
	if got := state.Input.Metadata.GetString(messages.MetaDataTurnID); got != "tu-1" {
		t.Fatalf("恢复续跑应记录新的 RunTurnID，实际 %q", got)
	}
}

func TestClientEventForwardsAllRawCodexEvents(t *testing.T) {
	agent := NewAgent(&common.AgentConfig{Name: "codex"})
	var mu sync.Mutex
	var raw []*common.RawEvent
	agent.SetRawEventHandler(func(ev *common.RawEvent) {
		mu.Lock()
		raw = append(raw, ev)
		mu.Unlock()
	})

	agent.runMu.Lock()
	agent.turnRoots["run-1"] = "turn-1"
	agent.runMu.Unlock()

	agent.clientEvent(&clientEvent{
		Type: EventTypeNotification, Method: string(rpcitem.ItemStarted), ThreadID: "th-1", TurnID: "run-1",
		RawData: json.RawMessage(`{"threadId":"th-1","turnId":"run-1","item":{"id":"item-1","type":"agentMessage","text":""}}`),
	})
	agent.clientEvent(&clientEvent{
		Type: EventTypeNotification, Method: string(rpcitem.ItemPlanDelta), ThreadID: "th-1", TurnID: "run-1",
		RawData: json.RawMessage(`{"threadId":"th-1","turnId":"run-1","delta":"x"}`),
	})
	agent.clientEvent(&clientEvent{
		Type: EventTypeNotification, Method: string(rpcitem.TurnStarted), ThreadID: "th-2", TurnID: "run-2",
		RawData: json.RawMessage(`{"threadId":"th-2","turn":{"id":"run-2","rootTurnId":"logical-2"}}`),
	})
	agent.clientEvent(&clientEvent{
		Type: EventTypeNotification, Method: string(rpcitem.ItemStarted), ThreadID: "th-2", TurnID: "run-2",
		RawData: json.RawMessage(`{"threadId":"th-2","turnId":"run-2","item":{"id":"item-2","type":"reasoning","summary":[]}}`),
	})
	agent.clientEvent(&clientEvent{
		Method:  string(rpcitem.NotificationMethodError),
		RawData: json.RawMessage(`{"error":{"message":"boom"}}`),
	})
	// server/request/resolved 与旧版一样不落库
	agent.clientEvent(&clientEvent{
		Method:  string(rpcitem.ServerRequestResolved),
		RawData: json.RawMessage(`{"requestId":"req-1"}`),
	})

	mu.Lock()
	got := append([]*common.RawEvent(nil), raw...)
	mu.Unlock()
	if len(got) != 5 {
		t.Fatalf("应上送 5 条原始事件（resolved 不落库），实际 %d", len(got))
	}
	if got[0].TurnID != "turn-1" || got[0].RunTurnID != "run-1" || got[0].ItemID != "item-1" ||
		got[0].Method != string(rpcitem.ItemStarted) || got[0].Type != string(EventTypeNotification) {
		t.Fatalf("item 原始事件不符: %+v", got[0])
	}
	if got[1].Method != string(rpcitem.ItemPlanDelta) || got[1].TurnID != "turn-1" ||
		got[1].RunTurnID != "run-1" || got[1].ItemID != "" {
		t.Fatalf("未映射的 delta 事件也应上送: %+v", got[1])
	}
	if got[2].Method != string(rpcitem.TurnStarted) || got[2].TurnID != "logical-2" || got[2].RunTurnID != "run-2" {
		t.Fatalf("turn/started 应从 payload 补全逻辑 TurnID: %+v", got[2])
	}
	if got[3].Method != string(rpcitem.ItemStarted) || got[3].TurnID != "logical-2" ||
		got[3].RunTurnID != "run-2" || got[3].ItemID != "item-2" {
		t.Fatalf("后续事件应复用 run→root 映射: %+v", got[3])
	}
	if got[4].Method != string(rpcitem.NotificationMethodError) || got[4].Type != "" ||
		got[4].ThreadID != "" || got[4].TurnID != "" {
		t.Fatalf("error 通知原始事件不符: %+v", got[4])
	}
}

func TestDynamicToolDoesNotBlockReadLoop(t *testing.T) {
	conn := newStubRPC()
	conn.onCall = func(ctx context.Context, method rpcitem.ClientRequestMethod, params, result any) error {
		switch method {
		case rpcitem.ThreadStart:
			return setResult(result, rpcitem.StartThreadResult{Thread: rpcitem.Thread{ID: "th-1"}})
		case rpcitem.TurnStart:
			return setResult(result, rpcitem.StartTurnResult{
				Turn: rpcitem.Turn{TurnID: "tu-1", RootTurnID: "tu-1"},
			})
		}
		return nil
	}
	c := newTestClient(t, conn)
	agent := newTestAgent(c)

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	agent.RegisterTool("order", "订单工具", tools.NewBaseTool("slow", "慢工具",
		tools.ToolInput{Type: "object"}, func(_ context.Context, _ map[string]any) (string, error) {
			close(started)
			<-release
			return "ok", nil
		}))

	state := newTestMessage()
	var mu sync.Mutex
	deltas := 0
	state.EventHandler = func(event *messages.Event) {
		if event.Type == messages.EventMessageDelta {
			mu.Lock()
			deltas++
			mu.Unlock()
		}
	}

	done := make(chan error, 1)
	go func() { done <- agent.Prompt(context.Background(), state) }()
	waitFor(t, func() bool {
		agent.runMu.Lock()
		defer agent.runMu.Unlock()
		return agent.turns[state.SessionID] != nil
	})

	conn.push(string(rpcitem.ItemToolCall), 601, map[string]any{
		"threadId": "th-1", "turnId": "tu-1", "callId": "call-1",
		"namespace": "heldiamorder", "tool": "slow", "arguments": map[string]any{},
	})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("动态工具未开始执行")
	}

	// 工具阻塞期间，同一 agent 的文本增量必须照常送达（读循环没有被占住）
	conn.push(string(rpcitem.ItemAgentMessageDelta), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1", "itemId": "item-1", "delta": "还在跑",
	})
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return deltas > 0
	})

	unblock()
	waitFor(t, func() bool { return len(conn.recordedResponses()) == 1 })

	conn.push(string(rpcitem.TurnCompleted), nil, map[string]any{
		"threadId": "th-1", "turnId": "tu-1",
		"turn": map[string]any{"id": "tu-1", "status": "completed"},
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Prompt 应成功返回: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Prompt 未在 turn/completed 后返回")
	}
}

func TestRequestBelongsToSession(t *testing.T) {
	agent := newTestAgent(newTestClient(t, newStubRPC()))
	state := newTestMessage()
	agent.setPending(101, state)

	if !agent.RequestBelongsTo(101, state.SessionID) {
		t.Fatal("本会话的挂起请求应匹配")
	}
	if agent.RequestBelongsTo(101, "other-session") {
		t.Fatal("跨会话的挂起请求不应匹配")
	}
	if agent.RequestBelongsTo(202, state.SessionID) {
		t.Fatal("不存在的请求不应匹配")
	}
}
