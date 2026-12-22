// Package bridge 把消息总线上的 agent 事件转换为 ws 信封并按会话分发。
//
// 订阅与投递必须串行且非阻塞：总线 fanout 会阻塞推送，一旦卡住会拖慢整个事件分发。
package bridge

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/kinwyb/buibuiCodex/core/bus"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// Dispatcher 按会话投递信封，由 conn.Hub 实现
type Dispatcher interface {
	Dispatch(sessionID string, env *protocol.Envelope) int
}

// Options 桥接参数
type Options struct {
	Bus        *bus.MessageBus
	Dispatcher Dispatcher
	Channel    string // 需要转发的来源渠道
	ForwardAll bool   // 是否转发所有渠道的事件
	Logger     *slog.Logger
	// Coalesce 增量帧合并（delta_coalescer.go）：把同一片段的连续 delta 攒成更大的增量帧，
	// 只降帧数不升带宽。Enabled 为 false 时逐帧直发，与改造前完全一致。
	Coalesce CoalesceConfig
}

// Bridge 事件总线到 ws 连接的转换器
type Bridge struct {
	opts Options

	mu     sync.Mutex
	sub    *bus.EventSubscription
	closed bool

	// coalescer 增量帧合并；所有下行事件都从它过一道（见 delta_coalescer.go）
	coalescer *deltaCoalescer
}

// New 创建桥接器
func New(opts Options) *Bridge {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	b := &Bridge{opts: opts}
	coalesce := opts.Coalesce
	coalesce.Logger = opts.Logger
	// 出口是 b.send：合并后的帧与关键帧共用同一条 convert + dispatch 路径
	b.coalescer = newDeltaCoalescer(coalesce, b.send)
	return b
}

// Run 订阅事件总线并持续转发，直到 ctx 结束或订阅被关闭
// Run 订阅事件总线并持续转发，直到 ctx 结束或订阅被关闭。
//
// 必须保证退出时一定注销订阅：总线 fanout 是单协程顺序 push 且不带超时，
// 若订阅残留且无人消费，队列写满后会阻塞整个 fanout，连带拖死其他渠道。
func (b *Bridge) Run(ctx context.Context) {
	defer b.Close()
	defer func() {
		if r := recover(); r != nil {
			b.opts.Logger.Error("websocket bridge panic recovered", "error", r)
		}
	}()

	if b.opts.Bus == nil {
		b.opts.Logger.Error("websocket bridge: message bus is required")
		return
	}
	sub, err := b.opts.Bus.SubscribeEvent()
	if err != nil {
		b.opts.Logger.Error("websocket subscribe events failed", "error", err)
		return
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		sub.Close()
		return
	}
	b.sub = sub
	b.mu.Unlock()
	b.coalescer.Start(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-sub.Channel:
			if !ok {
				return
			}
			b.forward(event)
		}
	}
}

// Close 释放总线订阅，可重复调用
func (b *Bridge) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	if b.sub != nil {
		b.sub.Close()
		b.sub = nil
	}
	// 窗口里的增量尽力落地，别把一轮回答的尾巴留在内存里
	b.coalescer.Close()
}

// forward 过滤来源渠道后转发单个事件。
// 单条消息处理异常不应中断整条转发链路。
func (b *Bridge) forward(event *messages.Event) {
	defer func() {
		if r := recover(); r != nil {
			b.opts.Logger.Error("websocket forward panic recovered", "error", r)
		}
	}()

	if event == nil {
		return
	}
	if !b.accept(channelOf(event)) {
		return
	}
	// 交给合并器：文本增量进窗口，其余事件先落地积压再直发（delta_coalescer.go）
	b.coalescer.Push(event)
}

// send 事件 → 信封 → 按会话投递。bridge 唯一的出口，合并后的增量帧也走这里，
// 因此必须保持非阻塞（入队即返回），见 README §8.3。
func (b *Bridge) send(event *messages.Event) {
	env := b.convert(event)
	if env == nil {
		return
	}
	if b.opts.Dispatcher != nil {
		b.opts.Dispatcher.Dispatch(event.SessionID(), env)
	}
}

// accept 只转发由 ws 渠道产生的会话事件，避免其他渠道的回复串到 Web 端
func (b *Bridge) accept(channel string) bool {
	if b.opts.ForwardAll {
		return true
	}
	return channel == b.opts.Channel
}

// convert 把 messages.Event 转换为对前端友好的信封，不直接暴露内部字段
func (b *Bridge) convert(event *messages.Event) *protocol.Envelope {
	env := protocol.NewEnvelope(protocol.KindAgent, string(event.Type)).
		WithSession(event.SessionID(), event.ReqID).
		WithEventID(event.EventID).
		WithChunk(event.ChunkIndex)

	data := &protocol.AgentData{
		Event: string(event.Type),
		Agent: agentOf(event),
	}
	if event.Delegation != nil && event.Delegation.Origin != nil {
		data.Source = &protocol.TaskSourceData{
			Channel:   event.Delegation.Origin.Channel,
			AccountID: event.Delegation.Origin.AccountID,
		}
	}

	if msg := event.Message; msg != nil {
		data.Role = string(msg.Role)
		data.Content = msg.Content
		data.Reasoning = msg.ReasoningContent
		data.ToolCalls = msg.ToolCalls
		data.Media = msg.Media
		// Delta 决定前端是追加还是覆盖，必须与内容语义严格对应：
		// 上游 delta 事件带 IsDetla=true；completed 事件类型不属于增量，
		// 其 Content 是 item 的完整文本，因此 Delta=false 触发前端覆盖收敛。
		data.Delta = msg.IsDetla || protocol.IsDelta(protocol.KindAgent, string(event.Type))
		if msg.ApprovalID != nil || msg.Approval != nil {
			approval := &protocol.ApprovalData{Content: msg.Content}
			if msg.ApprovalID != nil {
				approval.ID = fmt.Sprint(msg.ApprovalID)
			}
			if msg.Approval != nil {
				approval.Method = msg.Approval.Method
				approval.Reason = msg.Approval.Reason
				approval.Commands = msg.Approval.Commands
				approval.Cwd = msg.Approval.Cwd
				approval.Extra = msg.Approval.Extra
				if ui := msg.Approval.UIAction; ui != nil {
					approval.UIAction = &protocol.ApprovalUIActionData{
						ActionID: ui.ActionID,
						View:     ui.View,
						Title:    ui.Title,
						Summary:  ui.Summary,
						Danger:   ui.Danger,
						Target:   ui.Target,
					}
				}
			}
			data.Approval = approval
		}
		if msg.UserInput != nil {
			data.UserInput = &protocol.UserInputData{
				ID:               fmt.Sprint(msg.UserInput.ID),
				Questions:        msg.UserInput.Questions,
				AutoResolutionMs: msg.UserInput.AutoResolutionMs,
			}
		}
	} else {
		data.Delta = protocol.IsDelta(protocol.KindAgent, string(event.Type))
	}

	if event.Type == messages.EventError {
		message := "agent 执行失败"
		if data.Content != "" {
			message = data.Content
		}
		data.Error = &protocol.ErrorBody{Code: "agent_error", Message: message}
	}
	if event.Usage != nil {
		// token 计数与文本无关，单独透出：前端把它挂在用量面板上，
		// 不参与正文的追加/覆盖（见 protocol.AgentData 的渲染语义）。
		data.Usage = event.Usage
	}
	if meta := event.Metadata.Map(); len(meta) > 0 {
		data.Meta = meta
	}

	return env.WithData(data)
}

// agentOf 从事件元数据中提取 agent 名称
func agentOf(event *messages.Event) string {
	if event == nil || event.Metadata == nil {
		return ""
	}
	for _, key := range []string{"agent", "agentName", "agent_name"} {
		if v := event.Metadata.GetString(key); v != "" {
			return v
		}
	}
	return ""
}

// channelOf 取事件的来源渠道。
func channelOf(event *messages.Event) string {
	if event == nil || event.Sender == nil {
		return ""
	}
	return event.Sender.Channel
}
