package runtime

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestLogTurnEventSkipsDeltaAndSummarizesFields(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))

	delta := messages.NewEvent(messages.EventMessageDelta)
	delta.Message = &messages.Message{Role: messages.RoleAssistant, Content: "在"}
	logTurnEvent(log, "req-1", delta)
	if buf.Len() != 0 {
		t.Fatalf("增量事件不应记录: %q", buf.String())
	}

	msg := messages.NewEvent(messages.EventMessageCompleted)
	msg.Message = &messages.Message{
		Role:             messages.RoleAssistant,
		Content:          "第一行\n第二行",
		ReasoningContent: "先想一下",
	}
	logTurnEvent(log, "req-1", msg)
	out := buf.String()
	for _, want := range []string{"turn.event", "reqID=req-1", "type=message_completed", "content=\"第一行 第二行\"", "reasoning=先想一下"} {
		if !strings.Contains(out, want) {
			t.Fatalf("日志缺少 %q: %s", want, out)
		}
	}

	buf.Reset()
	tool := messages.NewEvent(messages.EventToolStart)
	tool.Message = &messages.Message{
		Role: messages.RoleTool,
		ToolCalls: []messages.ToolCall{{
			Name: "ui_observe", Params: `{"k":"v"}`, Result: "ok",
		}},
	}
	logTurnEvent(log, "req-1", tool)
	if out := buf.String(); !strings.Contains(out, `tools="ui_observe({\"k\":\"v\"}) => ok"`) {
		t.Fatalf("工具摘要不符: %s", out)
	}

	buf.Reset()
	approval := messages.NewEvent(messages.EventApproval)
	approval.Message = &messages.Message{
		Approval: &messages.MessageApproval{
			Method:   "exec",
			Reason:   "执行命令",
			Commands: []string{"ls", "pwd"},
		},
	}
	logTurnEvent(log, "req-1", approval)
	for _, want := range []string{"method=exec", "approval=执行命令", `commands="ls; pwd"`} {
		if out := buf.String(); !strings.Contains(out, want) {
			t.Fatalf("审批日志缺少 %q: %s", want, out)
		}
	}

	buf.Reset()
	usage := messages.NewEvent(messages.EventTokenUsage)
	usage.Usage = &messages.TokenUsage{Total: messages.TokenDetail{InputTokens: 10, OutputTokens: 20, TotalTokens: 30}}
	logTurnEvent(log, "req-1", usage)
	if out := buf.String(); !strings.Contains(out, `tokens="in=10 out=20 total=30"`) {
		t.Fatalf("用量日志不符: %s", out)
	}
}

func TestOneLineCollapsesAndTruncates(t *testing.T) {
	got := oneLine(" a\n\tb  c ", 3)
	if got != "a b…" {
		t.Fatalf("oneLine = %q", got)
	}
	if got := compactJSON(map[string]any{"k": "v"}); got != `{"k":"v"}` {
		t.Fatalf("compactJSON = %q", got)
	}
}
