package runtime

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// logTurnEvent 记录 agent 产出的事件摘要，供界面「日志」页观察运行情况。
// 流式增量（message_delta / reasoning_delta）太密不逐条记录，起止与完成帧已有完整内容。
func logTurnEvent(log *slog.Logger, reqID string, ev *messages.Event) {
	if log == nil || ev == nil {
		return
	}
	switch ev.Type {
	case messages.EventMessageDelta, messages.EventReasoningDelta:
		return
	}
	attrs := []any{"reqID", reqID, "type", string(ev.Type)}
	if msg := ev.Message; msg != nil {
		if msg.Role != "" {
			attrs = append(attrs, "role", string(msg.Role))
		}
		if content := oneLine(msg.Content, 300); content != "" {
			attrs = append(attrs, "content", content)
		}
		if reasoning := oneLine(msg.ReasoningContent, 200); reasoning != "" {
			attrs = append(attrs, "reasoning", reasoning)
		}
		if len(msg.ToolCalls) > 0 {
			attrs = append(attrs, "tools", toolCallsSummary(msg.ToolCalls))
		}
		if len(msg.Media) > 0 {
			attrs = append(attrs, "media", len(msg.Media))
		}
		if msg.Approval != nil {
			if msg.Approval.Method != "" {
				attrs = append(attrs, "method", msg.Approval.Method)
			}
			if reason := oneLine(msg.Approval.Reason, 160); reason != "" {
				attrs = append(attrs, "approval", reason)
			}
			if len(msg.Approval.Commands) > 0 {
				attrs = append(attrs, "commands", oneLine(strings.Join(msg.Approval.Commands, "; "), 200))
			}
		}
		if msg.UserInput != nil {
			attrs = append(attrs, "questions", len(msg.UserInput.Questions))
		}
	}
	if ev.Usage != nil {
		attrs = append(attrs, "tokens", fmt.Sprintf("in=%d out=%d total=%d",
			ev.Usage.Total.InputTokens, ev.Usage.Total.OutputTokens, ev.Usage.Total.TotalTokens))
	}
	log.Info("turn.event", attrs...)
}

func toolCallsSummary(calls []messages.ToolCall) string {
	parts := make([]string, 0, len(calls))
	for _, call := range calls {
		item := call.Name
		if call.Params != "" {
			item += "(" + oneLine(call.Params, 80) + ")"
		}
		if call.Result != "" {
			item += " => " + oneLine(call.Result, 80)
		}
		parts = append(parts, item)
	}
	return strings.Join(parts, "; ")
}

// oneLine 把多行文本压成一行并截断，避免单条日志过长。
func oneLine(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if limit <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}

// compactJSON 把参数/结果压成 JSON 字符串，便于在日志里查看。
func compactJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(raw)
}

func skillNames(skills []messages.Skill) []string {
	names := make([]string, 0, len(skills))
	for _, s := range skills {
		names = append(names, s.Name)
	}
	return names
}
