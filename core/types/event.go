package types

import "time"

type SyncMessageType string

const (
	SyncMessageTypeSendFile SyncMessageType = "send_file" // 发送文件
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
	EventID    string         `json:"eventID"`
	ChunkIndex int            `json:"chunkIndex"`
	SessionID  string         `json:"sessionID"`
	ReqID      string         `json:"reqID"`
	Type       EventType      `json:"type"`
	Channel    string         `json:"channel"`
	AccountID  string         `json:"accountID"`
	SenderID   string         `json:"senderID"`
	ChatID     string         `json:"chatID"`
	Message    *Message       `json:"message,omitempty"`
	Usage      *TokenUsage    `json:"usage,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
	// Delegation 是数字分身任务的受信任来源上下文，仅内部使用。
	Delegation *DelegationContext `json:"-"`
	// Terminal 表示该事件已经结束当前任务，不再等待后续结果。
	// 仅用于内部流程，不对外传输，也不写入历史事件。
	Terminal  bool      `json:"-"`
	Timestamp time.Time `json:"timestamp"`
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
func (e *Event) WithMetadata(metadata map[string]any) *Event {
	e.Metadata = metadata
	return e
}
