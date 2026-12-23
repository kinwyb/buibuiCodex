package messages

import (
	"context"
	"time"
)

type EventType string

const (
	EventUserMessageStart     EventType = "user_message_start"
	EventUserMessageCompleted EventType = "user_message_completed"
	EventReasoningStart       EventType = "reasoning_start"
	EventReasoningDelta       EventType = "reasoning_delta"
	EventReasoningCompleted   EventType = "reasoning_completed"
	EventMessageStart         EventType = "message_start"
	EventMessageDelta         EventType = "message_delta"
	EventMessageCompleted     EventType = "message_completed"
	EventToolStart            EventType = "tool_start"
	EventToolCompleted        EventType = "tool_completed"
	EventError                EventType = "error"
	EventApproval             EventType = "approval"
	// EventUserInput 模型发起的结构化提问，等待用户作答后回传
	EventUserInput EventType = "user_input"
	// EventRequestResolved 挂起的服务端请求（审批/提问）已落定：
	// 已作答、超时自动落空或 turn 中断。EventID 为请求 ID，前端据此收起交互卡片。
	EventRequestResolved EventType = "request_resolved"
	EventFinished        EventType = "finished"
	// EventTokenUsage token 用量更新。不是消息内容，前端只更新用量面板，
	// 不参与正文的追加/覆盖；同一轮可能多次到达，按 EventID 覆盖即可。
	EventTokenUsage EventType = "token_usage"
)

type Event struct {
	EventID    string      `json:"eventID"`
	ChunkIndex int         `json:"chunkIndex"`
	ReqID      string      `json:"reqID"`
	Type       EventType   `json:"type"`
	Sender     *Sender     `json:"sender"`
	Message    *Message    `json:"message,omitempty"`
	Usage      *TokenUsage `json:"usage,omitempty"`
	Metadata   *MetaData   `json:"metadata,omitempty"`
	// Delegation 是数字分身任务的受信任来源上下文，仅内部使用。
	Delegation *DelegationContext `json:"-"`
	// Terminal 表示该事件已经结束当前任务，不再等待后续结果。
	// 仅用于内部流程，不对外传输，也不写入历史事件。
	Terminal  bool      `json:"-"`
	Timestamp time.Time `json:"timestamp"`
}

// Key 返回调度键：同一会话的出站事件保序，跨会话可以并行。
func (e *Event) Key() string {
	return e.SessionID()
}

// SessionID 返回事件所属会话；Sender 为空时返回空串。
func (e *Event) SessionID() string {
	if e == nil || e.Sender == nil {
		return ""
	}
	return e.Sender.SessionID()
}

// NewEvent creates a new event with current timestamp
func NewEvent(eventType EventType) *Event {
	return &Event{
		Type:      eventType,
		Timestamp: time.Now(),
	}
}

// WithMessage adds message to the event
func (e *Event) WithMessage(msg *Message) *Event {
	e.Message = msg
	return e
}

// WithMetadata adds metadata to the event
func (e *Event) WithMetadata(metadata *MetaData) *Event {
	e.Metadata = metadata
	return e
}

type SyncEventType string

const (
	SyncEventTypeSendFile SyncEventType = "send_file" // 发送文件
)

// SyncEventHandler 同步消息处理
type SyncEventHandler func(ctx context.Context, tp SyncEventType, event *Event) (*InputMessage, error)

type InputEventType string

const (
	InputEventTypeApproval = "approval"
)

type InputEvent struct {
	InputEventID     string         `json:"inputEventID"`
	EventType        InputEventType `json:"eventType"`
	Sender           *Sender        `json:"sender"`
	ApprovalID       any            `json:"approvalId"`       //审批ID
	ApprovalDecision bool           `json:"approvalDecision"` //审批决定
	ApprovalResult   string         `json:"approvalResult"`   //审批结果
}

type InputEventResult struct {
	InputEventID string `json:"inputEventID"`
	ApprovalID   any    `json:"approvalId"` //审批ID
	// ApprovalRecived 审批回执是否被受理（匹配到待审批项；accept / decline 均为 true，决定本身看 InputEvent.ApprovalDecision）
	ApprovalRecived bool `json:"approvalRecived"`
}

type InputEventHandler func(ctx context.Context, event *InputEvent) (*InputEventResult, error)
