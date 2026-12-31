package common

import (
	"context"
	"encoding/json"
	"time"
	"uuid"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// TurnState 是 agent 对一次历史 turn 的回读状态（会话恢复判定用）。
type TurnState struct {
	Status string // completed / failed / interrupted / inProgress
	Active bool   // thread 是否仍在被其他客户端执行
	Error  string
	Answer string
}

// TurnSnapshot 是一次历史 turn 的回读快照（事件对账用）：
// 运行状态、app-server 原始 item 与该 turn 解析后的 completed 事件。
type TurnSnapshot struct {
	Status string
	Items  []json.RawMessage
	Events []*messages.Event
}

// AgentConfig 单个 agent 的最终配置。
type AgentConfig struct {
	Name         string                `json:"name"`
	Description  string                `json:"description"` // Agent 描述
	ProviderName string                `json:"provider"`
	Model        string                `json:"model"`
	Mcp          []string              `json:"mcp,omitempty"` // mcp 配置
	MCPProvider  map[string]*MCPConfig `json:"mcp_provider,omitempty"`
	DockerImage  string                `json:"docker_image"`
	EnableMemory bool                  `json:"enable_memory"`
	WorkSpace    string                `json:"-"` // agent 工作区
	Provider     *ProviderConfig       `json:"-"` // 供应商配置
	SkillDir     string                `json:"-"`
}

// ProviderConfig 供应商配置。
type ProviderConfig struct {
	Provider     string `json:"provider"` // 可选：openai,anthropic
	APIKey       string `json:"api_key"`
	APIBaseURL   string `json:"api_base_url"`
	DefaultModel string `json:"default_model"`
}

// MCPConfig MCP 服务配置。
type MCPConfig struct {
	Name string `json:"name"`
	// Stdio 模式字段
	Enabled bool              `json:"enabled,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Auth    string            `json:"auth,omitempty"`
	// HTTP/SSE 模式字段
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"http_headers,omitempty"`
}

// ToolInput 工具参数 JSON Schema。
// 所有 agent 动态工具与 MCP 工具共用同一份参数描述结构，不绑定具体 agent 协议。
type ToolInput struct {
	Type       string                    `json:"type"`
	Properties map[string]ToolProperties `json:"properties"`
	Required   []string                  `json:"required,omitempty"`
}

// ToolProperties 单个参数描述。
type ToolProperties struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

// Merge 用 s 中非空字段覆盖当前 MCP 配置，用于 agent 级覆盖全局配置。
func (m *MCPConfig) Merge(s *MCPConfig) {
	if s == nil {
		return
	}
	if s.Command != "" {
		m.Command = s.Command
	}
	if len(s.Args) > 0 {
		m.Args = s.Args
	}
	if s.Env != nil {
		m.Env = s.Env
	}
	if s.Auth != "" {
		m.Auth = s.Auth
	}
	if s.URL != "" {
		m.URL = s.URL
	}
	if s.Headers != nil {
		m.Headers = s.Headers
	}
}

// AgentInfo 是 agent 的注册信息，用于按用户过滤 agent 列表与展示。
//
// Owner 为空表示服务端共享 agent（如内置 codex）；非空表示属于某个用户的
// 动态 agent（如本机 agent）。
type AgentInfo struct {
	ID          string
	Description string
	Kind        string // codex / local 等
	Owner       string
}

// AgentInfoProvider 由需要向 agent.list 提供展示信息的 agent 实现。
type AgentInfoProvider interface {
	Info() AgentInfo
}

// UnknownTurnStateResolver 根据事件中的逻辑 TurnID 与实际 RunTurnID 重建非运行中轮次的消息状态。
// 返回 nil 表示找不到对应轮次，协议事件只保留原始落库，不产生业务输出。
type UnknownTurnStateResolver func(turnID, runTurnID string) *AgentMessage

// UnknownTurnStateResolverSetter 由需要处理未知 turn 事件的 agent 实现（如 codex.Agent）。
type UnknownTurnStateResolverSetter interface {
	SetUnknownTurnStateResolver(resolver UnknownTurnStateResolver)
}

type IAgent interface {
	// AgentID 返回agentID
	AgentID() string
	// Init 初始化agent
	Init() error
	// Skills 返回 Codex 实际加载的技能
	Skills(ctx context.Context) ([]messages.Skill, error)
	// Prompt 对话请求
	Prompt(ctx context.Context, state *AgentMessage) error
	// Approve 提交审批结果
	Approve(approvalID any, approve messages.ApprovalDecision) error
	// AnswerUserInput 提交结构化询问的作答；answers 为空表示跳过
	AnswerUserInput(requestID any, answers map[string][]string) error
	// Steer 运行中附加信息
	Steer(ctx context.Context, state *AgentMessage) error
	// Cancel 取消
	Cancel(ctx context.Context, sessionID string) error
	// Stop 停止Agent
	Stop() error
	// SetRawEventHandler 注册原始协议事件回调（全量落库用）；nil 表示停用
	SetRawEventHandler(handler RawEventHandler)
}

type AgentMessage struct {
	ctx          context.Context       //上下文
	cancel       context.CancelFunc    //取消函数
	EventHandler func(*messages.Event) //消息处理
	// ThreadHandler 本轮 thread 确定后（turn 开始前）回调，供上层立即绑定 thread。
	ThreadHandler func(threadID string)
	Input         *messages.InputMessage `json:"input"`
	SessionID     string                 `json:"session_id"`  // 会话记录ID
	ReqID         string                 `json:"req_id"`      // 输入消息ID
	NewMessage    []*messages.Message    `json:"new_message"` // 新产生的消息
	// Interrupted 本轮是否被中断（codex turn 状态为 interrupted 或被 Agent.Stop 打断）
	Interrupted bool `json:"interrupted,omitempty"`
}

// NewAgentMessage 创建一个消息状态
func NewAgentMessage(input *messages.InputMessage) *AgentMessage {
	if input.ID == "" {
		input.ID = uuid.NewV4().String()
	}
	return &AgentMessage{
		SessionID:    input.Sender.SessionID(),
		ReqID:        input.ID,
		Input:        input,
		NewMessage:   nil,
		EventHandler: nil,
	}
}

// Key 实现 WorkItem：调度器按 SessionID 对同一会话串行、不同会话并发。
func (s *AgentMessage) Key() string {
	if s == nil {
		return ""
	}
	return s.SessionID
}

func (s *AgentMessage) LastMessage() string {
	if len(s.NewMessage) == 0 {
		return ""
	}
	return s.NewMessage[len(s.NewMessage)-1].Content
}

// AddNewMessage 保存新信息
func (s *AgentMessage) AddNewMessage(msg *messages.Message) {
	s.NewMessage = append(s.NewMessage, msg)
}

func (s *AgentMessage) BuildEvent() *messages.Event {
	ret := &messages.Event{
		ReqID:     s.ReqID,
		Timestamp: time.Now(),
	}
	if s.Input != nil {
		ret.Sender = s.Input.Sender
		// 事件元数据复制一份，事件补充（codex 元数据等）不会污染输入消息
		ret.Metadata = s.Input.Metadata.Clone()
		ret.Delegation = s.Input.Delegation
	}
	return ret
}
