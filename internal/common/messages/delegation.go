package messages

import (
	"errors"
)

var (
	// ErrDelegationDisabled 数字分身总开关未启用。
	ErrDelegationDisabled = errors.New("delegation disabled")
	// ErrIdentityInvalid 来源用户身份无效或无法映射。
	ErrIdentityInvalid = errors.New("delegation identity invalid")
	// ErrTargetUnavailable 当前用户没有可用的在线执行器。
	ErrTargetUnavailable = errors.New("delegation target unavailable")
	// ErrExecutorModeUnsupported 在线执行器不支持任务要求的操作模式。
	ErrExecutorModeUnsupported = errors.New("delegation executor mode unsupported")
	// ErrContentRequired 委派任务缺少正文。
	ErrContentRequired = errors.New("delegation content required")
	// ErrExecutorUnavailable 表示请求的执行器类型没有注册在线实现。
	ErrExecutorUnavailable = errors.New("delegation executor unavailable")
	// ErrRunnerUnavailable 表示 runner 不可达、超时或返回 5xx/非法响应。
	ErrRunnerUnavailable = errors.New("delegation runner unavailable")
	// ErrRunnerOpenFailed 表示 runner 拒绝请求或导航失败。
	ErrRunnerOpenFailed = errors.New("delegation runner open failed")
	// ErrRunnerCapacityExhausted 表示 runner 页面数达到 max_pages 上限。
	ErrRunnerCapacityExhausted = errors.New("delegation runner capacity exhausted")
	// ErrRunnerReadyTimeout 表示等待页面执行器就绪超时。
	ErrRunnerReadyTimeout = errors.New("delegation runner ready timeout")
	// ErrTokenUnavailable 表示无法获取服务端 runner 所需的页面登录 token。
	ErrTokenUnavailable = errors.New("delegation token unavailable")
	// ErrTwinOffline 表示没有 Web 执行器，且本机 agent 不在线或未启用数字分身。
	ErrTwinOffline = errors.New("delegation twin offline")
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
// 仅由分身层在真正发起委派时设置；TargetID 由服务端从在线的 Web 执行器获取，
// 不能由用户消息或模型指定。
type DelegationContext struct {
	TaskID   string            `json:"taskID"`
	Executor ExecutorType      `json:"executor"`
	TargetID string            `json:"targetID"`
	Mode     DelegationMode    `json:"mode"`
	Origin   *DelegationOrigin `json:"origin"`
}

// DelegationRequest 渠道向数字分身提交的任务请求。
type DelegationRequest struct {
	UserID    string           `json:"userID"`
	Executor  ExecutorType     `json:"executor,omitempty"`
	Mode      DelegationMode   `json:"mode,omitempty"`
	Content   string           `json:"content"`
	Media     []Media          `json:"media,omitempty"`
	AgentName string           `json:"agentName,omitempty"`
	Origin    DelegationOrigin `json:"origin"`
}

// DelegationResult 数字分身受理成功后的任务信息。
type DelegationResult struct {
	TaskID    string `json:"taskID"`
	SessionID string `json:"sessionID"`
	AckText   string `json:"ackText,omitempty"`
}

// DigitalTwinPolicy 是各接入点共享的数字分流入站策略。
//
// 接入点只负责把渠道协议归一化成 InputMessage，并把策略快照附在
// InputMessage.DelegationPolicy 上；是否委派、拒绝提示和停止处理由分身层完成。
type DigitalTwinPolicy struct {
	Enabled         bool
	Mode            DelegationMode
	PrivateChatOnly bool
	AllowedSenders  []string
	UserMap         map[string]string
	// FixedUser 固定映射目标：非空时所有发送者都映射到这个 Web 用户（数字员工），优先于 UserMap。
	FixedUser string
	// FallbackToAgent 数字分身不可用时是否降级为普通助手处理（定时任务不降级）。
	FallbackToAgent bool
}
