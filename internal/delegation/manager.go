package delegation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

const delegatedReplyTimeout = 10 * time.Second

// Task 一条已委派给执行器、尚未收敛结果的数字分身任务。
type Task struct {
	ReqID     string
	UserID    string
	SessionID string
	Origin    messages.DelegationOrigin
	LastText  string
	CreatedAt time.Time
}

// TaskObserver 数字分身任务与执行器状态变化回调，可为空。
type TaskObserver interface {
	TaskStarted(userID string)
	TaskEnded(userID string)
}

// ResumeRequest 服务重启后恢复数字分身任务所需的上下文。
type ResumeRequest struct {
	ReqID      string
	SessionID  string
	UserID     string
	CreatedAt  time.Time
	Delegation messages.DelegationContext
}

// Recovery 恢复重启前中断的数字分身任务（会话恢复扩展依赖该接口）。
type Recovery interface {
	// ResumeDelegation 确保执行器可用并把任务重新纳入结果回发跟踪，
	// 返回实际使用的委派上下文（TargetID 可能被在线执行器更新）。
	ResumeDelegation(ctx context.Context, req ResumeRequest) (messages.DelegationContext, error)
	// ReplyDelegation 把无需继续执行的任务结果或失败原因回发来源渠道。
	ReplyDelegation(ctx context.Context, origin messages.DelegationOrigin, content string) error
}

// Resumer 由具备恢复能力的执行器适配层实现（WebSocket / twin-runner）。
type Resumer interface {
	ResumeDelegation(ctx context.Context, req ResumeRequest) (messages.DelegationContext, error)
}

// Manager 数字分身任务管理器：登记委派任务、关联 agent 事件、收敛终态并回发来源渠道，
// 同时提供重启恢复接口。执行器适配层只需负责上线与投递，不再内嵌任务状态。
type Manager struct {
	text     TextSender
	canceler Canceler
	resumer  Resumer
	observer TaskObserver
	logger   *slog.Logger
	now      func() time.Time

	mu    sync.Mutex
	tasks map[string]*Task
}

// ManagerOption 是 Manager 的构造选项。
type ManagerOption func(*Manager)

// SetTaskObserver 在构造后设置任务开始/结束回调（如本机 runner 空闲关闭观察者）。
func (m *Manager) SetTaskObserver(observer TaskObserver) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.observer = observer
	m.mu.Unlock()
}

// WithTaskObserver 设置任务开始/结束回调。
func WithTaskObserver(observer TaskObserver) ManagerOption {
	return func(m *Manager) {
		m.observer = observer
	}
}

// WithResumer 注入具备恢复能力的执行器适配层。
func WithResumer(resumer Resumer) ManagerOption {
	return func(m *Manager) {
		m.resumer = resumer
	}
}

// WithManagerClock 注入时钟（测试用）。
func WithManagerClock(now func() time.Time) ManagerOption {
	return func(m *Manager) {
		if now != nil {
			m.now = now
		}
	}
}

// NewManager 创建数字分身任务管理器。text/canceler 可为空。
func NewManager(text TextSender, canceler Canceler, opts ...ManagerOption) *Manager {
	m := &Manager{
		text:     text,
		canceler: canceler,
		logger:   slog.Default(),
		now:      time.Now,
		tasks:    make(map[string]*Task),
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

var _ Recovery = (*Manager)(nil)

// Track 登记一条已受理的委派任务并通知观察者任务开始。
func (m *Manager) Track(task Task) {
	if m == nil || task.ReqID == "" {
		return
	}
	if task.CreatedAt.IsZero() {
		task.CreatedAt = m.now()
	}
	m.mu.Lock()
	m.tasks[task.ReqID] = &task
	observer := m.observer
	m.mu.Unlock()
	if observer != nil {
		observer.TaskStarted(task.UserID)
	}
}

// Drop 丢弃一条未真正投递成功的委派任务（不触发观察者回收）。
func (m *Manager) Drop(reqID string) {
	if m == nil || reqID == "" {
		return
	}
	m.mu.Lock()
	delete(m.tasks, reqID)
	m.mu.Unlock()
}

// HasActiveTask 返回用户是否有尚未结束的数字分身任务。
func (m *Manager) HasActiveTask(userID string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, task := range m.tasks {
		if task.UserID == userID {
			return true
		}
	}
	return false
}

// CancelLatest 停止来源会话（thread 作用域）对应的全部活动委派任务：
// 正在运行的 turn 被中断，排队中的同来源任务直接从队列移除；不影响同 session 下其他来源。
// 被停止任务的受理气泡原地覆盖为停止结果；没有可覆盖气泡（通道不支持流式/已超时）时回发一条普通文本。
// 方法名保留以兼容 ws/runner 的 DelegationTasks 接口。
func (m *Manager) CancelLatest(ctx context.Context, origin messages.DelegationOrigin) (bool, error) {
	if m == nil {
		return false, nil
	}
	m.mu.Lock()
	var matched []*Task
	for reqID, task := range m.tasks {
		if sameDelegationOrigin(task.Origin, origin) {
			matched = append(matched, task)
			delete(m.tasks, reqID)
		}
	}
	observer := m.observer
	canceler := m.canceler
	m.mu.Unlock()
	if len(matched) == 0 {
		return false, nil
	}
	textFallback := false
	for _, task := range matched {
		if observer != nil {
			observer.TaskEnded(task.UserID)
		}
		if !m.finishAck(ctx, task.Origin, stoppedDelegationText) {
			textFallback = true
		}
		if canceler != nil {
			canceler.CancelThread(task.SessionID, task.Origin.ThreadKey(task.SessionID))
		} else {
			m.logger.Warn("delegation canceller unavailable", "task", task.ReqID, "session", task.SessionID)
		}
	}
	if textFallback {
		if m.text == nil {
			m.logger.Warn("数字分身停止提示发送失败",
				"channel", origin.Channel, "chat_id", origin.ChatID, "error", "text sender unavailable")
		} else if err := m.text.SendText(ctx, origin.Channel, origin.ChatID, stoppedDelegationText); err != nil {
			m.logger.Warn("数字分身停止提示发送失败",
				"channel", origin.Channel, "chat_id", origin.ChatID, "error", err)
		}
	}
	return true, nil
}

// Run 订阅消息总线上的 agent 事件并持续收敛数字分身任务，直到 ctx 取消。
func (m *Manager) Run(ctx context.Context, bus *common.MessageBus) {
	if m == nil || bus == nil {
		return
	}
	sub, err := bus.SubEvent()
	if err != nil {
		m.logger.Error("delegation result subscription failed", "error", err)
		return
	}
	defer sub.Close()
	for {
		event, ok := sub.Consume(ctx)
		if !ok {
			return
		}
		m.HandleEvent(ctx, event)
	}
}

// HandleEvent 处理单条 agent 事件：关联任务、记录最后文本并在终态回发来源渠道。
func (m *Manager) HandleEvent(ctx context.Context, event *messages.Event) {
	if m == nil || event == nil || event.ReqID == "" {
		return
	}
	switch event.Type {
	case messages.EventMessageCompleted:
		if event.Message == nil || event.Message.Content == "" {
			return
		}
		m.mu.Lock()
		if task := m.tasks[event.ReqID]; task != nil {
			task.LastText = event.Message.Content
		}
		m.mu.Unlock()
	case messages.EventError:
		if !event.Terminal {
			return
		}
		task, ok := m.take(event.ReqID)
		if !ok {
			return
		}
		content := "分身执行失败"
		if event.Message != nil && event.Message.Content != "" {
			content = "分身执行失败：" + event.Message.Content
		}
		m.sendResult(ctx, task, content)
	case messages.EventUserInput, messages.EventApproval:
		task, ok := m.take(event.ReqID)
		if !ok {
			return
		}
		m.cancelSession(task)
		m.sendResult(ctx, task, "当前任务需要人工确认，请在 Web 页面处理后重新发起")
	case messages.EventFinished:
		task, ok := m.take(event.ReqID)
		if !ok {
			return
		}
		content := task.LastText
		if content == "" {
			content = "任务已完成，但系统未返回文本结果"
		}
		m.sendResult(ctx, task, content)
	}
}

func (m *Manager) take(reqID string) (*Task, bool) {
	m.mu.Lock()
	task, ok := m.tasks[reqID]
	if ok {
		delete(m.tasks, reqID)
	}
	observer := m.observer
	m.mu.Unlock()
	if !ok {
		return nil, false
	}
	if observer != nil {
		observer.TaskEnded(task.UserID)
	}
	return task, true
}

func (m *Manager) cancelSession(task *Task) {
	if m.canceler != nil {
		m.canceler.Cancel(task.SessionID)
		return
	}
	m.logger.Warn("delegation canceller unavailable", "task", task.ReqID, "session", task.SessionID)
}

func (m *Manager) sendResult(ctx context.Context, task *Task, content string) {
	go func() {
		replyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), delegatedReplyTimeout)
		defer cancel()
		if err := m.Reply(replyCtx, task.Origin, content); err != nil {
			m.logger.Error("send delegation result failed",
				"task", task.ReqID, "channel", task.Origin.Channel, "error", err)
		}
	}()
}

// Reply 把文本发回来源渠道，用于结果、恢复结果或失败原因：
// 优先以流式消息覆盖该任务受理时的气泡；没有可覆盖气泡（通道不支持流式/已超时）时退回普通文本。
func (m *Manager) Reply(ctx context.Context, origin messages.DelegationOrigin, content string) error {
	if m == nil || m.text == nil {
		return errors.New("delegation reply sender unavailable")
	}
	if origin.Channel == "" {
		return nil
	}
	if m.finishAck(ctx, origin, content) {
		return nil
	}
	return m.text.SendText(ctx, origin.Channel, origin.ChatID, content)
}

// finishAck 用流式消息把内容覆盖回该任务受理时的气泡（finish=true 后该气泡不可再更新）。
// 没有可覆盖的气泡或发送失败（如超过企业微信 10 分钟更新窗口）返回 false，由调用方退回普通文本。
func (m *Manager) finishAck(ctx context.Context, origin messages.DelegationOrigin, content string) bool {
	if m.text == nil || origin.MessageID == "" {
		return false
	}
	sender, ok := m.text.(StreamReplySender)
	if !ok {
		return false
	}
	if err := sender.SendStream(ctx, origin.Channel, origin.MessageID, delegationStreamID(origin.MessageID), content, true); err != nil {
		m.logger.Warn("数字分身流式回发失败，退回普通文本",
			"channel", origin.Channel, "chat_id", origin.ChatID, "error", err)
		return false
	}
	return true
}

// SetResumer 在装配完成后注入执行器恢复适配层（覆盖构造时的 WithResumer）。
// 需要在会话恢复扫描放行前调用。
func (m *Manager) SetResumer(resumer Resumer) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.resumer = resumer
	m.mu.Unlock()
}

// ResumeDelegation 恢复重启前中断的数字分身任务：确保执行器在线并重新纳入结果回发跟踪。
func (m *Manager) ResumeDelegation(ctx context.Context, req ResumeRequest) (messages.DelegationContext, error) {
	if m == nil {
		return messages.DelegationContext{}, errors.New("数字分身恢复未启用")
	}
	m.mu.Lock()
	resumer := m.resumer
	m.mu.Unlock()
	if resumer == nil {
		return messages.DelegationContext{}, errors.New("数字分身恢复未启用")
	}
	if req.Delegation.Executor != "" && req.Delegation.Executor != messages.ExecutorWeb {
		return messages.DelegationContext{}, fmt.Errorf("不支持的委派执行器 %s", req.Delegation.Executor)
	}
	updated, err := resumer.ResumeDelegation(ctx, req)
	if err != nil {
		return messages.DelegationContext{}, err
	}
	origin := originOf(req.Delegation, updated)
	m.Track(Task{
		ReqID:     req.ReqID,
		UserID:    req.UserID,
		SessionID: req.SessionID,
		Origin:    origin,
		CreatedAt: req.CreatedAt,
	})
	return updated, nil
}

// ReplyDelegation 把无需继续执行的任务结果或失败原因回发来源渠道。
func (m *Manager) ReplyDelegation(ctx context.Context, origin messages.DelegationOrigin, content string) error {
	return m.Reply(ctx, origin, content)
}

func originOf(base, updated messages.DelegationContext) messages.DelegationOrigin {
	if updated.Origin != nil {
		return *updated.Origin
	}
	if base.Origin != nil {
		return *base.Origin
	}
	return messages.DelegationOrigin{}
}

func sameDelegationOrigin(a, b messages.DelegationOrigin) bool {
	return a.Channel == b.Channel &&
		a.AccountID == b.AccountID &&
		a.ChatID == b.ChatID &&
		a.SenderID == b.SenderID
}
