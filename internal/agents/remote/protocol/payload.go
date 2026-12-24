package protocol

import (
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

// 能力常量：profile 在 hello 中声明，服务端据此决定是否下发对应帧。
const (
	CapTurn        = "turn"
	CapSteer       = "steer"
	CapCancel      = "cancel"
	CapApproval    = "approval"
	CapUserInput   = "user_input"
	CapTool        = "tool.remote"
	CapThreadResum = "thread_resume"
	CapFiles       = "files.browse"
)

// Hello 本机 → 服务端：连接建立后的第一帧。
type Hello struct {
	Version int            `json:"version"`
	Agents  []AgentProfile `json:"agents"`
	// Runner 连接级数字分身能力；为空或 Enabled=false 表示本机未启用数字分身。
	Runner *RunnerState `json:"runner,omitempty"`
	// ClientID 本机实例标识（同进程重连不变）：服务端据此判断断线重连并复用连接上的在途 turn；
	// 为空或变化时按「后连顶前」处理，旧连接的在途 turn 立即失败。
	ClientID string `json:"clientID,omitempty"`
}

// AgentProfile 本机连接承载的一个 agent profile。
type AgentProfile struct {
	// Profile 连接内唯一的 profile 标识（如 codex、claude-work）
	Profile string `json:"profile"`
	// Name 展示名；为空时用 Profile
	Name        string `json:"name,omitempty"`
	Driver      string `json:"driver,omitempty"` // codex / claude / ...
	Model       string `json:"model,omitempty"`
	Description string `json:"description,omitempty"`
	// Skills 本机实际加载的技能
	Skills []messages.Skill `json:"skills,omitempty"`
	// Capabilities 该 profile 支持的能力（Cap* 常量）
	Capabilities []string `json:"capabilities,omitempty"`
	// Default 是否为该用户的默认本机 agent
	Default bool `json:"default,omitempty"`
}

// RunnerState 本机数字分身 runner 能力。
type RunnerState struct {
	Enabled bool `json:"enabled"`
	// TwinProfile 数字分身使用的 profile；为空表示使用默认 profile。
	TwinProfile string `json:"twinProfile,omitempty"`
}

// HelloAck 服务端 → 本机：握手确认，回填分配的身份与工具定义。
type HelloAck struct {
	UserID   string         `json:"userID"`
	ViewerID string         `json:"viewerID"` // 页面执行器使用的 viewerID（twin-<userID>）
	Agents   []AgentBinding `json:"agents"`
}

// AgentBinding 服务端为一个 profile 分配的 agentID 与工具列表。
type AgentBinding struct {
	Profile string           `json:"profile"`
	AgentID string           `json:"agentID"`
	Tools   []ToolDefinition `json:"tools,omitempty"`
}

// ToolDefinition 服务端暴露给本机 agent 的动态工具（如 ui_observe / ui_act / ui_navigate）。
type ToolDefinition struct {
	Namespace string `json:"namespace,omitempty"`
	// NamespaceDesc 工具组说明，本机注册为动态工具命名空间描述
	NamespaceDesc string           `json:"namespaceDesc,omitempty"`
	Name          string           `json:"name"`
	Description   string           `json:"description"`
	Input         common.ToolInput `json:"input"`
}

// TurnStart 服务端 → 本机：开始一轮对话。
//
// AgentID / ReqID 在信封上；这里只放这一轮需要的语义数据。
type TurnStart struct {
	SessionID string             `json:"sessionID"`
	ThreadID  string             `json:"threadID,omitempty"`
	Content   string             `json:"content,omitempty"`
	Media     []MediaRef         `json:"media,omitempty"`
	Skills    []string           `json:"skills,omitempty"`
	Metadata  *messages.MetaData `json:"metadata,omitempty"`
}

// MediaRef 入站附件引用：只带 fileID 与元信息，字节由本机通过 /ws/agent/files 拉取。
type MediaRef struct {
	FileID string             `json:"fileID"`
	Name   string             `json:"name,omitempty"`
	Size   int64              `json:"size,omitempty"`
	Mime   string             `json:"mime,omitempty"`
	Type   messages.MediaType `json:"type,omitempty"`
}

// TurnSteer 服务端 → 本机：向运行中的 turn 追加输入。
type TurnSteer struct {
	Content string `json:"content"`
}

// TurnCancel 服务端 → 本机：取消运行中的 turn（无字段，ReqID 在信封上）。
type TurnCancel struct{}

// ApprovalRespond 服务端 → 本机：审批决定。
type ApprovalRespond struct {
	RequestID string `json:"requestID"`
	Decision  string `json:"decision"` // accept / decline
}

// UserInputRespond 服务端 → 本机：结构化提问作答。
type UserInputRespond struct {
	RequestID string              `json:"requestID"`
	Answers   map[string][]string `json:"answers,omitempty"`
}

// TurnEvent 本机 → 服务端：一轮对话中的归一化事件。
type TurnEvent struct {
	Event *messages.Event `json:"event"`
}

// TurnCompleted 本机 → 服务端：本轮结束；Error 非空表示失败。
type TurnCompleted struct {
	Error string `json:"error,omitempty"`
}

// TurnAbort 服务端 → 本机：服务端已无此轮（宽限期过期/服务重启），本机应停止并丢弃 outbox。
type TurnAbort struct {
	Reason string `json:"reason,omitempty"`
}

// ToolCall 本机 → 服务端：调用服务端动态工具（ui_observe / ui_act / ui_navigate）。
type ToolCall struct {
	CallID string         `json:"callID"`
	Name   string         `json:"name"`
	Args   map[string]any `json:"args,omitempty"`
}

// ToolResult 服务端 → 本机：工具调用结果。
type ToolResult struct {
	CallID string `json:"callID"`
	Result string `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

// ExecutorOpen 服务端 → 本机：按需启动本机页面执行器。
//
// 不再下发 token：本机 app 用自己登录得到的 token 注入页面。
type ExecutorOpen struct {
	Mode     string `json:"mode"`
	ViewerID string `json:"viewerID,omitempty"`
}

// ExecutorClose 服务端 → 本机：关闭本机页面执行器。
type ExecutorClose struct {
	Reason string `json:"reason"`
}

// ExecutorSessions 服务端 → 本机：查询本机当前打开的页面执行器（无字段）。
type ExecutorSessions struct{}

// ExecutorSessionsResult 本机 → 服务端：页面执行器清单。
type ExecutorSessionsResult struct {
	Sessions []ExecutorSession `json:"sessions"`
}

// ExecutorSession 本机页面执行器摘要。
type ExecutorSession struct {
	ViewerID     string `json:"viewerID"`
	Mode         string `json:"mode,omitempty"`
	State        string `json:"state,omitempty"`
	Busy         bool   `json:"busy,omitempty"`
	OpenedAt     int64  `json:"openedAt,omitempty"`
	LastActiveAt int64  `json:"lastActiveAt,omitempty"`
}

// FilesListRequest 服务端 → 本机：列出工作区目录。
type FilesListRequest struct {
	Path string `json:"path,omitempty"`
}

// FilesListResult 本机 → 服务端：工作区根与目录项。
type FilesListResult struct {
	Roots []files.Root  `json:"roots"`
	Path  string        `json:"path,omitempty"`
	Items []files.Entry `json:"items"`
	Error *FileError    `json:"error,omitempty"`
}

// FilesStatRequest 服务端 → 本机：查询单个路径的元信息。
type FilesStatRequest struct {
	Path string `json:"path"`
}

// FilesStatResult 本机 → 服务端：路径元信息。
type FilesStatResult struct {
	Entry *files.Entry `json:"entry,omitempty"`
	Error *FileError   `json:"error,omitempty"`
}

// FilesReadRequest 服务端 → 本机：读取文件内容。
//
// 字节不塞进 WS 帧：本机读取后上传到服务端 /ws/agent/files filestore，
// 结果里只回 fileID，服务端再按 fileID 返回给浏览器。
type FilesReadRequest struct {
	Path string `json:"path"`
}

// FilesReadResult 本机 → 服务端：文件元信息与服务端 filestore fileID。
type FilesReadResult struct {
	Entry  *files.Entry `json:"entry,omitempty"`
	FileID string       `json:"fileID,omitempty"`
	Error  *FileError   `json:"error,omitempty"`
}

// FileError 工作区文件操作错误。
type FileError struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

const (
	FileErrNotFound      = "not_found"
	FileErrOutOfScope    = "out_of_scope"
	FileErrNotAbsolute   = "not_absolute"
	FileErrIsDirectory   = "is_directory"
	FileErrNotDirectory  = "not_directory"
	FileErrTooLarge      = "file_too_large"
	FileErrRootProtected = "root_protected"
	FileErrInternal      = "internal"
)

// Ping 应用层心跳。
type Ping struct {
	TS int64 `json:"ts,omitempty"`
}

// Pong 心跳应答。
type Pong struct {
	ClientTS int64 `json:"clientTS,omitempty"`
	ServerTS int64 `json:"serverTS"`
}

// Error 协议层错误（握手失败、未知帧等）。
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
