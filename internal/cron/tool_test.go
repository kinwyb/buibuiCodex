package cron

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

func newTestCronManager(t *testing.T) (*Manager, *db.Data) {
	t.Helper()
	storage, err := db.NewSQLiteStorage(filepath.Join(t.TempDir(), "cron-tools.db"))
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	data := db.NewData(storage)
	t.Cleanup(data.Close)
	manager := NewManager(data.Task(), nil)
	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("启动定时任务管理器失败: %v", err)
	}
	t.Cleanup(manager.Stop)
	return manager, data
}

func cronToolMap(t *testing.T, group *tools.ToolGroup) map[string]tools.Tool {
	t.Helper()
	if group == nil || group.Namespace != "cron" {
		t.Fatalf("定时任务工具组不符: %+v", group)
	}
	out := make(map[string]tools.Tool, len(group.Tools))
	for _, tool := range group.Tools {
		out[tool.Name()] = tool
	}
	return out
}

func cronToolState(sessionID string) *common.AgentMessage {
	input := &messages.InputMessage{
		ID:      "req-" + sessionID,
		Content: "帮我定个任务",
		Sender: &messages.Sender{
			Session:   sessionID,
			Channel:   "ws",
			AccountID: "web",
			ChatID:    "chat-" + sessionID,
			SenderID:  "user-" + sessionID,
		},
		Metadata: messages.NewMetaData(),
	}
	return common.NewAgentMessage(input)
}

func TestCronToolsAddListAndDelete(t *testing.T) {
	manager, data := newTestCronManager(t)
	toolMap := cronToolMap(t, manager.Tools())
	state := cronToolState("s-1")
	ctx := context.Background()
	if err := data.Session().SessionSave(ctx, &db.Session{
		SessionID: "s-1", Channel: "ws", AccountID: "web", ChatID: "chat-s-1", UserID: "user-s-1",
	}); err != nil {
		t.Fatalf("保存测试会话失败: %v", err)
	}

	addResult, err := toolMap["task_add"].Execute(ctx, state, map[string]any{
		"cron_expression": "0 0 9 * * *",
		"task_name":       "daily-report",
		"task_desc":       "【定时任务触发】请生成今日经营日报",
	})
	if err != nil {
		t.Fatalf("task_add 失败: %v", err)
	}
	if !strings.Contains(addResult, "定时任务创建成功") {
		t.Fatalf("task_add 返回不符: %q", addResult)
	}

	tasks, err := manager.Tasks()
	if err != nil || len(tasks) != 1 {
		t.Fatalf("任务未保存: %+v err=%v", tasks, err)
	}
	var taskID string
	for id, task := range tasks {
		taskID = id
		if task.SessionID != "s-1" || task.Content != "【定时任务触发】请生成今日经营日报" || !task.Enabled {
			t.Fatalf("任务字段不符: %+v", task)
		}
	}

	listResult, err := toolMap["task_list"].Execute(ctx, state, nil)
	if err != nil {
		t.Fatalf("task_list 失败: %v", err)
	}
	var items []map[string]string
	if err := json.Unmarshal([]byte(listResult), &items); err != nil {
		t.Fatalf("task_list 应返回 JSON: %q err=%v", listResult, err)
	}
	if len(items) != 1 || items[0]["任务ID"] != taskID || items[0]["下次执行时间"] == "" {
		t.Fatalf("task_list 返回不符: %+v", items)
	}

	// 其他会话不能删除该任务
	otherState := cronToolState("s-2")
	if _, err := toolMap["task_delete"].Execute(ctx, otherState, map[string]any{"task_id": taskID}); err == nil ||
		!strings.Contains(err.Error(), "无权删除") {
		t.Fatalf("跨会话删除应被拒绝，实际 %v", err)
	}

	if _, err := toolMap["task_delete"].Execute(ctx, state, map[string]any{"task_id": taskID}); err != nil {
		t.Fatalf("task_delete 失败: %v", err)
	}
	tasks, err = manager.Tasks()
	if err != nil || len(tasks) != 0 {
		t.Fatalf("任务未删除: %+v err=%v", tasks, err)
	}
}

func TestCronToolsValidateParams(t *testing.T) {
	manager, _ := newTestCronManager(t)
	toolMap := cronToolMap(t, manager.Tools())
	state := cronToolState("s-1")
	ctx := context.Background()

	if _, err := toolMap["task_add"].Execute(ctx, state, map[string]any{"task_desc": "x"}); err == nil {
		t.Fatal("缺少 cron_expression 应报错")
	}
	if _, err := toolMap["task_add"].Execute(ctx, state, map[string]any{"cron_expression": "0 0 9 * * *"}); err == nil {
		t.Fatal("缺少 task_desc 应报错")
	}
	if _, err := toolMap["task_add"].Execute(ctx, state, map[string]any{
		"cron_expression": "bad",
		"task_desc":       "x",
	}); err == nil {
		t.Fatal("非法 cron 应报错")
	}
	if _, err := toolMap["task_delete"].Execute(ctx, state, map[string]any{}); err == nil {
		t.Fatal("缺少 task_id 应报错")
	}
}
