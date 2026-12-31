package agents

import (
	"context"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// Extension 是 Manager 的扩展窗口集合。
//
// Manager 自身只负责核心编排：agent 注册、入站消息调度、Prompt 执行与事件发布；
// 会话存储、历史注入、事件补充等具体逻辑都通过实现本接口挂到下面的窗口上，
// 多个扩展按注册顺序依次调用。典型用法：
//   - sessionDB：BeforePrompt 读取会话绑定的 thread_id / 保存会话与请求，
//     SupplementEvent 落事件与用量，AfterPrompt 落 turn 与 thread，OnCancel 标记 interrupted；
//   - history：BeforePrompt 判断本轮是否新 thread，把历史摘要注入 state.Input；
//   - 事件补充：SupplementEvent 补充/改写事件（如路径映射、非交互渠道自动应答 user_input），
//     AfterPrompt 通过 state.EventHandler 补发缺失事件。
//
// 所有方法都是可选的：嵌入 BaseExtension 后只覆盖关心的窗口即可。
// 扩展会被多个会话的 worker 并发调用，实现需要自行保证并发安全。
type Extension interface {
	// HandleInput 入站消息窗口：消息进入调度前调用。
	// 返回 true 表示消息已被消费（如数字分身分流），不再进入常规 agent 流程；
	// 也可以在这里按绑定关系改写 msg.AgentName 后返回 false。
	HandleInput(ctx context.Context, msg *messages.InputMessage) bool

	// BeforePrompt 轮次准备窗口：调用 Agent.Prompt 前执行。
	// 可以在这里做会话落库、读取会话绑定的 thread（写入 Input 元数据的 thread_id）、
	// 注入历史摘要、转换入站媒体路径等；直接修改 state.Input 会影响本轮输入。
	// 返回错误会中止本轮，并下发错误事件。
	BeforePrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent) error

	// SupplementEvent 事件补充窗口：Agent 产生的每个事件发布到总线前执行。
	// 可原地补充或改写事件（如补充元数据、转换展示形态）；不需要的事件也可直接丢弃语义，
	// 但不推荐在窗口内同步调用 state.EventHandler，避免递归下发。
	SupplementEvent(ctx context.Context, state *common.AgentMessage, agent common.IAgent, event *messages.Event)

	// AfterPrompt 轮次收尾窗口：Agent.Prompt 返回后执行，err 为 Prompt 的返回值。
	// 可以做 turn/thread 落库、清理等；此时 state.EventHandler 仍可用，通过它下发的事件
	// 会走完整的事件补充与发布链路（事件补充扩展可在此补发缺失事件）。
	AfterPrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent, err error)

	// OnCancel 取消窗口：Agent.Cancel 成功后执行，可用于把运行中的轮次标记为 interrupted。
	OnCancel(ctx context.Context, state *common.AgentMessage, agent common.IAgent)
}

// RawEventRecorder 由负责原始协议事件落库的扩展实现。
// Manager 会把 agent 上报的原始事件按扩展注册顺序分发给这些扩展。
type RawEventRecorder interface {
	RecordRawEvent(event *common.RawEvent)
}

// UnknownTurnStateProvider 由能从历史记录重建非运行中轮次状态的扩展实现。
// codex.Agent 收到无法路由到运行中 turn 的 thread 事件时，经 Manager 调用它拿回 state。
type UnknownTurnStateProvider interface {
	ResolveUnknownTurnState(turnID, runTurnID string) *common.AgentMessage
}

// ThreadBoundObserver 由需要在确定本轮 thread 后立即处理的扩展实现（如会话扩展落库 thread）。
// 它在 Agent 确定 thread、发起 turn 之前由 Manager 调用，保证本轮内的 MCP 工具能按 threadId 反查会话用户。
type ThreadBoundObserver interface {
	ThreadBound(ctx context.Context, state *common.AgentMessage, agent common.IAgent, threadID string)
}

// Background 是扩展可选的后台生命周期窗口（如会话恢复扫描）。
//
// Manager.Start 时调用 Start 启动后台任务；Manager.Stop 时先调用 BeginStop
// 停止接收新任务（不等待），等各 Agent.Stop 收口后再调用 Wait。
type Background interface {
	Start(ctx context.Context) error
	BeginStop()
	Wait()
}

// BaseExtension 提供 Extension 的默认空实现，扩展嵌入它后只需覆盖关心的窗口。
type BaseExtension struct{}

func (BaseExtension) HandleInput(context.Context, *messages.InputMessage) bool { return false }

func (BaseExtension) BeforePrompt(context.Context, *common.AgentMessage, common.IAgent) error {
	return nil
}

func (BaseExtension) SupplementEvent(context.Context, *common.AgentMessage, common.IAgent, *messages.Event) {
}

func (BaseExtension) AfterPrompt(context.Context, *common.AgentMessage, common.IAgent, error) {}

func (BaseExtension) OnCancel(context.Context, *common.AgentMessage, common.IAgent) {}

// ExtensionFuncs 用函数字段组合扩展窗口，未设置的窗口使用空实现。
// 适合接线简单扩展，例如直接挂 delegation.Layer 的 Handle：
//
//	agents.WithExtension(&agents.ExtensionFuncs{HandleInputFn: layer.Handle})
type ExtensionFuncs struct {
	HandleInputFn  func(ctx context.Context, msg *messages.InputMessage) bool
	BeforePromptFn func(ctx context.Context, state *common.AgentMessage, agent common.IAgent) error
	SupplementFn   func(ctx context.Context, state *common.AgentMessage, agent common.IAgent, event *messages.Event)
	AfterPromptFn  func(ctx context.Context, state *common.AgentMessage, agent common.IAgent, err error)
	CancelFn       func(ctx context.Context, state *common.AgentMessage, agent common.IAgent)
}

func (e *ExtensionFuncs) HandleInput(ctx context.Context, msg *messages.InputMessage) bool {
	return e.HandleInputFn != nil && e.HandleInputFn(ctx, msg)
}

func (e *ExtensionFuncs) BeforePrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent) error {
	if e.BeforePromptFn != nil {
		return e.BeforePromptFn(ctx, state, agent)
	}
	return nil
}

func (e *ExtensionFuncs) SupplementEvent(ctx context.Context, state *common.AgentMessage, agent common.IAgent, event *messages.Event) {
	if e.SupplementFn != nil {
		e.SupplementFn(ctx, state, agent, event)
	}
}

func (e *ExtensionFuncs) AfterPrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent, err error) {
	if e.AfterPromptFn != nil {
		e.AfterPromptFn(ctx, state, agent, err)
	}
}

func (e *ExtensionFuncs) OnCancel(ctx context.Context, state *common.AgentMessage, agent common.IAgent) {
	if e.CancelFn != nil {
		e.CancelFn(ctx, state, agent)
	}
}
