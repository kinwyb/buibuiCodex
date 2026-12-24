// Package driver 定义本机执行后端适配层。
//
// Driver 把一轮对话（文本、本机文件、技能）交给具体后端（codex / claude / 自定义），
// 并把后端事件统一转成 messages.Event；不同后端的差异收敛在各自的 Driver 实现里。
package driver

import (
	"context"
	"io"

	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/api"
	"github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// TurnRequest 一轮对话的输入（入站文件已落到本机路径）。
type TurnRequest struct {
	UserID    string
	SessionID string
	ReqID     string
	ThreadID  string
	Content   string
	Media     []messages.Media
	Skills    []messages.Skill
	Metadata  *messages.MetaData
}

// Emit 事件出口：驱动把归一化事件交给上层转发 turn.event。
type Emit func(*messages.Event)

// ToolInvoker 调用服务端下发的动态工具（如 ui_observe / ui_act）。
type ToolInvoker interface {
	CallTool(ctx context.Context, reqID, name string, args map[string]any) (string, error)
}

// UploadFunc 上传本机文件到服务端（供 send_file 工具使用）。
type UploadFunc func(ctx context.Context, name string, r io.Reader) (*api.UploadedFile, error)

// Driver 一个本机执行后端。
//
// 生命周期：Start（启动后端）→ SetServerTools（注册服务端下发的动态工具）→
// 多轮 StartTurn，期间可 Steer/Cancel/Approve/AnswerUserInput → Close。
type Driver interface {
	// Capabilities 声明支持的能力（protocol.Cap* 常量）。
	Capabilities() []string
	// Start 启动后端（如本机 codex app-server），失败直接返回错误。
	Start(ctx context.Context) error
	// Skills 返回后端实际加载的技能。
	Skills(ctx context.Context) ([]messages.Skill, error)
	// SetServerTools 把服务端下发的动态工具（ui_*）注册到后端。
	SetServerTools(defs []protocol.ToolDefinition, invoker ToolInvoker)
	// StartTurn 执行一轮对话，阻塞到本轮结束；事件通过 emit 产出。
	StartTurn(ctx context.Context, req TurnRequest, emit Emit) error
	// Steer 向运行中的一轮追加输入。
	Steer(ctx context.Context, reqID, content string) error
	// Cancel 取消运行中的一轮。
	Cancel(ctx context.Context, reqID string) error
	// Approve 回传审批决定（approvalID 来自审批事件的 Message.ApprovalID）。
	Approve(approvalID any, decision messages.ApprovalDecision) error
	// AnswerUserInput 回传结构化提问作答；answers 为空表示跳过。
	AnswerUserInput(requestID any, answers map[string][]string) error
	// Close 停止后端并释放资源。
	Close() error
}

// CapabilitiesFor 返回 driver 支持的默认能力集合（目前 codex 驱动全支持）。
func CapabilitiesFor(driverName string) []string {
	switch driverName {
	case "codex":
		return []string{
			protocol.CapTurn,
			protocol.CapSteer,
			protocol.CapCancel,
			protocol.CapApproval,
			protocol.CapUserInput,
			protocol.CapTool,
			protocol.CapThreadResum,
			protocol.CapFiles,
		}
	default:
		return []string{protocol.CapTurn}
	}
}
