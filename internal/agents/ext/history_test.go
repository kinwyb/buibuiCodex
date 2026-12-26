package ext

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

// setupHistoryFixture 准备一条带 JSONL 会话文件的 codex 根目录与 thread 记录。
func setupHistoryFixture(t *testing.T) (db.ISession, string) {
	t.Helper()
	ctx := context.Background()
	store := newTestSessionDB(t)
	root := t.TempDir()
	now := time.Now()
	sessionDir := filepath.Join(root, "sessions",
		fmt.Sprintf("%d/%02d/%02d", now.Year(), int(now.Month()), now.Day()))
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		t.Fatalf("创建 session 目录失败: %v", err)
	}
	lines := []string{
		`{"type":"response_item","payload":{"type":"message","role":"user","turn_id":"turn-1","content":[{"type":"input_text","text":"你好"}]}}`,
		`{"type":"response_item","payload":{"type":"function_call","turn_id":"turn-1","name":"order_query","call_id":"call_1","arguments":"{}"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","turn_id":"turn-1","call_id":"call_1","output":"订单正常"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","turn_id":"turn-1","content":[{"type":"output_text","text":"查到订单了"}]}}`,
	}
	file := filepath.Join(sessionDir, "rollout-2026-12-21-th-1.jsonl")
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")), 0644); err != nil {
		t.Fatalf("写入会话文件失败: %v", err)
	}
	if err := store.ThreadSave(ctx, &db.SessionThread{
		ThreadID: "th-1", SessionID: "s-1", Agent: "codex", CreateTime: now, LastUpdate: now,
	}); err != nil {
		t.Fatalf("保存 thread 失败: %v", err)
	}
	return store, root
}

func TestHistoryExtensionInjectsHistoryForNewThread(t *testing.T) {
	ctx := context.Background()
	store, root := setupHistoryFixture(t)

	ext := NewHistoryExtension(root, store, 5)
	state := newTestState("req-1", "s-1", "继续")
	if err := ext.BeforePrompt(ctx, state, &fakeAgent{id: "codex"}); err != nil {
		t.Fatalf("BeforePrompt 失败: %v", err)
	}
	content := state.Input.Content
	for _, want := range []string{
		"<history>",
		"User: 你好",
		"order_query({})",
		"订单正常",
		"Assistant: 查到订单了",
		"</history>",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("历史摘要缺少 %q: %q", want, content)
		}
	}
	if !strings.HasSuffix(content, "</history>\n继续") {
		t.Fatalf("历史摘要应前置并保留用户正文: %q", content)
	}
}

type workspaceAgent struct {
	*fakeAgent
	workspace string
}

func (a *workspaceAgent) WorkSpace() string { return a.workspace }

// 未显式配置 CodexRoot 时，按 agent 工作区推导 <WorkSpace>/root。
func TestHistoryExtensionResolvesPerAgentWorkspaceRoot(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	workspace := t.TempDir()
	now := time.Now()
	sessionDir := filepath.Join(workspace, "root", "sessions",
		fmt.Sprintf("%d/%02d/%02d", now.Year(), int(now.Month()), now.Day()))
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		t.Fatalf("创建 session 目录失败: %v", err)
	}
	line := `{"type":"response_item","payload":{"type":"message","role":"user","turn_id":"turn-1","content":[{"type":"input_text","text":"旧问题"}]}}`
	if err := os.WriteFile(filepath.Join(sessionDir, "rollout-th-1.jsonl"), []byte(line), 0644); err != nil {
		t.Fatalf("写入会话文件失败: %v", err)
	}
	if err := store.ThreadSave(ctx, &db.SessionThread{
		ThreadID: "th-1", SessionID: "s-1", Agent: "codex", CreateTime: now, LastUpdate: now,
	}); err != nil {
		t.Fatalf("保存 thread 失败: %v", err)
	}

	ext := NewHistoryExtension("", store, 5)
	state := newTestState("req-1", "s-1", "继续")
	agent := &workspaceAgent{fakeAgent: &fakeAgent{id: "codex"}, workspace: workspace}
	if err := ext.BeforePrompt(ctx, state, agent); err != nil {
		t.Fatalf("BeforePrompt 失败: %v", err)
	}
	if !strings.Contains(state.Input.Content, "User: 旧问题") {
		t.Fatalf("应按 agent 工作区读取历史: %q", state.Input.Content)
	}
}

func TestHistoryExtensionSkipsWhenThreadBoundOrNoHistory(t *testing.T) {
	ctx := context.Background()
	store, root := setupHistoryFixture(t)
	ext := NewHistoryExtension(root, store, 5)

	bound := newTestState("req-1", "s-1", "继续")
	bound.Input.Metadata.SetThreadID("th-1")
	if err := ext.BeforePrompt(ctx, bound, &fakeAgent{id: "codex"}); err != nil {
		t.Fatalf("BeforePrompt 失败: %v", err)
	}
	if bound.Input.Content != "继续" {
		t.Fatalf("已有 thread 不应注入历史: %q", bound.Input.Content)
	}

	noHistory := newTestState("req-2", "s-1", "继续")
	noHistory.Input.Metadata.SetNoHistory(true)
	if err := ext.BeforePrompt(ctx, noHistory, &fakeAgent{id: "codex"}); err != nil {
		t.Fatalf("BeforePrompt 失败: %v", err)
	}
	if noHistory.Input.Content != "继续" {
		t.Fatalf("no_history 不应注入历史: %q", noHistory.Input.Content)
	}
}

func TestHistoryExtensionScopesDelegatedHistoryByOrigin(t *testing.T) {
	ctx := context.Background()
	store := newTestSessionDB(t)
	root := t.TempDir()
	now := time.Now()
	sessionDir := filepath.Join(root, "sessions",
		fmt.Sprintf("%d/%02d/%02d", now.Year(), int(now.Month()), now.Day()))
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		t.Fatalf("创建 session 目录失败: %v", err)
	}
	lines := []string{
		`{"type":"response_item","payload":{"type":"message","role":"user","turn_id":"turn-1","content":[{"type":"input_text","text":"来源A的问题"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","turn_id":"turn-1","content":[{"type":"output_text","text":"来源A的回答"}]}}`,
	}
	if err := os.WriteFile(filepath.Join(sessionDir, "rollout-th-a.jsonl"), []byte(strings.Join(lines, "\n")), 0644); err != nil {
		t.Fatalf("写入会话文件失败: %v", err)
	}
	originA := newDelegatedState("req-a0", "twin-s", "先前问题", "acc-a")
	if err := store.ThreadSave(ctx, &db.SessionThread{
		ThreadID:   "th-a",
		SessionID:  "twin-s",
		ThreadKey:  messages.ThreadKey(originA.SessionID, originA.Input),
		Agent:      "codex",
		CreateTime: now,
		LastUpdate: now,
	}); err != nil {
		t.Fatalf("保存 thread 失败: %v", err)
	}

	ext := NewHistoryExtension(root, store, 5)
	agent := &fakeAgent{id: "codex"}

	// 来源 A 新 thread 首轮应注入自己的历史。
	stateA := newDelegatedState("req-a1", "twin-s", "继续", "acc-a")
	if err := ext.BeforePrompt(ctx, stateA, agent); err != nil {
		t.Fatalf("BeforePrompt A 失败: %v", err)
	}
	if !strings.Contains(stateA.Input.Content, "来源A的问题") {
		t.Fatalf("来源 A 应注入自己的历史: %q", stateA.Input.Content)
	}

	// 同 session 的来源 B 不应注入来源 A 的历史。
	stateB := newDelegatedState("req-b1", "twin-s", "继续", "acc-b")
	if err := ext.BeforePrompt(ctx, stateB, agent); err != nil {
		t.Fatalf("BeforePrompt B 失败: %v", err)
	}
	if stateB.Input.Content != "继续" {
		t.Fatalf("来源 B 不应注入来源 A 的历史: %q", stateB.Input.Content)
	}
}
