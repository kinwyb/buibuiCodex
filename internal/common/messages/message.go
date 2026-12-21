package messages

type StreamingMode string

// StreamingMode 常量定义（流式输出模式）
const (
	StreamingModeDelta      StreamingMode = "delta"      // 增量模式：Content 返回增量内容
	StreamingModeAccumulate StreamingMode = "accumulate" // 累积模式：Content 返回累积后的完整内容
)

// RoleType 消息角色
type RoleType string

const (
	// RoleAssistant 模型消息
	RoleAssistant RoleType = "assistant"
	// RoleUser 用户消息
	RoleUser RoleType = "user"
	// RoleSystem 系统消息
	RoleSystem RoleType = "system"
	// RoleTool 工具消息
	RoleTool RoleType = "tool"
)

type Message struct {
	// RoleType 消息角色
	Role RoleType `json:"role"`
	// IsDetla 是否是变化量
	IsDetla bool `json:"is_detla"`
	// ReasoningContent 思考内容
	ReasoningContent string `json:"reasoning_content,omitempty"`
	// Content 文本内容
	Content string `json:"content"`
	// ToolCalls 工具调用
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	// Media 媒体文件
	Media []Media `json:"media"`
	// 审批ID,审批时有效
	ApprovalID any `json:"approve_id,omitempty"`
	// 审批信息
	Approval *MessageApproval `json:"approval,omitempty"`
	// 结构化提问，仅 user_input 事件携带
	UserInput *UserInputRequest `json:"user_input,omitempty"`
}

// ApprovalDecision 审批决定
type ApprovalDecision string

const (
	// ApprovalAccept 通过
	ApprovalAccept ApprovalDecision = "accept"
	// ApprovalReject 拒绝
	ApprovalReject ApprovalDecision = "decline"
)

type MessageApproval struct {
	Method   string                   `json:"method"`          // 审批方法
	Reason   string                   `json:"reason"`          // 审批原因或摘要。
	Commands []string                 `json:"commands"`        // 命令类审批待执行的命令
	Cwd      string                   `json:"cwd"`             // 命令类审批的执行目录
	Extra    map[string]any           `json:"extra,omitempty"` // 其他扩展信息
	UIAction *MessageApprovalUIAction `json:"ui_action"`       // UI事件
}

type MessageApprovalUIAction struct {
	ActionID string `json:"action_id"` // 动作ID
	View     string `json:"view"`      // 页面视图
	Title    string `json:"title"`     // 审批标题
	Summary  string `json:"summary"`   // 审批摘要
	Danger   bool   `json:"danger"`    // 危险操作
	Target   any    `json:"target"`    // 审批目标数据
}
