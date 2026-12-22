package cron

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/kinwyb/buibuiCodex/core/db"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/robfig/cron/v3"
)

var taskParser = cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// ValidateCron 校验 6 位秒级 cron 表达式。
func ValidateCron(expr string) error {
	if strings.TrimSpace(expr) == "" {
		return fmt.Errorf("Cron 表达式不能为空")
	}
	if _, err := taskParser.Parse(expr); err != nil {
		return fmt.Errorf("Cron 表达式错误或不支持: %w", err)
	}
	return nil
}

type Manager struct {
	store      db.ITask
	cronEngine *cron.Cron
	jobMap     map[string]cron.EntryID
	mu         sync.Mutex
	bus        *common.MessageBus
	router     InboundRouter
	ctx        context.Context
}

// InboundRouter 把定时任务产生的消息送回所属渠道的入站链路。
//
// 由渠道管理器实现；未注入时退回消息总线。
type InboundRouter interface {
	PublishInbound(ctx context.Context, msg *messages.InputMessage) error
}

func NewManager(ctx context.Context, store db.ITask, bus *common.MessageBus) *Manager {
	c := cron.New(cron.WithSeconds()) // 开启秒级支持
	return &Manager{
		store:      store,
		jobMap:     make(map[string]cron.EntryID),
		cronEngine: c,
		bus:        bus,
		ctx:        ctx,
	}
}

// SetInboundRouter 注入渠道入站路由，需在 Start 前调用。
func (m *Manager) SetInboundRouter(router InboundRouter) {
	m.router = router
}

func (m *Manager) Start() error {
	m.cronEngine.Start()
	taskMap, err := m.store.Load(m.ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, task := range taskMap {
		if err := ValidateCron(task.Cron); err != nil {
			return err
		}
		if err := m.scheduleLocked(task); err != nil {
			return err
		}
	}
	return nil
}

// AddTask 添加或更新任务。启用任务会立即调度，禁用任务只保存配置。
func (m *Manager) AddTask(task *db.Task) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if task.ID == "" {
		task.ID = uuid.New().String()
	}
	if err := ValidateCron(task.Cron); err != nil {
		return err
	}

	// 先落库再换调度：保存失败时现有调度保持不动，任务不会静默停跑。
	if err := m.store.Save(m.ctx, task); err != nil {
		return fmt.Errorf("保存定时任务失败: %w", err)
	}
	return m.scheduleLocked(task)
}

// scheduleLocked 按任务当前配置挂载或移除调度，调用方需持有 m.mu。
func (m *Manager) scheduleLocked(task *db.Task) error {
	// 修改时先移除旧调度，再按新配置重新挂载。
	if oldID, exists := m.jobMap[task.ID]; exists {
		m.cronEngine.Remove(oldID)
		delete(m.jobMap, task.ID)
	}
	if !task.Enabled {
		return nil
	}
	id, err := m.cronEngine.AddFunc(task.Cron, func() {
		m.executeRealLogic(task)
	})
	if err != nil {
		return fmt.Errorf("添加失败：Cron表达式错误或不支持 -> %v", err)
	}
	m.jobMap[task.ID] = id
	return nil
}

// SaveTask 创建或更新任务，供管理端调用。
func (m *Manager) SaveTask(task *db.Task) error {
	return m.AddTask(task)
}

// DeleteTask 删除任务
func (m *Manager) DeleteTask(taskID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	id, exists := m.jobMap[taskID]
	if exists {
		// 从 cron 引擎中彻底移除
		m.cronEngine.Remove(id)
		// 从映射表中删除
		delete(m.jobMap, taskID)
	}
	return m.store.Delete(m.ctx, taskID)
}

// Tasks 获取所有定时任务，包括已禁用的任务。
func (m *Manager) Tasks() (map[string]*db.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.store.Load(m.ctx)
}

// NextRun 返回启用任务的下一次触发时间。
func (m *Manager) NextRun(taskID string) (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.jobMap[taskID]
	if !ok {
		return time.Time{}, false
	}
	next := m.cronEngine.Entry(id).Next
	if next.IsZero() {
		return time.Time{}, false
	}
	return next, true
}

func (m *Manager) executeRealLogic(task *db.Task) {
	slog.Info("【定时触发】正在执行任务:" + task.Name)
	fullTaskInfo, err := m.store.QueryByID(m.ctx, task.ID)
	if err != nil {
		slog.Error("task info query err", "error", err)
		return
	} else if fullTaskInfo.Session == nil {
		slog.Error("task session query fail")
		return
	}
	metadata := messages.NewMetaData()
	metadata.SetTaskID(task.ID)
	inbound := &messages.InputMessage{
		ID: fmt.Sprintf("task_%s", uuid.NewV4().String()),
		Sender: &messages.Sender{
			Session:   fullTaskInfo.Session.SessionID,
			Channel:   fullTaskInfo.Session.Channel,
			AccountID: fullTaskInfo.Session.AccountID,
			SenderID:  fullTaskInfo.Session.UserID,
			ChatID:    fullTaskInfo.Session.ChatID,
			ChatType:  messages.ChatTypeDirect, // 定时触发固定按私聊下发
		},
		Content:   task.Content,
		Metadata:  metadata,
		Timestamp: time.Now(),
	}

	// 与真人消息走同一条入站链路（白名单、数字分身分流等）；
	// 未注入路由或来源不是注册渠道时退回消息总线。
	if m.router != nil {
		err = m.router.PublishInbound(context.Background(), inbound)
	} else {
		err = m.bus.PushInptMessage(context.Background(), inbound)
	}
	if err != nil {
		slog.Error("Failed to publish scheduled task",
			"task_id", task.ID,
			"channel", fullTaskInfo.Session.Channel,
			"chat_id", fullTaskInfo.Session.ChatID,
			"sender_id", fullTaskInfo.Session.UserID,
			"error", err)
		return
	}
	if task.OneTime { //单次任务，执行之后就直接删除
		m.DeleteTask(task.ID)
	}
}

// Tools 返回定时任务相关工具，由 core.Manager 统一注册到工具组。
func (m *Manager) Tools() []tools.Tool {
	return []tools.Tool{&addTaskTool{tm: m}, &listTaskTool{tm: m}, &deleteTaskTool{tm: m}}
}

func (m *Manager) Stop() {
	m.cronEngine.Stop()
}
