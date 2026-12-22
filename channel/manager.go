package channel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// Manager 通道管理器
type Manager struct {
	channels  map[string]Channel // type -> Channel
	bindings  *ThreadBindingService
	bus       *common.MessageBus
	canceler  Canceller // session 取消器
	delegator Delegator // Web 数字分身委派能力
	approvals ApprovalResolver
	// 订阅事件信息
	outSub common.EventSubscriber

	mu     sync.RWMutex
	ctx    context.Context
	cancel context.CancelFunc
}

// NewManager 创建通道管理器
func NewManager(msgBus *common.MessageBus) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		channels: make(map[string]Channel),
		bindings: NewThreadBindingService(),
		bus:      msgBus,
		ctx:      ctx,
		cancel:   cancel,
	}
}

// Register 注册通道
func (m *Manager) Register(ch Channel) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	channelName := ch.Name()
	if _, ok := m.channels[channelName]; ok {
		return fmt.Errorf("channel %s already registered", channelName)
	}

	m.channels[channelName] = ch
	m.bus.RegisterSyncEventHandler(string(channelName), ch.HandleRequest)
	return nil
}

// RegisterWithType 使用指定类型注册通道（支持多账号同类型）
func (m *Manager) RegisterWithType(ch Channel, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.channels[name]; ok {
		return fmt.Errorf("channel %s already registered", name)
	}

	m.channels[name] = ch
	m.bus.RegisterSyncEventHandler(string(name), ch.HandleRequest)
	return nil
}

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
func (m *Manager) Get(name string) (Channel, bool) {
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
		names = append(names, string(name))
	}
	return names
}

// StartAll 启动所有通道
func (m *Manager) StartAll(ctx context.Context) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, ch := range m.channels {
		if err := ch.Start(ctx); err != nil {
			slog.Error("failed to start channel", "channel", ch.Name(), "err", err)
			return fmt.Errorf("failed to start channel %s: %w", ch.Name(), err)
		}
	}

	// 启动消息分发
	m.startDispatchers(ctx)

	return nil
}

// StopAll 停止所有通道
func (m *Manager) StopAll() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// 取消上下文，停止分发器
	m.cancel()

	// 取消订阅
	if m.outSub != nil {
		m.outSub.Close()
		m.outSub = nil
	}

	// 停止所有通道
	for name, ch := range m.channels {
		if ch.IsRunning() {
			if err := ch.Stop(); err != nil {
				slog.Error("failed to stop channel", "channel", ch.Name(), "err", err)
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
	m.outSub = outSub

	// 启动分发 goroutine
	go m.dispatchOutbound(ctx, outSub)
	return nil
}

// dispatchOutbound 分发出站消息
func (m *Manager) dispatchOutbound(ctx context.Context, sub common.EventSubscriber) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("Recovered in dispatchOutbound", "error", r)
			go m.dispatchOutbound(ctx, sub)
		}
	}()
	for {
		msg, ok := sub.Consume(ctx)
		if !ok {
			return
		}
		// slog.Info("dispatch outbound", "msg.id", msg.ID, "msg.seq", msg.ChunkIndex)

		// 使用 ThreadBinding 解析目标通道
		targetChan := m.bindings.ResolveChannel(msg)

		// 获取对应通道
		ch, ok := m.Get(targetChan)
		if !ok {
			// 通道不存在，跳过
			continue
		}
		switch msg.Type {
		case messages.EventReasoningDelta,
			messages.EventReasoningCompleted,
			messages.EventMessageDelta,
			messages.EventMessageCompleted,
			messages.EventFinished:
			if err := ch.Send(ctx, msg); err != nil {
				slog.Error("failed to send message to channel", "channel", ch.Name(), "err", err)
				// 记录错误，但不中断分发
				continue
			}
		default:
			if err := ch.HandleEvent(ctx, msg); err != nil {
				slog.Error("failed to handle event", "type", msg.Type, "err", err)
				// 记录错误，但不中断分发
				continue
			}
		}
	}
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

// GetBus 获取消息总线
func (m *Manager) GetBus() *common.MessageBus {
	return m.bus
}

// PublishInbound 把内部触发源（如定时任务）产生的消息交还给来源渠道，
// 走与真人消息一致的入站校验和数字分身分流。
// 来源不是已注册渠道（例如 ws）时直接投递消息总线。
func (m *Manager) PublishInbound(ctx context.Context, msg *messages.InputMessage) error {
	if msg == nil || msg.Sender == nil {
		return errors.New("入站消息缺少 sender")
	}
	ch, ok := m.Get(msg.Sender.Channel)
	if !ok {
		return m.bus.PushInptMessage(ctx, msg)
	}
	receiver, ok := ch.(InboundReceiver)
	if !ok {
		return m.bus.PushInptMessage(ctx, msg)
	}
	err := receiver.PublishInbound(ctx, msg)
	if errors.Is(err, ErrSenderNotAllowed) {
		// 真人消息由渠道适配器回复拒绝提示；内部触发没有适配器现场，
		// 这里补一条同样的提示，保证用户收到的反馈一致。
		if sender, ok := ch.(TextSender); ok {
			if sendErr := sender.SendText(ctx, msg.Sender.ChatID, SenderNotAllowedText); sendErr != nil {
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

// SetCanceller 设置 session 取消器
func (m *Manager) SetCanceller(c Canceller) {
	m.canceler = c
}

// SetDelegator 注入 Web 数字分身委派能力。应在外部通道 Start 前调用。
func (m *Manager) SetDelegator(d Delegator) {
	m.delegator = d
}

// SetApprovalResolver 注入来源渠道审批回执的处理能力。
func (m *Manager) SetApprovalResolver(r ApprovalResolver) {
	m.approvals = r
}

// SendText 向指定通道的会话发送一段文本（internal/delegation.TextSender 接口）。
func (m *Manager) SendText(ctx context.Context, channelName, chatID, content string) error {
	return m.SendDelegatedText(ctx, channelName, chatID, content)
}

// SendDelegatedText 把数字分身最终结果发回指定来源通道。
func (m *Manager) SendDelegatedText(ctx context.Context, channelName, chatID, text string) error {
	ch, ok := m.Get(channelName)
	if !ok {
		return fmt.Errorf("channel %s not found", channelName)
	}
	sender, ok := ch.(TextSender)
	if !ok {
		return fmt.Errorf("channel %s does not support delegated text", channelName)
	}
	return sender.SendText(ctx, chatID, text)
}

// SetDigitalTwinEnabled 运行时切换指定账号通道的数字分身开关。
func (m *Manager) SetDigitalTwinEnabled(channelName string, enabled bool) error {
	ch, ok := m.Get(channelName)
	if !ok {
		return fmt.Errorf("channel %s not found", channelName)
	}
	switchable, ok := ch.(DigitalTwinSwitch)
	if !ok {
		return fmt.Errorf("channel %s does not support digital twin switch", channelName)
	}
	switchable.SetDigitalTwinEnabled(enabled)
	return nil
}

// ApplyDigitalTwinPolicy 运行时替换指定通道的完整数字分身策略。
func (m *Manager) ApplyDigitalTwinPolicy(channelName string, policy DigitalTwinPolicy) error {
	ch, ok := m.Get(channelName)
	if !ok {
		return fmt.Errorf("channel %s not found", channelName)
	}
	switchable, ok := ch.(DigitalTwinPolicySwitch)
	if !ok {
		return fmt.Errorf("channel %s does not support digital twin policy", channelName)
	}
	switchable.SetDigitalTwinPolicy(policy)
	return nil
}

// InitializeFromConfig 从配置自动初始化所有 Channel
// 每个工厂从 ChannelsConfig 中提取自己需要的配置字段
func (m *Manager) InitializeFromConfig(ctx context.Context, cfg *config.ChannelsConfig) error {
	if cfg == nil {
		return nil
	}

	common := &CommonParams{
		Bus:              m.bus,
		Canceller:        m.canceler,
		Delegator:        m.delegator,
		ApprovalResolver: m.approvals,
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

	m.applyThreadBindings(cfg.ThreadBindings)

	return nil
}

// ReplaceThreadBindings 用最新配置整体替换会话绑定，不重启业务服务。
func (m *Manager) ReplaceThreadBindings(bindings []config.ThreadBindingConfig) {
	m.applyThreadBindings(bindings)
}

func (m *Manager) applyThreadBindings(bindings []config.ThreadBindingConfig) {
	replaced := make(map[string]*ThreadBinding, len(bindings))
	for _, binding := range bindings {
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
