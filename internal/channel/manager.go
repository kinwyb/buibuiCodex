package channel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/kinwyb/buibuiCodex/internal/channel/base"
	"github.com/kinwyb/buibuiCodex/internal/channel/config"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// Manager 通道管理器
type Manager struct {
	channels map[string]base.IChannel // 通道实例名称 -> Channel
	bindings *ThreadBindingService    // 会话到通道的显式绑定
	bus      *common.MessageBus

	events common.EventSubscriber
	// outWorker 出站分发：按会话串行、跨会话并行，慢渠道不会拖住其他渠道。
	outWorker *common.Worker[*messages.Event]
	mu        sync.RWMutex
}

// NewManager 创建通道管理器
func NewManager(msgBus *common.MessageBus) *Manager {
	return &Manager{
		channels: make(map[string]base.IChannel),
		bindings: NewThreadBindingService(),
		bus:      msgBus,
	}
}

// Register 注册通道
func (m *Manager) Register(ch base.IChannel) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	channelName := ch.Name()
	if _, ok := m.channels[channelName]; ok {
		return fmt.Errorf("channel %s already registered", channelName)
	}

	if err := m.bus.RegisterSyncEventHandler(channelName, ch.HandleRequest); err != nil {
		return err
	}
	m.channels[channelName] = ch
	return nil
}

// RegisterWithType 使用指定类型注册通道（支持多账号同类型）
//func (m *Manager) RegisterWithType(ch base.IChannel, name string) error {
//	m.mu.Lock()
//	defer m.mu.Unlock()
//
//	if _, ok := m.channels[name]; ok {
//		return fmt.Errorf("channel %s already registered", name)
//	}
//
//	m.channels[name] = ch
//	m.bus.RegisterSyncEventHandler(string(name), ch.HandleRequest)
//	return nil
//}

// Unregister 取消注册通道
func (m *Manager) Unregister(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	ch, ok := m.channels[name]
	if !ok {
		return fmt.Errorf("channel %s not found", name)
	}

	// 停止通道
	if ch.IsRunning() {
		ch.Stop()
	}

	m.bus.RemoveSyncEventHandler(name)

	delete(m.channels, name)
	return nil
}

// Get 获取通道
func (m *Manager) Get(name string) (base.IChannel, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ch, ok := m.channels[name]
	return ch, ok
}

// List 列出所有通道名称
func (m *Manager) List() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	names := make([]string, 0, len(m.channels))
	for name := range m.channels {
		names = append(names, name)
	}
	return names
}

// StartAll 启动所有通道
func (m *Manager) StartAll(ctx context.Context) error {
	m.mu.RLock()
	channels := make([]base.IChannel, 0, len(m.channels))
	for _, ch := range m.channels {
		channels = append(channels, ch)
	}
	m.mu.RUnlock()

	for _, ch := range channels {
		if err := ch.Start(ctx); err != nil {
			slog.Error("failed to start channel", "channel", ch.TypeName(), "err", err)
			return fmt.Errorf("failed to start channel %s: %w", ch.TypeName(), err)
		}
	}

	// 启动消息分发
	if err := m.startDispatchers(ctx); err != nil {
		return err
	}

	return nil
}

// StopAll 停止所有通道
func (m *Manager) StopAll() error {
	// 先停出站队列：Worker 回调里会 Get 通道，必须解锁后再等它退出。
	m.mu.Lock()
	if m.events != nil {
		m.events.Close()
		m.events = nil
	}
	worker := m.outWorker
	m.outWorker = nil
	m.mu.Unlock()
	if worker != nil {
		worker.Close(false)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// 停止所有通道
	for name, ch := range m.channels {
		if ch.IsRunning() {
			if err := ch.Stop(); err != nil {
				slog.Error("failed to stop channel", "channel", ch.TypeName(), "err", err)
				return fmt.Errorf("failed to stop channel %s: %w", name, err)
			}
		}
	}

	return nil
}

// startDispatchers 启动消息分发器
func (m *Manager) startDispatchers(ctx context.Context) error {
	// 订阅出站消息（订阅所有）
	outSub, err := m.bus.SubEvent()
	if err != nil {
		return err
	}
	workers := len(m.List())
	if workers < 2 {
		workers = 2
	}
	worker := common.NewWorker[*messages.Event](func(event *messages.Event) {
		m.deliverEvent(ctx, event)
	})
	m.mu.Lock()
	m.events = outSub
	m.outWorker = worker
	m.mu.Unlock()
	worker.Start(workers, 0)

	// 启动分发 goroutine（订阅与 worker 都按值传入，避免 StopAll 清空字段时竞争）
	go m.dispatchEvent(ctx, outSub, worker)
	return nil
}

// dispatchEvent 把总线事件分发给按会话串行的出站队列
func (m *Manager) dispatchEvent(ctx context.Context, sub common.EventSubscriber, worker *common.Worker[*messages.Event]) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("Recovered in dispatchEvent", "error", r)
			go m.dispatchEvent(ctx, sub, worker)
		}
	}()
	for {
		msg, ok := sub.Consume(ctx)
		if !ok {
			return
		}
		// slog.Info("dispatch outbound", "msg.id", msg.ID, "msg.seq", msg.ChunkIndex)
		if msg.Sender == nil {
			continue
		}
		worker.Push(msg)
	}
}

// deliverEvent 把一条总线事件发到对应渠道；慢渠道只会占住自己会话的队列。
func (m *Manager) deliverEvent(ctx context.Context, msg *messages.Event) {
	// 显式绑定优先，未绑定时使用来源通道
	ch, ok := m.Get(m.bindings.ResolveChannel(msg))
	if !ok {
		// 通道不存在，跳过
		return
	}
	switch msg.Type {
	case messages.EventReasoningDelta,
		messages.EventReasoningCompleted,
		messages.EventMessageDelta,
		messages.EventMessageCompleted,
		messages.EventFinished:
		if err := ch.SendMessage(ctx, msg); err != nil {
			slog.Error("failed to send message to channel", "channel", ch.TypeName(), "err", err)
		}
	default:
		if err := ch.HandleEvent(ctx, msg); err != nil {
			slog.Error("failed to handle event", "type", msg.Type, "err", err)
		}
	}
}

// GetBus 获取消息总线
func (m *Manager) GetBus() *common.MessageBus {
	return m.bus
}

// GetBindingService 获取 ThreadBinding 服务
func (m *Manager) GetBindingService() *ThreadBindingService {
	return m.bindings
}

// BindSession 绑定会话到目标通道
func (m *Manager) BindSession(sessionKey, targetChan string, opts ...BindingOption) error {
	return m.bindings.Bind(sessionKey, targetChan, opts...)
}

// UnbindSession 解除会话绑定
func (m *Manager) UnbindSession(sessionKey string) error {
	return m.bindings.Unbind(sessionKey)
}

// ReplaceThreadBindings 用最新配置整体替换会话绑定，不重启业务服务
func (m *Manager) ReplaceThreadBindings(bindings []config.ThreadBindingConfig) {
	m.applyThreadBindings(bindings)
}

func (m *Manager) applyThreadBindings(bindings []config.ThreadBindingConfig) {
	replaced := make(map[string]*ThreadBinding, len(bindings))
	for _, binding := range bindings {
		if binding.SessionKey == "" {
			continue
		}
		replaced[binding.SessionKey] = &ThreadBinding{
			SessionKey: binding.SessionKey,
			TargetChan: binding.TargetChannel,
			AgentName:  binding.TargetAgent,
			Priority:   binding.Priority,
			Metadata:   make(map[string]any),
		}
	}
	m.bindings.Replace(replaced)
}

// SetDigitalTwinEnabled 运行时切换指定通道的数字分身开关。
func (m *Manager) SetDigitalTwinEnabled(channelName string, enabled bool) error {
	ch, ok := m.Get(channelName)
	if !ok {
		return fmt.Errorf("channel %s not found", channelName)
	}
	switchable, ok := ch.(base.DigitalTwinSwitch)
	if !ok {
		return fmt.Errorf("channel %s does not support digital twin switch", channelName)
	}
	switchable.SetDigitalTwinEnabled(enabled)
	return nil
}

// ApplyDigitalTwinPolicy 运行时替换指定通道的完整数字分身策略。
func (m *Manager) ApplyDigitalTwinPolicy(channelName string, policy messages.DigitalTwinPolicy) error {
	ch, ok := m.Get(channelName)
	if !ok {
		return fmt.Errorf("channel %s not found", channelName)
	}
	switchable, ok := ch.(base.DigitalTwinPolicySwitch)
	if !ok {
		return fmt.Errorf("channel %s does not support digital twin policy", channelName)
	}
	switchable.SetPolicy(&policy)
	return nil
}

// SendText 向指定通道的会话发送一段文本（供数字分身层发送提示/回执）
func (m *Manager) SendText(ctx context.Context, channelName, chatID, content string) error {
	ch, ok := m.Get(channelName)
	if !ok {
		return fmt.Errorf("channel %s not found", channelName)
	}
	sender, ok := ch.(base.TextSender)
	if !ok {
		return fmt.Errorf("channel %s does not support text sending", channelName)
	}
	return sender.SendText(ctx, chatID, content)
}

// SendStream 以流式消息回复指定通道的原消息（reqID），同一 streamID 可原地覆盖同一条气泡。
// 供数字分身层把受理回执与结果/停止收敛到同一条消息；不支持或超时的通道由调用方退回 SendText。
func (m *Manager) SendStream(ctx context.Context, channelName, reqID, streamID, content string, finish bool) error {
	ch, ok := m.Get(channelName)
	if !ok {
		return fmt.Errorf("channel %s not found", channelName)
	}
	sender, ok := ch.(base.StreamReplySender)
	if !ok {
		return fmt.Errorf("channel %s does not support stream sending", channelName)
	}
	return sender.SendStream(ctx, reqID, streamID, content, finish)
}

// PushInputMessage 把内部触发源（如定时任务）产生的消息交还给来源渠道，
// 走与真人消息一致的入站校验和数字分身分流。
// 来源不是已注册渠道（例如 ws）时直接投递消息总线。
func (m *Manager) PushInputMessage(ctx context.Context, msg *messages.InputMessage) error {
	if msg.Sender == nil || msg.Sender.Channel == "" {
		return m.bus.PushInptMessage(ctx, msg)
	}
	ch, ok := m.Get(msg.Sender.Channel)
	if !ok {
		return m.bus.PushInptMessage(ctx, msg)
	}
	pusher, ok := ch.(base.Pusher)
	if !ok {
		return m.bus.PushInptMessage(ctx, msg)
	}
	err := pusher.PushInputMessage(ctx, msg)
	if errors.Is(err, base.ErrSenderNotAllowed) {
		// 真人消息由渠道适配器回复拒绝提示；内部触发没有适配器现场，
		// 这里补一条同样的提示，保证用户收到的反馈一致。
		if sender, ok := ch.(base.TextSender); ok {
			if sendErr := sender.SendText(ctx, msg.Sender.ChatID, base.SenderNotAllowedText); sendErr != nil {
				slog.Warn("发送白名单拒绝提示失败", "channel", msg.Sender.Channel, "chat_id", msg.Sender.ChatID, "error", sendErr)
			}
		}
	}
	return err
}

// ChannelCount 获取通道数量
func (m *Manager) ChannelCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.channels)
}

// InitializeFromConfig 从配置自动初始化所有 Channel
// 每个工厂从 ChannelsConfig 中提取自己需要的配置字段
func (m *Manager) InitializeFromConfig(ctx context.Context, cfg *ChannelsConfig) error {
	if cfg == nil {
		return nil
	}

	common := &base.CommonConfig{
		Pusher: m.bus,
	}

	// 遍历所有已注册的工厂
	for _, typeKey := range ListFactories() {
		factory, ok := GetFactory(typeKey)
		if !ok {
			continue
		}

		// 工厂自行判断是否启用并提取配置
		channels, err := factory.CreateFromConfig(ctx, cfg, common)
		if err != nil {
			return fmt.Errorf("failed to create channel '%s': %w", typeKey, err)
		}

		// 注册所有实例
		for _, ch := range channels {
			if err := m.Register(ch); err != nil {
				return err
			}
		}
	}

	// 应用会话绑定
	m.applyThreadBindings(cfg.ThreadBindings)
	return nil
}
