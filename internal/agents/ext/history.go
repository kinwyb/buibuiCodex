package ext

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

var _ agents.Extension = (*HistoryExtension)(nil)

// HistoryExtension 历史上下文扩展：新开 thread 时把最后 N 轮对话摘要注入本轮输入。
//
// 对应旧 cdm.History：读取 codex 落盘的 sessions/*.jsonl，按 turn 配对工具调用与输出，
// 拼成 <history>...</history> 上下文。
//
// 只在本轮还没有绑定 thread（即要新建 thread）、且未标记 no_history 时注入；
// 已绑定 thread 的对话由 codex 自己维护上下文，不重复注入。
type HistoryExtension struct {
	agents.BaseExtension
	codexRoot string
	store     db.ISession
	maxTurns  int
}

// workspaceProvider 由能提供宿主机工作区的 agent 实现（如 codex.Agent）。
// codex 的会话文件位于 <WorkSpace>/root/sessions，按 agent 各自工作区独立存放。
type workspaceProvider interface {
	WorkSpace() string
}

// NewHistoryExtension 创建历史上下文扩展。
// codexRoot 是 codex 的根目录（sessions 目录所在位置）；为空时按 agent.WorkSpace()/root 推导。
// maxTurns 为注入的最大轮数。
func NewHistoryExtension(codexRoot string, store db.ISession, maxTurns int) *HistoryExtension {
	return &HistoryExtension{
		codexRoot: codexRoot,
		store:     store,
		maxTurns:  maxTurns,
	}
}

// BeforePrompt 在新 thread 的首轮注入历史摘要。
func (e *HistoryExtension) BeforePrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent) error {
	if e == nil || e.maxTurns < 1 || state == nil || state.Input == nil || agent == nil {
		return nil
	}
	// 已有 thread（含显式指定）时不需要注入历史
	if state.Input.ThreadID() != "" {
		return nil
	}
	// 显式要求不注入历史（如 /new）
	if state.Input.Metadata != nil && state.Input.Metadata.NoHistory() {
		return nil
	}
	root := e.resolveRoot(agent)
	if root == "" {
		return nil
	}
	history := e.history(ctx, root, messages.ThreadKey(state.SessionID, state.Input), agent.AgentID())
	if history == "" {
		return nil
	}
	// 与旧逻辑一致：历史摘要作为本轮输入的前置文本
	state.Input.Content = history + "\n" + state.Input.Content
	return nil
}

// resolveRoot 优先使用显式配置的 codexRoot，未配置时按 agent 工作区推导 <WorkSpace>/root。
func (e *HistoryExtension) resolveRoot(agent common.IAgent) string {
	if e == nil {
		return ""
	}
	if e.codexRoot != "" {
		return e.codexRoot
	}
	provider, ok := agent.(workspaceProvider)
	if !ok {
		return ""
	}
	workspace := provider.WorkSpace()
	if workspace == "" {
		return ""
	}
	return filepath.Join(workspace, "root")
}

func (e *HistoryExtension) history(ctx context.Context, codexRoot, threadKey string, agent string) string {
	if e == nil || e.store == nil || codexRoot == "" {
		return ""
	}
	sessionFilePath := e.sessionFilePath(ctx, codexRoot, threadKey, agent)
	if sessionFilePath == "" {
		return ""
	}
	historys, err := extractLastNTurns(sessionFilePath, e.maxTurns)
	if err != nil {
		slog.Warn("解析 Session 失败", "error", err)
		return ""
	}
	if len(historys) == 0 {
		return ""
	}
	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("<history> 以下是之前最后%d轮的对话记录与工具执行结果，可用于参考：\n\n", len(historys)))
	for i, hs := range historys {
		builder.WriteString(fmt.Sprintf("=== Turn %d ===\n", i+1))
		builder.WriteString(hs.String())
	}
	builder.WriteString(" </history>")
	return builder.String()
}

func (e *HistoryExtension) sessionFilePath(ctx context.Context, codexRoot, threadKey string, agent string) string {
	dbThread := e.store.LastThread(ctx, threadKey, agent)
	if dbThread == nil || dbThread.IsDel {
		return ""
	}
	sessionDir := filepath.Join(codexRoot, "sessions",
		fmt.Sprintf("%d/%02d/%02d", dbThread.CreateTime.Year(), dbThread.CreateTime.Month(), dbThread.CreateTime.Day()))
	if _, err := os.Stat(sessionDir); os.IsNotExist(err) {
		slog.Debug("session dir does not exist", "dir", sessionDir)
		return ""
	}
	sessionFile, _ := findSessionFile(sessionDir, dbThread.ThreadID)
	return sessionFile
}

func findSessionFile(sessionDir string, threadID string) (string, error) {
	var matches string
	err := filepath.WalkDir(sessionDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		fileName := d.Name()
		ext := filepath.Ext(fileName)
		nameWithoutExt := strings.TrimSuffix(fileName, ext)
		if strings.HasSuffix(nameWithoutExt, threadID) || strings.HasSuffix(fileName, threadID) {
			matches = path
		}
		return nil
	})
	return matches, err
}

// historyLineLog 代表 JSONL 文件的单行外层封装结构
type historyLineLog struct {
	Timestamp string          `json:"timestamp"`
	Ordinal   int             `json:"ordinal"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// historyPayloadBase 用于快速抽取事件类型及 turn_id
type historyPayloadBase struct {
	Type                            string `json:"type"`
	TurnID                          string `json:"turn_id"`
	InternalChatMessageMetadataPass *struct {
		TurnID string `json:"turn_id"`
	} `json:"internal_chat_message_metadata_passthrough"`
}

// historyResponseItemPayload 针对 response_item 节点进行精细化映射
type historyResponseItemPayload struct {
	Type      string `json:"type"`
	Role      string `json:"role"`
	Name      string `json:"name"`      // 工具名
	CallID    string `json:"call_id"`   // 工具调用的唯一匹配键
	Arguments string `json:"arguments"` // 工具参数 (JSON 字符串)
	Output    string `json:"output"`    // 工具返回的文本结果
	Content   []struct {
		Type string `json:"type"` // input_text 或 output_text
		Text string `json:"text"`
	} `json:"content"`
}

// historyToolPair 将同一次 Tool Call 与其对应的 Output 进行紧密绑定
type historyToolPair struct {
	CallID string
	Call   string
	Output string
}

// historyTurnSession 维护单轮 Turn 内的数据集合
type historyTurnSession struct {
	TurnID    string
	Message   []historyMessage
	ToolPairs []*historyToolPair
	ToolMap   map[string]*historyToolPair
}

func (h *historyTurnSession) String() string {
	builder := strings.Builder{}
	for _, v := range h.Message {
		switch v.Role {
		case "user":
			builder.WriteString(fmt.Sprintf("User: %s\n", v.Content))
		case "tool":
			if tool, ok := h.ToolMap[v.Content]; ok {
				builder.WriteString(fmt.Sprintf("[Tool Call]: %s\n", tool.Call))
				if tool.Output != "" {
					builder.WriteString(fmt.Sprintf("  ↳ [Output]: %s\n", tool.Output))
				}
			}
		default:
			builder.WriteString(fmt.Sprintf("Assistant: %s\n", v.Content))
		}
	}
	builder.WriteString("\n")
	return builder.String()
}

type historyMessage struct {
	Role    string
	Content string
}

// extractLastNTurns 读取 session.jsonl 文件，将最后 N 轮的 Tool Call 与 Output 严格配对并格式化
func extractLastNTurns(filePath string, n int) ([]*historyTurnSession, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var turnOrder []string
	turnsMap := make(map[string]*historyTurnSession)

	scanner := bufio.NewScanner(file)
	// 设置 10MB 的 Scanner Buffer，防止单行 JSON 过大导致溢出
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		var lineLog historyLineLog
		if err := json.Unmarshal(line, &lineLog); err != nil {
			continue
		}

		var base historyPayloadBase
		if err = json.Unmarshal(lineLog.Payload, &base); err != nil {
			continue
		}

		// 提取 turn_id
		turnID := base.TurnID
		if turnID == "" && base.InternalChatMessageMetadataPass != nil {
			turnID = base.InternalChatMessageMetadataPass.TurnID
		}
		if turnID == "" {
			continue // 忽略无 turn_id 的全局事件节点
		}

		// 初始化当前 Turn 的会话结构体
		if _, exists := turnsMap[turnID]; !exists {
			turnOrder = append(turnOrder, turnID)
			turnsMap[turnID] = &historyTurnSession{
				TurnID:  turnID,
				ToolMap: make(map[string]*historyToolPair),
			}
		}

		session := turnsMap[turnID]

		// 仅抓取 response_item 类型的核心节点
		if lineLog.Type == "response_item" {
			var respPayload historyResponseItemPayload
			if err := json.Unmarshal(lineLog.Payload, &respPayload); err != nil {
				continue
			}

			switch respPayload.Type {
			case "message":
				for _, c := range respPayload.Content {
					if respPayload.Role == "user" && c.Type == "input_text" && c.Text != "" {
						// 过滤掉环境注入信息
						if strings.HasPrefix(strings.TrimSpace(c.Text), "<environment_context>") {
							continue
						}
						// 过滤掉历史消息的会话内容
						if strings.HasPrefix(strings.TrimSpace(c.Text), "<history>") {
							continue
						}
						session.Message = append(session.Message, historyMessage{
							Role:    "user",
							Content: c.Text,
						})
					} else if respPayload.Role == "assistant" && c.Type == "output_text" && c.Text != "" {
						session.Message = append(session.Message, historyMessage{
							Role:    "assistant",
							Content: c.Text,
						})
					}
				}

			case "function_call":
				callID := respPayload.CallID
				callStr := fmt.Sprintf("%s(%s)", respPayload.Name, respPayload.Arguments)
				session.Message = append(session.Message, historyMessage{
					Role:    "tool",
					Content: callID,
				})
				pair := &historyToolPair{
					CallID: callID,
					Call:   callStr,
				}
				session.ToolPairs = append(session.ToolPairs, pair)
				if callID != "" {
					session.ToolMap[callID] = pair
				}

			case "function_call_output":
				callID := respPayload.CallID
				// 1. 优先采用 call_id 进行精确绑定
				if pair, exists := session.ToolMap[callID]; exists {
					pair.Output = respPayload.Output
				} else if len(session.ToolPairs) > 0 {
					// 2. 兜底策略：若无匹配 call_id，顺序匹配最后一个未填充 Output 的 Call
					for i := len(session.ToolPairs) - 1; i >= 0; i-- {
						if session.ToolPairs[i].Output == "" {
							session.ToolPairs[i].Output = respPayload.Output
							break
						}
					}
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	// 计算截取范围
	totalTurns := len(turnOrder)
	startIndex := 0
	if totalTurns > n {
		startIndex = totalTurns - n
	}
	var ret []*historyTurnSession
	for i := startIndex; i < totalTurns; i++ {
		ret = append(ret, turnsMap[turnOrder[i]])
	}
	return ret, nil
}
