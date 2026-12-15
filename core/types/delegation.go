package types

import (
	"context"
	"time"
)

// ExecutorType 数字分身执行器类型。
type ExecutorType string

const (
	// ExecutorWeb 浏览器 Web 执行器。
	ExecutorWeb ExecutorType = "web"
)

// DelegationMode 数字分身任务的页面操作模式。
type DelegationMode string

const (
	// DelegationModeRead 只允许读取和页面状态转换，不允许业务写操作。
	DelegationModeRead DelegationMode = "read"
	// DelegationModeAction 允许业务操作。
	DelegationModeAction DelegationMode = "action"
)

// Valid 判断模式是否属于已定义的委派模式。
func (m DelegationMode) Valid() bool {
	return m == DelegationModeRead || m == DelegationModeAction
}

// DelegationOrigin 企业微信等来源渠道的原始消息位置。
type DelegationOrigin struct {
	Channel   string `json:"channel"`
	AccountID string `json:"accountID,omitempty"`
	ChatID    string `json:"chatID"`
	SenderID  string `json:"senderID"`
	MessageID string `json:"messageID,omitempty"`
}

// DelegationContext 随委派任务在内部流转的受信任上下文。
//
// TargetID 由服务端从在线的 Web 执行器获取，不能由用户消息或模型指定。
type DelegationContext struct {
	TaskID   string           `json:"taskID"`
	Executor ExecutorType     `json:"executor"`
	TargetID string           `json:"targetID"`
	Mode     DelegationMode   `json:"mode"`
	Origin   DelegationOrigin `json:"origin"`
}

// DelegationRequest 渠道向委派入口提交的任务请求。
type DelegationRequest struct {
	UserID    string           `json:"userID"`
	Executor  ExecutorType     `json:"executor,omitempty"`
	Mode      DelegationMode   `json:"mode,omitempty"`
	Content   string           `json:"content"`
	Media     []Media          `json:"media,omitempty"`
	AgentName string           `json:"agentName,omitempty"`
	Origin    DelegationOrigin `json:"origin"`
}

// DelegationResult 委派入口受理成功后的任务信息。
type DelegationResult struct {
	TaskID    string `json:"taskID"`
	SessionID string `json:"sessionID"`
	AckText   string `json:"ackText,omitempty"`
}

// DelegationResumeRequest 是服务重启后恢复数字分身任务所需的上下文。
type DelegationResumeRequest struct {
	ReqID      string
	SessionID  string
	UserID     string
	CreatedAt  time.Time
	Delegation DelegationContext
}

// DelegationRecovery 恢复重启前中断的数字分身任务。
type DelegationRecovery interface {
	// ResumeDelegation 确保执行器可用并把任务重新纳入结果回发跟踪，
	// 返回实际使用的委派上下文（TargetID 可能被在线执行器更新）。
	ResumeDelegation(ctx context.Context, req DelegationResumeRequest) (DelegationContext, error)
	// ReplyDelegation 把无需继续执行的任务结果或失败原因回发来源渠道。
	ReplyDelegation(ctx context.Context, origin DelegationOrigin, content string) error
}
