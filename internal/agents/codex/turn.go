package codex

import (
	"context"
	"fmt"
	"strings"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
)

type TurnStartOptions = func(params *rpcitem.StartTurnParams)

// TurnStartWithApprovalPolicy 设置审批权限
func TurnStartWithApprovalPolicy(policy rpcitem.ApprovalPolicy) TurnStartOptions {
	return func(params *rpcitem.StartTurnParams) {
		params.ApprovalPolicy = policy
	}
}

func TurnStartWithSandboxPolicy(policy rpcitem.SandboxPolicy) TurnStartOptions {
	return func(params *rpcitem.StartTurnParams) {
		params.SandboxPolicy = &policy
	}
}

// TurnStartWithRecoveryLink 把恢复 turn 挂回原始逻辑轮次。
// app-server 会为恢复执行生成新的 turn ID，但 rootTurnId 保持原值，
// 数据库因此可以用 TurnID 表示逻辑对话、RunTurnID 表示本次实际运行。
func TurnStartWithRecoveryLink(parentTurnID, rootTurnID string) TurnStartOptions {
	return func(params *rpcitem.StartTurnParams) {
		params.ParentTurnID = parentTurnID
		params.RootTurnID = rootTurnID
	}
}

type Turn struct {
	client *client
	thread *Thread
	turnID string
	// rootTurnID 是逻辑对话 ID；首次运行等于 turnID，恢复运行后仍指向原 turn。
	rootTurnID string
	event      clientEventHandler
}

// NewTurn 创建一个turn
func NewTurn(client *client, thread *Thread) *Turn {
	return &Turn{client: client, thread: thread}
}

func NewTurnWithID(thread *Thread, turnID string) (*Turn, error) {
	if thread == nil {
		return nil, fmt.Errorf("thread cannot be nil")
	}
	return &Turn{client: thread.client, thread: thread, turnID: turnID}, nil
}

func (t *Turn) ThreadID() string {
	return t.thread.threadID
}

func (t *Turn) TurnID() string {
	return t.turnID
}

func (t *Turn) RootTurnID() string {
	return t.rootTurnID
}

// BuildInputWithText 文本输入
func (t *Turn) BuildInputWithText(text string, inputs ...rpcitem.InputItem) []rpcitem.InputItem {
	input := rpcitem.InputItem{
		Type: "text",
		Text: text,
	}
	return append(inputs, input)
}

// BuildInputWithImage 远程图片输入
func (t *Turn) BuildInputWithImage(url string, inputs ...rpcitem.InputItem) []rpcitem.InputItem {
	input := rpcitem.InputItem{
		Type: "image",
		URL:  url,
	}
	return append(inputs, input)
}

// BuildInputWithLocalImage 本地图片输入
func (t *Turn) BuildInputWithLocalImage(path string, inputs ...rpcitem.InputItem) []rpcitem.InputItem {
	input := rpcitem.InputItem{
		Type: "localImage",
		Path: path,
	}
	return append(inputs, input)
}

// BuildInputWithSkill 指定本轮使用的技能
func (t *Turn) BuildInputWithSkill(name, path string, inputs ...rpcitem.InputItem) []rpcitem.InputItem {
	input := rpcitem.InputItem{
		Type: "skill",
		Name: name,
		Path: path,
	}
	return append(inputs, input)
}

// Start 启动一个turn
func (t *Turn) Start(ctx context.Context, input []rpcitem.InputItem, options ...TurnStartOptions) error {
	params := rpcitem.StartTurnParams{
		ThreadID: t.thread.threadID,
		Input:    input,
	}
	for _, option := range options {
		option(&params)
	}

	var res rpcitem.StartTurnResult
	err := t.client.Call(ctx, rpcitem.TurnStart, params, &res)
	if err != nil {
		return err
	}
	t.turnID = res.Turn.TurnID
	t.rootTurnID = res.Turn.RootTurnID
	if t.rootTurnID == "" {
		t.rootTurnID = t.turnID
	}
	t.thread.SubScribeEvent(t.turnID, t.eventHandler)
	return nil
}

// Interrupt 停止中断一个turn
func (t *Turn) Interrupt(ctx context.Context) error {
	params := rpcitem.TurnInterruptParams{
		ThreadID: t.thread.threadID,
		TurnID:   t.turnID,
	}
	err := t.client.Call(ctx, rpcitem.TurnInterrupt, params, nil)
	if err != nil {
		return err
	}
	return nil
}

// Steer 添加额外的用户信息给当前的运行的trun
func (t *Turn) Steer(ctx context.Context, input []rpcitem.InputItem) error {
	params := rpcitem.TurnSteerParams{
		ThreadID: t.thread.threadID,
		TurnID:   t.turnID,
		Input:    input,
	}
	err := t.client.Call(ctx, rpcitem.TurnSteer, params, nil)
	if err != nil {
		return err
	}
	return nil
}

// RegisterEventHandler 注册事件处理
func (t *Turn) RegisterEventHandler(handler clientEventHandler) {
	t.event = handler
}

func (t *Turn) eventHandler(event *clientEvent) {
	if t.event != nil {
		t.event(event)
		return
	}
	switch event.Method {
	// 1. 节点状态更新（捕获思考开始、工具调用开始）
	case string(rpcitem.ItemCompleted):
		itemEvt, err := event.To[rpcitem.ItemLifecycleEvent]()
		if err != nil {
			fmt.Printf("item lifecycle event error: %v\n", err)
			return
		}
		item := itemEvt.Item
		switch item.Type {
		case rpcitem.Reasoning:
			fmt.Printf("🤔 [Agent 思考结果] %s \n", strings.Join(item.ReasoningItemDetail.Summary, "\n"))
		case rpcitem.AgentMessage:
			fmt.Printf("😊 [Agent 回答] %s\n", item.AgentMessageItemDetail.Text)
		case rpcitem.CommandExecution:
			fmt.Printf("✅ [工具执行完毕] %s \n", item.CommandExecutionItemDetail.AggregatedOutput)
		default:
			fmt.Printf("⚠️ [%s completed] => %s \n", item.Type, event.RawData.String())
		}
		// 1. 节点状态更新（捕获思考开始、工具调用开始）
	case string(rpcitem.ItemStarted):
		itemEvt, err := event.To[rpcitem.ItemLifecycleEvent]()
		if err != nil {
			fmt.Printf("item lifecycle event error: %v\n", err)
			return
		}
		item := itemEvt.Item
		switch item.Type {
		case rpcitem.Reasoning:
			fmt.Printf("\n🤔 [Agent 思考中...]\n")
		case rpcitem.CommandExecution, rpcitem.WebSearch:
			fmt.Printf("\n🛠️ [执行工具/Shell]: %s\n", item.Command)
		case rpcitem.DynamicToolCall:
			fmt.Printf("\n[动态工具调用]: %s\n", item.ID)
		default:
			fmt.Printf("⚠️ [%s started] => %s \n", item.Type, event.RawData.String())
		}
	case string(rpcitem.ItemReasoningSummaryTextDelta), string(rpcitem.ItemReasoningTextDelta), string(rpcitem.ItemAgentMessageDelta):
		itemEvt, err := event.To[rpcitem.TextDeltaEvent]()
		if err != nil {
			fmt.Printf("item lifecycle event error: %v\n", err)
			return
		}
		fmt.Printf("%s", itemEvt.Delta)
	case string(rpcitem.ThreadTokenUsageUpdated):
		itemEvt, err := event.To[rpcitem.TokenUsageNotification]()
		if err != nil {
			fmt.Printf("item lifecycle event error: %v\n", err)
			return
		}
		fmt.Printf("\n\n🎉 [Turn token消耗统计] Total Tokens: %d,Last Tokens: %d\n",
			itemEvt.TokenUsage.Total.TotalTokens, itemEvt.TokenUsage.Last.TotalTokens)
	}
}
