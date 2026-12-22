// Package cron 提供定时任务的持久化调度、触发路由与 agent 工具。
//
// 职责拆分：
//   - manager.go：任务 CRUD、cron 表达式校验、调度引擎生命周期；
//   - trigger.go：到点触发时把任务还原成一条普通入站消息；
//   - tool.go：暴露给模型的 task_add / task_list / task_delete 工具。
package cron

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"uuid"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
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

// InboundRouter 把定时任务产生的消息送回所属渠道的入站链路。
// 由渠道管理器实现；未注入时退回消息总线。
type InboundRouter interface {
	PushInputMessage(ctx context.Context, msg *messages.InputMessage) error
}

// Manager 管理定时任务的持久化与调度。
type Manager struct {
	store  db.ITask
	bus    *common.MessageBus
	router InboundRouter

	engine *cron.Cron

	// mu 保护 jobs / started / router 与调度引擎的增删；任务执行不持有它，
	// 避免触发任务反过来删除自身调度时死锁。
	mu      sync.Mutex
	jobs    map[string]cron.EntryID
	started bool

	ctxMu sync.RWMutex
	ctx   context.Context
}

// NewManager 创建定时任务管理器。
func NewManager(store db.ITask, bus *common.MessageBus) *Manager {
	return &Manager{
		store:  store,
		bus:    bus,
		engine: cron.New(cron.WithSeconds()),
		jobs:   make(map[string]cron.EntryID),
	}
}

// SetInboundRouter 注入渠道入站路由，需在 Start 前调用。
func (m *Manager) SetInboundRouter(router InboundRouter) {
	m.mu.Lock()
	m.router = router
	m.mu.Unlock()
}

// Start 加载所有任务并启动调度引擎。重复调用会被忽略。
func (m *Manager) Start(ctx context.Context) error {
	if m == nil || m.store == nil {
		return errors.New("定时任务存储未初始化")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.started {
		return nil
	}
	m.ctxMu.Lock()
	m.ctx = ctx
	m.ctxMu.Unlock()

	tasks, err := m.store.Load(ctx)
	if err != nil {
		return fmt.Errorf("加载定时任务失败: %w", err)
	}
	// 先全部校验再挂载，避免部分任务已调度才发现配置错误。
	for _, task := range tasks {
		if err := ValidateCron(task.Cron); err != nil {
			return fmt.Errorf("任务 %s 配置错误: %w", task.ID, err)
		}
	}
	for _, task := range tasks {
		if err := m.scheduleLocked(task); err != nil {
			for _, id := range m.jobs {
				m.engine.Remove(id)
			}
			clear(m.jobs)
			return err
		}
	}
	m.engine.Start()
	m.started = true
	return nil
}

// Stop 停止调度并移除全部 job；可重复调用。
func (m *Manager) Stop() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if !m.started {
		m.mu.Unlock()
		return
	}
	m.started = false
	for _, id := range m.jobs {
		m.engine.Remove(id)
	}
	clear(m.jobs)
	m.engine.Stop()
	m.mu.Unlock()
}

// AddTask 添加或更新任务。启用任务会立即调度，禁用任务只保存配置。
func (m *Manager) AddTask(task *db.Task) error {
	if task == nil {
		return errors.New("task is nil")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if task.ID == "" {
		task.ID = uuid.NewV4().String()
	}
	if err := ValidateCron(task.Cron); err != nil {
		return err
	}
	// 先落库再换调度：保存失败时现有调度保持不动，任务不会静默停跑。
	if err := m.store.Save(m.context(), task); err != nil {
		return fmt.Errorf("保存定时任务失败: %w", err)
	}
	return m.scheduleLocked(task)
}

// SaveTask 创建或更新任务，供管理端调用。
func (m *Manager) SaveTask(task *db.Task) error {
	return m.AddTask(task)
}

// DeleteTask 删除任务并移除调度。
func (m *Manager) DeleteTask(taskID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if id, ok := m.jobs[taskID]; ok {
		m.engine.Remove(id)
		delete(m.jobs, taskID)
	}
	return m.store.Delete(m.context(), taskID)
}

// Tasks 返回所有定时任务（含已禁用任务）。
func (m *Manager) Tasks() (map[string]*db.Task, error) {
	return m.store.Load(m.context())
}

// NextRun 返回启用任务的下一次触发时间。
func (m *Manager) NextRun(taskID string) (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.jobs[taskID]
	if !ok {
		return time.Time{}, false
	}
	next := m.engine.Entry(id).Next
	if next.IsZero() {
		return time.Time{}, false
	}
	return next, true
}

// scheduleLocked 按任务当前配置挂载或移除调度，调用方需持有 m.mu。
func (m *Manager) scheduleLocked(task *db.Task) error {
	if oldID, exists := m.jobs[task.ID]; exists {
		m.engine.Remove(oldID)
		delete(m.jobs, task.ID)
	}
	if !task.Enabled {
		return nil
	}
	taskID := task.ID
	id, err := m.engine.AddFunc(task.Cron, func() {
		m.runTask(taskID)
	})
	if err != nil {
		return fmt.Errorf("添加失败：Cron表达式错误或不支持 -> %v", err)
	}
	m.jobs[task.ID] = id
	return nil
}

// context 返回当前运行上下文；未 Start 时退回 Background（便于构造期/测试直接操作存储）。
func (m *Manager) context() context.Context {
	m.ctxMu.RLock()
	defer m.ctxMu.RUnlock()
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}
