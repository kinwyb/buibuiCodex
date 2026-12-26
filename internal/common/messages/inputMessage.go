package messages

import (
	"time"
)

// InputMessage 输入消息
type InputMessage struct {
	ID         string             `json:"id"`                   // 请求ID
	Sender     *Sender            `json:"sender"`               //发送者
	Content    string             `json:"content"`              // 消息内容
	Media      []Media            `json:"media"`                // 媒体文件
	Metadata   *MetaData          `json:"metadata"`             // 元数据
	AgentName  string             `json:"agent_name"`           // agent名称
	Skills     []Skill            `json:"skills"`               // 本轮显式选择的技能
	Delegation *DelegationContext `json:"delegation,omitempty"` // 数字分身来源与目标，仅由分身层在发起委派时设置
	// DelegationPolicy 数字分流入站策略快照，由渠道层在入站时附带；为空或 Enabled=false 表示不需要分身
	DelegationPolicy *DigitalTwinPolicy `json:"delegation_policy,omitempty"`
	Timestamp        time.Time          `json:"timestamp"`
}

// Key 返回调度键：同一会话的消息必须串行，跨会话可以并行。
func (input *InputMessage) Key() string {
	if input == nil || input.Sender == nil {
		return ""
	}
	return input.Sender.SessionID()
}

// ThreadID 返回消息指定的历史 thread。
//
// 同时兼容下划线与协议字段命名，避免调用方写错元数据键时静默开新线程。
func (input *InputMessage) ThreadID() string {
	if input == nil || input.Metadata == nil {
		return ""
	}
	return input.Metadata.ThreadID()
}

// DelegationFallback 返回本轮数字分身降级为普通助手的原因；空值表示未降级。
func (input *InputMessage) DelegationFallback() string {
	if input == nil || input.Metadata == nil {
		return ""
	}
	return input.Metadata.GetString(MetaDataDelegationFallback)
}
