package channel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

const (
	WxComChannel string = "wxcom" //企业微信通道
)

// ErrSenderNotAllowed 表示发送者不在通道白名单内。
var ErrSenderNotAllowed = errors.New("sender is not allowed")

// SenderNotAllowedText 是白名单拒绝时回复给用户的提示。
// 真人消息和定时任务等内部触发共用同一句提示。
const SenderNotAllowedText = "你不在该通道的允许用户列表中，请联系管理员。"

// Channel 通道接口
type Channel interface {
	// Name 返回通道名称标识 (如 "wxcom", "telegram")
	Name() string

	// AccountID 返回账号ID（多账号场景）
	AccountID() string

	// Start 启动通道
	Start(ctx context.Context) error

	// Stop 停止通道
	Stop() error

	// IsRunning 是否运行中
	IsRunning() bool

	// Send 发送消息
	Send(ctx context.Context, event *messages.Event) error

	// HandleEvent 处理聊天事件 (start, tool, complete, error, interrupt 等)
	HandleEvent(ctx context.Context, event *messages.Event) error

	// IsAllowed 检查发送者是否允许
	IsAllowed(senderID string) bool

	// HandleRequest 处理同步消息请求,tp消息类型
	// 返回响应消息，nil 表示不处理该请求类型
	HandleRequest(ctx context.Context, tp messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error)
}

// InboundReceiver 支持把服务端内部触发的消息重新送入渠道入站链路。
//
// 定时任务等触发源通过它复用真人消息的白名单校验和数字分身分流。
type InboundReceiver interface {
	PublishInbound(ctx context.Context, msg *messages.InputMessage) error
}

// BaseChannelConfig 通道基础配置
type BaseChannelConfig struct {
	Enabled    bool     `mapstructure:"enabled" json:"enabled"`
	AccountID  string   `mapstructure:"account_id" json:"account_id"` // 账号ID
	Name       string   `mapstructure:"name" json:"name"`             // 账号显示名称
	AllowedIDs []string `mapstructure:"allowed_ids" json:"allowed_ids"`
}

// BaseChannel 通道基础实现（嵌入模式）
type BaseChannel struct {
	name         string
	accountID    string
	config       BaseChannelConfig
	bus          *common.MessageBus
	running      bool
	stopChan     chan struct{}
	mu           sync.RWMutex
	defaultAgent string // 默认处理的 agent 名称（为空则使用全局默认）
	delegator    Delegator
	canceler     Canceller
	textSender   TextSender
	approvals    ApprovalResolver
	delegationMu sync.RWMutex
	delegation   DigitalTwinPolicy
	twinEnabled  atomic.Bool
}

// NewChannelBase 创建通道基础实现
func NewChannelBase(name string, accountID string, config BaseChannelConfig, bus *common.MessageBus, defaultAgent string) *BaseChannel {
	return &BaseChannel{
		name:         name,
		accountID:    accountID,
		config:       config,
		bus:          bus,
		running:      false,
		stopChan:     make(chan struct{}),
		defaultAgent: defaultAgent,
	}
}

// Name 返回通道类型
func (c *BaseChannel) Name() string {
	return c.name
}

// AccountID 返回通道账号ID
func (c *BaseChannel) AccountID() string {
	return c.accountID
}

// Start 启动通道
func (c *BaseChannel) Start(ctx context.Context) error {
	if !c.config.Enabled {
		return nil
	}

	c.mu.Lock()
	c.running = true
	c.mu.Unlock()
	return nil
}

// Stop 停止通道
func (c *BaseChannel) Stop() error {
	c.mu.Lock()
	if !c.running {
		c.mu.Unlock()
		return nil
	}
	c.running = false
	c.mu.Unlock()

	close(c.stopChan)
	return nil
}

// IsRunning 检查是否运行中
func (c *BaseChannel) IsRunning() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.running
}

// IsAllowed 检查发送者是否允许
func (c *BaseChannel) IsAllowed(senderID string) bool {
	if !c.config.Enabled {
		return false
	}

	// 如果没有限制列表，允许所有
	if len(c.config.AllowedIDs) == 0 {
		return true
	}

	// 检查是否在允许列表中
	return slices.Contains(c.config.AllowedIDs, senderID)
}

// PublishInbound 发布入站消息
func (c *BaseChannel) PublishInbound(ctx context.Context, msg *messages.InputMessage) error {
	if msg.Sender == nil {
		return errors.New("入站消息缺少 sender")
	}
	if !c.IsAllowed(msg.Sender.SenderID) {
		return fmt.Errorf("%w: %s", ErrSenderNotAllowed, msg.Sender.SenderID)
	}
	msg.Sender.Channel = c.Name()
	msg.Sender.AccountID = c.accountID
	if c.defaultAgent != "" {
		msg.AgentName = c.defaultAgent
	}
	if c.tryCancelDigitalTwin(ctx, msg) || c.tryDelegate(ctx, msg) {
		return nil
	}
	return c.bus.PushInptMessage(ctx, msg)
}

// PublishInboundEvent 发布不参与数字分身分流的渠道事件。
func (c *BaseChannel) PublishInboundEvent(ctx context.Context, msg *messages.InputMessage) error {
	if msg.Sender == nil {
		return errors.New("入站消息缺少 sender")
	}
	if !c.IsAllowed(msg.Sender.SenderID) {
		return fmt.Errorf("%w: %s", ErrSenderNotAllowed, msg.Sender.SenderID)
	}
	msg.Sender.Channel = c.Name()
	msg.Sender.AccountID = c.accountID
	if c.defaultAgent != "" {
		msg.AgentName = c.defaultAgent
	}
	return c.bus.PushInptMessage(ctx, msg)
}

// WaitForStop 等待停止信号
func (c *BaseChannel) WaitForStop() <-chan struct{} {
	return c.stopChan
}

// GetBus 获取消息总线
func (c *BaseChannel) GetBus() *common.MessageBus {
	return c.bus
}

// GetConfig 获取配置
func (c *BaseChannel) GetConfig() BaseChannelConfig {
	return c.config
}

// ConfigureDigitalTwin 注入数字分身运行时和归一化分流策略。
func (c *BaseChannel) ConfigureDigitalTwin(delegator Delegator, canceler Canceller, sender TextSender, policy DigitalTwinPolicy) {
	c.delegator = delegator
	c.canceler = canceler
	c.textSender = sender
	c.SetDigitalTwinPolicy(policy)
}

// SetApprovalResolver 注入来源渠道审批回执的处理能力。
func (c *BaseChannel) SetApprovalResolver(resolver ApprovalResolver) {
	c.approvals = resolver
}

// ResolveUIApproval 把渠道上的审批回执交给等待中的界面动作。
func (c *BaseChannel) ResolveUIApproval(chatID, senderID string, approvalID any, decision string) (bool, error) {
	if c.approvals == nil {
		return false, nil
	}
	return c.approvals.ResolveUIApproval(c.Name(), chatID, senderID, approvalID, decision)
}

// SetDigitalTwinEnabled 运行时启停当前接入点的数字分身分流。
func (c *BaseChannel) SetDigitalTwinEnabled(enabled bool) {
	c.twinEnabled.Store(enabled)
}

// SetDigitalTwinPolicy 运行时替换数字分身分流策略。
func (c *BaseChannel) SetDigitalTwinPolicy(policy DigitalTwinPolicy) {
	c.delegationMu.Lock()
	c.delegation = policy
	c.delegationMu.Unlock()
	c.twinEnabled.Store(policy.Enabled)
}

func (c *BaseChannel) digitalTwinPolicy() DigitalTwinPolicy {
	c.delegationMu.RLock()
	defer c.delegationMu.RUnlock()
	return c.delegation
}

func (c *BaseChannel) tryCancelDigitalTwin(ctx context.Context, msg *messages.InputMessage) bool {
	// 定时任务内容是待执行指令，不按人工停止命令处理。
	if isScheduledInbound(msg) || !isStopCommand(msg.Content) {
		return false
	}
	if c.twinEnabled.Load() && c.delegator != nil {
		handled, err := c.delegator.CancelLatest(ctx, messages.ExecutorWeb, delegationOrigin(msg))
		if err != nil {
			slog.Warn("停止数字分身任务失败", "channel", c.Name(), "chat_id", msg.Sender.ChatID, "error", err)
		}
		if handled {
			c.replyDigitalTwin(ctx, msg.Sender.ChatID, "已停止当前数字分身任务")
			return true
		}
	}
	if c.canceler != nil {
		c.canceler.Cancel(msg.Sender.SessionID())
	}
	c.replyDigitalTwin(ctx, msg.Sender.ChatID, "已停止当前处理")
	return true
}

func (c *BaseChannel) tryDelegate(ctx context.Context, msg *messages.InputMessage) bool {
	if !c.twinEnabled.Load() {
		return false
	}
	policy := c.digitalTwinPolicy()
	if c.delegator == nil {
		c.replyDigitalTwin(ctx, msg.Sender.ChatID, "数字分身服务当前不可用")
		return true
	}
	if policy.PrivateChatOnly && msg.Sender.ChatType != messages.ChatTypeDirect {
		c.replyDigitalTwin(ctx, msg.Sender.ChatID, "数字分身当前仅支持私聊")
		return true
	}
	if strings.TrimSpace(msg.Content) == "" {
		return false
	}
	if !senderAllowed(policy.AllowedSenders, msg.Sender.SenderID) {
		c.replyDigitalTwin(ctx, msg.Sender.ChatID, "你当前没有数字分身使用权限")
		return true
	}

	webUserID := strings.TrimSpace(msg.Sender.SenderID)
	if mapped, ok := policy.UserMap[msg.Sender.SenderID]; ok {
		webUserID = strings.TrimSpace(mapped)
	}
	if webUserID == "" {
		c.replyDigitalTwin(ctx, msg.Sender.ChatID, "未找到你的 Web 账号绑定，请联系管理员")
		return true
	}
	result, err := c.delegator.Delegate(ctx, messages.DelegationRequest{
		UserID:    webUserID,
		Executor:  messages.ExecutorWeb,
		Mode:      policy.Mode,
		Content:   strings.TrimSpace(msg.Content),
		Media:     msg.Media,
		AgentName: c.defaultAgent,
		Origin:    delegationOrigin(msg),
	})
	if err != nil {
		slog.Warn("数字分身委派失败", "channel", c.Name(), "sender", msg.Sender.SenderID, "chat_id", msg.Sender.ChatID, "error", err)
		c.replyDigitalTwin(ctx, msg.Sender.ChatID, digitalTwinErrorText(err))
		return true
	}
	ack := result.AckText
	if ack == "" {
		ack = "已转给在线数字分身，正在执行"
	}
	c.replyDigitalTwin(ctx, msg.Sender.ChatID, ack)
	return true
}

func delegationOrigin(msg *messages.InputMessage) messages.DelegationOrigin {
	origin := messages.DelegationOrigin{MessageID: msg.ID}
	if msg.Sender != nil {
		origin.Channel = msg.Sender.Channel
		origin.AccountID = msg.Sender.AccountID
		origin.ChatID = msg.Sender.ChatID
		origin.SenderID = msg.Sender.SenderID
	}
	return origin
}

func (c *BaseChannel) replyDigitalTwin(ctx context.Context, chatID, content string) {
	if c.textSender == nil {
		slog.Warn("数字分身提示发送失败", "channel", c.Name(), "chat_id", chatID, "error", "text sender unavailable")
		return
	}
	if err := c.textSender.SendText(ctx, chatID, content); err != nil {
		slog.Warn("数字分身提示发送失败", "channel", c.Name(), "chat_id", chatID, "error", err)
	}
}

// HandleEvent 处理聊天事件 (默认空实现，具体 channel 可覆盖)
func (c *BaseChannel) HandleEvent(ctx context.Context, event *messages.Event) error {
	// 默认实现不做任何处理，由具体 channel 实现
	return nil
}

// Send 发送消息 (默认空实现，具体 channel 必须覆盖)
func (c *BaseChannel) Send(ctx context.Context, event *messages.Event) error {
	// 默认实现不做任何处理，由具体 channel 实现
	return nil
}

// HandleRequest 处理请求消息 (默认不处理)
func (c *BaseChannel) HandleRequest(ctx context.Context, tp messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error) {
	// 默认实现不处理任何请求，由具体 channel 根据请求类型实现
	return nil, nil
}
