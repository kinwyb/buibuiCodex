package cron

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"uuid"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

// runTask 到点执行任务：重新读取任务与会话，构造一条普通入站消息并交回渠道路由。
func (m *Manager) runTask(taskID string) {
	ctx := m.context()
	task, err := m.store.QueryByID(ctx, taskID)
	if err != nil {
		slog.Error("query scheduled task failed", "task_id", taskID, "error", err)
		return
	}
	if task == nil || task.Session == nil {
		slog.Error("scheduled task session not found", "task_id", taskID)
		return
	}

	if err := m.publish(ctx, inboundMessage(task)); err != nil {
		slog.Error("publish scheduled task failed",
			"task_id", task.ID,
			"channel", task.Session.Channel,
			"chat_id", task.Session.ChatID,
			"error", err)
		return
	}
	if task.OneTime {
		if err := m.DeleteTask(taskID); err != nil {
			slog.Warn("delete one-time task failed", "task_id", taskID, "error", err)
		}
	}
}

// publish 优先经渠道入站链路（白名单、数字分身分流等），未注入路由时退回消息总线。
func (m *Manager) publish(ctx context.Context, msg *messages.InputMessage) error {
	if router := m.routerFn(); router != nil {
		return router.PushInputMessage(ctx, msg)
	}
	if m.bus == nil {
		return errors.New("定时任务缺少入站路由与消息总线")
	}
	return m.bus.PushInptMessage(ctx, msg)
}

func (m *Manager) routerFn() InboundRouter {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.router
}

// inboundMessage 把任务转换为与真人消息同构的入站消息；定时触发固定按私聊下发。
func inboundMessage(task *db.Task) *messages.InputMessage {
	session := task.Session
	meta := messages.NewMetaData()
	meta.SetTaskID(task.ID)
	return &messages.InputMessage{
		ID:      "task_" + uuid.NewV4().String(),
		Content: task.Content,
		Sender: &messages.Sender{
			Session:   session.SessionID,
			Channel:   session.Channel,
			AccountID: session.AccountID,
			ChatID:    session.ChatID,
			SenderID:  session.UserID,
			ChatType:  messages.ChatTypeDirect,
		},
		Metadata:  meta,
		Timestamp: time.Now(),
	}
}
