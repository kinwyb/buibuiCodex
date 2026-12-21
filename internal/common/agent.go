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
}

type AgentMessage struct {
	ctx          context.Context        //上下文
	cancel       context.CancelFunc     //取消函数
	EventHandler func(*messages.Event)  //消息处理
	Input        *messages.InputMessage `json:"input"`
	SessionID    string                 `json:"session_id"`  // 会话记录ID
	ReqID        string                 `json:"req_id"`      // 输入消息ID
	NewMessage   []*messages.Message    `json:"new_message"` // 新产生的消息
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
