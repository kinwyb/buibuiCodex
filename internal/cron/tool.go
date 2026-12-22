package cron

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

// tools 接口编译期断言。
var (
	_ tools.Tool = (*addTaskTool)(nil)
	_ tools.Tool = (*listTaskTool)(nil)
	_ tools.Tool = (*deleteTaskTool)(nil)
)

// Tools 返回定时任务工具组（task_add / task_list / task_delete）。
func (m *Manager) Tools() *tools.ToolGroup {
	return &tools.ToolGroup{
		Namespace: "cron",
		Desc:      "定时任务相关工具，允许添加、查询、删除定时任务",
		Tools: []tools.Tool{
			&addTaskTool{tm: m},
			&listTaskTool{tm: m},
			&deleteTaskTool{tm: m},
		},
	}
}

// addTaskTool 创建或修改定时任务。
type addTaskTool struct {
	tm *Manager
}

func (a *addTaskTool) Name() string { return "task_add" }

func (a *addTaskTool) Description() string {
	return `当用户想要创建、安排、添加一个新的定时任务，或者修改已有任务的执行时间时调用。该工具负责将用户的自然语言时间描述（如'每天早上8点'）转化为标准的系统定时任务。

【⚠️绝对警告】如果是单次执行任务（is_once=true），大模型必须严格基于系统最新给出的 'Current Time' 进行加减计算！严禁使用历史对话中的旧时间。如果由于使用了历史错误时间导致推算出已经过去的时间点（例如推算出了昨天的时间），系统将直接崩溃报错并判定你任务失败。请在计算前在内心仔细校对当前的年、月、日、时、分。

【⚠️重要说明 - task_desc 参数】
task_desc 参数不仅是任务描述，它会在定时任务触发时作为 prompt 直接发送给大模型执行。因此：
1. 必须包含明确的执行指令，告诉大模型"做什么"而不是"是什么"
2. 必须说明触发场景（如"定时提醒已触发"）
3. 必须包含具体的执行动作和输出内容
4. 避免使用模糊的描述，如"提醒用户喝水"，应该写成"请直接发送消息提醒用户：该喝水了！"

正确示例：
✅ "【定时提醒触发】现在是早上9点，请直接发送消息提醒用户：该喝水了！保持身体健康，记得补充水分哦～"
✅ "【定时任务触发】请查询今天的生产进度数据，并将结果发送给用户"
❌ "提醒用户喝水"（太模糊，大模型可能误解为要创建新任务）
❌ "每天早上9点提醒喝水"（这是任务描述，不是执行指令）
`
}

func (a *addTaskTool) Parameters() tools.ToolInput {
	return tools.ToolInput{
		Type: "object",
		Properties: map[string]tools.ToolProperties{
			"cron_expression": {
				Type:        "string",
				Description: "标准的 6 位 Linux Crontab 表达式，精确到秒。格式严格为：'秒 分 时 天 月 周'（例如：'0 0 8 * * *' 表示每天早上 8:00:00 执行；'*/5 * * * * *' 表示每 5 秒执行一次）。大模型必须根据用户的自然语言意图，自行计算并转化为这种 6 位格式。",
			},
			"task_name": {
				Type:        "string",
				Description: "被触发任务的唯一英文标识符（Key）。大模型必须从用户的意图或系统上下文中推导或匹配",
			},
			"task_desc": {
				Type:        "string",
				Description: "用户创建此任务的意图描述，该描述会在任务触发时作为prompt给到大模型用于解决用户定时的需求，所以必须包含明确的执行指令，告诉大模型\"做什么\"而不是\"是什么\"",
			},
			"is_once": {
				Type:        "boolean",
				Description: "指示该任务是否为‘单次/一次性执行’的任务。true 表示只在指定时间执行一次（执行完后系统会自动销毁），false 表示周期性循环执行（默认值）。",
			},
		},
		Required: []string{"cron_expression", "task_desc"},
	}
}

func (a *addTaskTool) Execute(_ context.Context, state *common.AgentMessage, params map[string]any) (string, error) {
	cronExpr := stringParam(params, "cron_expression")
	if cronExpr == "" {
		return "", errors.New("cron_expression is required")
	}
	taskDesc := stringParam(params, "task_desc")
	if taskDesc == "" {
		return "", errors.New("task_desc is required")
	}
	taskName := stringParam(params, "task_name")
	if taskName == "" {
		taskName = fmt.Sprintf("task_%d", rand.Int31())
	}
	sessionID := sessionIDOf(state)
	if sessionID == "" {
		return "", errors.New("缺少会话上下文")
	}
	task := &db.Task{
		Name:      taskName,
		Enabled:   true,
		OneTime:   boolParam(params, "is_once"),
		Cron:      cronExpr,
		SessionID: sessionID,
		Content:   taskDesc,
	}
	if err := a.tm.AddTask(task); err != nil {
		return "", err
	}
	return "定时任务创建成功,任务ID:[" + task.ID + "]", nil
}

// listTaskTool 查询当前会话下的定时任务。
type listTaskTool struct {
	tm *Manager
}

func (l *listTaskTool) Name() string { return "task_list" }

func (l *listTaskTool) Description() string {
	return "当用户想要查看、列出、查询当前系统中已经存在的定时任务时调用。或者用户想要删除任务时调用获取任务ID用于删除。"
}

func (l *listTaskTool) Parameters() tools.ToolInput {
	return tools.ToolInput{Type: "object"}
}

func (l *listTaskTool) Execute(ctx context.Context, state *common.AgentMessage, _ map[string]any) (string, error) {
	sessionID := sessionIDOf(state)
	if sessionID == "" {
		return "", errors.New("缺少会话上下文")
	}
	tasks, err := l.tm.store.TaskQueryBySessionID(ctx, sessionID)
	if err != nil {
		return "", err
	}
	items := make([]map[string]string, 0, len(tasks))
	for _, task := range tasks {
		item := map[string]string{
			"任务ID": task.ID,
			"任务名称": task.Name,
			"任务内容": task.Content,
		}
		if next, ok := l.tm.NextRun(task.ID); ok {
			item["下次执行时间"] = next.Format(time.DateTime)
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return "没有任务", nil
	}
	data, err := json.Marshal(items)
	if err != nil {
		return "", fmt.Errorf("任务信息序列化失败：%w", err)
	}
	return string(data), nil
}

// deleteTaskTool 删除当前会话下的定时任务。
type deleteTaskTool struct {
	tm *Manager
}

func (d *deleteTaskTool) Name() string { return "task_delete" }

func (d *deleteTaskTool) Description() string {
	return "当用户想要删除当前系统中已经存在的定时任务时调用。根据用户描述先用cron_task_list获取任务列表拿到要删除任务的ID再调用该工具删除"
}

func (d *deleteTaskTool) Parameters() tools.ToolInput {
	return tools.ToolInput{
		Type: "object",
		Properties: map[string]tools.ToolProperties{
			"task_id": {
				Type:        "string",
				Description: "任务的ID，可以通过cron_task_list工具获取",
			},
		},
		Required: []string{"task_id"},
	}
}

func (d *deleteTaskTool) Execute(ctx context.Context, state *common.AgentMessage, params map[string]any) (string, error) {
	taskID := stringParam(params, "task_id")
	if taskID == "" {
		return "", errors.New("task_id is required")
	}
	sessionID := sessionIDOf(state)
	if sessionID == "" {
		return "", errors.New("缺少会话上下文")
	}
	task, err := d.tm.store.QueryByID(ctx, taskID)
	if err != nil {
		return "", err
	}
	if task != nil && task.SessionID != sessionID {
		return "", errors.New("无权删除该任务")
	}
	if err := d.tm.DeleteTask(taskID); err != nil {
		return "", err
	}
	return "删除成功", nil
}

func stringParam(params map[string]any, key string) string {
	value, _ := params[key].(string)
	return value
}

func boolParam(params map[string]any, key string) bool {
	value, _ := params[key].(bool)
	return value
}

// sessionIDOf 取当前轮次的会话 ID，工具只允许操作本会话创建的任务。
func sessionIDOf(state *common.AgentMessage) string {
	if state == nil {
		return ""
	}
	if state.SessionID != "" {
		return state.SessionID
	}
	if state.Input != nil && state.Input.Sender != nil {
		return state.Input.Sender.SessionID()
	}
	return ""
}
