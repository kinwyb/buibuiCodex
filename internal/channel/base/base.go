package base

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// ErrSenderNotAllowed 表示发送者不在通道白名单内。
var ErrSenderNotAllowed = errors.New("sender is not allowed")

// SenderNotAllowedText 是白名单拒绝时回复给用户的提示。
// 真人消息和定时任务等内部触发共用同一句提示。
const SenderNotAllowedText = "你不在该通道的允许用户列表中，请联系管理员。"

// Channel 通道基础实现（嵌入模式）
type Channel struct {
	name         string
	accountID    string
	allowedIDs   []string
	running      bool
	stopChan     chan struct{}
	mu           sync.RWMutex
	msgPusher    InputMessagePusher
	defaultAgent string
	policy       *messages.DigitalTwinPolicy
}

// Name 返回通道实例的唯一名称
func (c *Channel) Name() string {
	return c.name
}

// AccountID 返回账号ID（多账号场景）
func (c *Channel) AccountID() string {
	return c.accountID
}

func (c *Channel) Start(ctx context.Context) error {
	c.mu.Lock()
	c.running = true
	c.mu.Unlock()
	return nil
}

func (c *Channel) Stop() error {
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

func (c *Channel) IsRunning() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.running
}

func (c *Channel) IsAllowed(senderID string) bool {
	// 如果没有限制列表，允许所有
	if len(c.allowedIDs) == 0 {
		return true
	}

	// 检查是否在允许列表中
	return slices.Contains(c.allowedIDs, senderID)
}

func (c *Channel) SendMessage(ctx context.Context, event *messages.Event) error {
	return nil
}

func (c *Channel) HandleEvent(ctx context.Context, event *messages.Event) error {
	return nil
}

func (c *Channel) HandleRequest(ctx context.Context, tp messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error) {
	return nil, nil
}

// PushInputMessage 发布入站消息（附带数字分身策略快照，供分身层判断是否委派）
func (c *Channel) PushInputMessage(ctx context.Context, msg *messages.InputMessage) error {
	if err := c.prepareInbound(msg); err != nil {
		return err
	}
	// 数字分身未启用时不带策略，分身层据此直接走常规流程
	msg.DelegationPolicy = c.policySnapshot()
	return c.msgPusher.PushInptMessage(ctx, msg)
}

// policySnapshot 返回当前策略的独立副本，避免运行期切换策略影响已入站消息。
func (c *Channel) policySnapshot() *messages.DigitalTwinPolicy {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.policy == nil || !c.policy.Enabled {
		return nil
	}
	snapshot := *c.policy
	return &snapshot
}

// PushInputEvent 发布渠道事件（模板卡片、反馈等），不参与数字分身分流
func (c *Channel) PushInputEvent(ctx context.Context, msg *messages.InputMessage) error {
	if err := c.prepareInbound(msg); err != nil {
		return err
	}
	msg.DelegationPolicy = nil
	return c.msgPusher.PushInptMessage(ctx, msg)
}

// prepareInbound 校验白名单并以通道自身信息回填入站消息
func (c *Channel) prepareInbound(msg *messages.InputMessage) error {
	if msg == nil || msg.Sender == nil {
		return fmt.Errorf("inbound message sender is nil")
	}
	if !c.IsAllowed(msg.Sender.SenderID) {
		return fmt.Errorf("%w: %s", ErrSenderNotAllowed, msg.Sender.SenderID)
	}
	if c.msgPusher == nil {
		return fmt.Errorf("no message pusher")
	}
	// 以通道自身信息为准回填，避免内部触发源漏填来源通道/账号
	msg.Sender.Channel = c.name
	msg.Sender.AccountID = c.accountID
	if c.defaultAgent != "" {
		msg.AgentName = c.defaultAgent
	}
	return nil
}

// SyncInput 转发同步输入事件（如审批回执）
func (c *Channel) SyncInput(ctx context.Context, event *messages.InputEvent) (*messages.InputEventResult, error) {
	if c.msgPusher == nil {
		return nil, fmt.Errorf("no message pusher")
	}
	return c.msgPusher.SyncInput(ctx, event)
}

// SetPolicy 替换完整数字分身策略。
func (c *Channel) SetPolicy(policy *messages.DigitalTwinPolicy) {
	c.mu.Lock()
	if policy == nil {
		c.policy = nil
	} else {
		copied := *policy
		c.policy = &copied
	}
	c.mu.Unlock()
}

// SetDigitalTwinEnabled 运行时切换当前接入点的数字分身分流开关。
func (c *Channel) SetDigitalTwinEnabled(enabled bool) {
	c.mu.Lock()
	var next messages.DigitalTwinPolicy
	if c.policy != nil {
		next = *c.policy
	}
	next.Enabled = enabled
	c.policy = &next
	c.mu.Unlock()
}

// NewBaseChannel 创建通道基础实现
func NewBaseChannel(name string, accountID string, allowedIDs []string, defaultAgent string, pushFunc InputMessagePusher) *Channel {
	return &Channel{
		name:         name,
		accountID:    accountID,
		allowedIDs:   allowedIDs,
		running:      false,
		stopChan:     make(chan struct{}),
		defaultAgent: defaultAgent,
		msgPusher:    pushFunc,
	}
}
