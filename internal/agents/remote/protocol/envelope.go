// Package protocol 定义本机 agent（local-agent）与服务端之间的反向连接协议。
//
// 设计原则：
//   - 语义层协议：帧里只出现 buibui 的领域模型（InputMessage / Event），
//     不透传 codex app-server 的 JSON-RPC，本机换 codex / claude / 自定义 agent 都不用改服务端。
//   - 路由信息放信封（AgentID / ReqID / ReplyTo），载荷只放该帧自己的内容，
//     与 core/ws/protocol 的信封风格保持一致。
//   - 字节不走本协议：文件只传 fileID，内容走 /ws/agent/files（HTTP）。
package protocol

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Version 协议版本，仅在大范围不兼容改动时递增。
const Version = 1

// Type 帧类型。
type Type string

const (
	// 握手
	TypeHello    Type = "hello"
	TypeHelloAck Type = "hello.ack"

	// turn 生命周期（服务端 → 本机）
	TypeTurnStart        Type = "turn.start"
	TypeTurnSteer        Type = "turn.steer"
	TypeTurnCancel       Type = "turn.cancel"
	TypeApprovalRespond  Type = "approval.respond"
	TypeUserInputRespond Type = "user_input.respond"

	// turn 生命周期（本机 → 服务端）
	TypeTurnEvent     Type = "turn.event"
	TypeTurnCompleted Type = "turn.completed"
	// turn 重投确认（服务端 → 本机）：本轮已收尾，可丢弃本机 outbox；
	// turn.abort 表示服务端已无此轮（宽限期过期/服务重启），本机应停止本地执行。
	TypeTurnAck   Type = "turn.ack"
	TypeTurnAbort Type = "turn.abort"

	// 反向工具调用：本机调服务端 ui_* 工具
	TypeToolCall   Type = "tool.call"
	TypeToolResult Type = "tool.result"

	// 数字分身页面执行器控制（服务端 → 本机）
	TypeExecutorOpen           Type = "executor.open"
	TypeExecutorClose          Type = "executor.close"
	TypeExecutorSessions       Type = "executor.sessions"
	TypeExecutorSessionsResult Type = "executor.sessions.result"

	// 本机工作区文件浏览（服务端 → 本机）
	TypeFilesList Type = "files.list"
	TypeFilesStat Type = "files.stat"
	TypeFilesRead Type = "files.read"
	// 本机工作区文件浏览结果（本机 → 服务端）
	TypeFilesListResult Type = "files.list.result"
	TypeFilesStatResult Type = "files.stat.result"
	TypeFilesReadResult Type = "files.read.result"

	// 心跳与错误
	TypePing  Type = "ping"
	TypePong  Type = "pong"
	TypeError Type = "error"
)

// Envelope 反向连接信封。
//
// AgentID 使用服务端分配的 local:<userID>:<profile>，ReqID 对齐 AgentMessage.ReqID。
type Envelope struct {
	// V 协议版本
	V int `json:"v"`
	// ID 消息唯一标识，由发送方生成
	ID string `json:"id"`
	// Type 帧类型
	Type Type `json:"type"`
	// ReplyTo 请求响应关联，回填请求帧的 ID
	ReplyTo string `json:"replyTo,omitempty"`
	// AgentID 本机 agent 标识（多 profile 连接上用于区分）
	AgentID string `json:"agentID,omitempty"`
	// ReqID 一轮对话的唯一标识，对齐 AgentMessage.ReqID
	ReqID string `json:"reqID,omitempty"`
	// Seq 本轮出站帧序号（turn.event / turn.completed，从 1 递增），用于重连重投去重
	Seq int64 `json:"seq,omitempty"`
	// TS 毫秒时间戳
	TS int64 `json:"ts,omitempty"`
	// Data 具体载荷，按 Type 解释
	Data json.RawMessage `json:"data,omitempty"`
}

// NewEnvelope 创建一条帧，自动填充 ID 与时间戳。
func NewEnvelope(typ Type) *Envelope {
	return &Envelope{
		V:    Version,
		ID:   uuid.NewString(),
		Type: typ,
		TS:   time.Now().UnixMilli(),
	}
}

// WithData 写入载荷，序列化失败时保持 Data 为空（与 core/ws/protocol 一致）。
func (e *Envelope) WithData(data any) *Envelope {
	if data == nil {
		e.Data = nil
		return e
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return e
	}
	e.Data = raw
	return e
}

// DecodeData 将载荷反序列化到目标结构。
func (e *Envelope) DecodeData(out any) error {
	if len(e.Data) == 0 || out == nil {
		return nil
	}
	return json.Unmarshal(e.Data, out)
}

// NewClientID 生成本机实例标识：同进程重连保持不变，用于服务端识别同一客户端并复用连接状态。
func NewClientID() string {
	return uuid.NewString()
}

// Encode 序列化整条帧。
func Encode(env *Envelope) ([]byte, error) {
	if env == nil {
		return nil, nil
	}
	return json.Marshal(env)
}

// Decode 反序列化一条帧。
func Decode(raw []byte) (*Envelope, error) {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	return &env, nil
}
