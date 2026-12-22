package server

import (
	"context"
	"errors"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

const delegatedReplyTimeout = 10 * time.Second

type delegatedTask struct {
	ReqID     string
	UserID    string
	SessionID string
	TargetID  string
	Origin    messages.DelegationOrigin
	LastText  string
	CreatedAt time.Time
	started   bool
}

func (s *Server) trackDelegatedTask(task *delegatedTask) {
	if task.CreatedAt.IsZero() {
		task.CreatedAt = time.Now()
	}
	s.delegationMu.Lock()
	s.delegatedTasks[task.ReqID] = task
	s.delegationMu.Unlock()
}

func (s *Server) startDelegatedTask(task *delegatedTask) {
	s.delegationMu.Lock()
	defer s.delegationMu.Unlock()
	if current, ok := s.delegatedTasks[task.ReqID]; !ok || current != task {
		return
	}
	task.started = true
	if s.opts.DelegationObserver != nil {
		s.opts.DelegationObserver.TaskStarted(task.UserID)
	}
}

// RestoreDelegatedTask 服务重启后把恢复中的数字分身任务重新纳入跟踪，
// 使恢复 turn 的终态仍能按 ReqID 回发原始渠道。
func (s *Server) RestoreDelegatedTask(taskID, userID, sessionID, targetID string, origin *messages.DelegationOrigin, createdAt time.Time) {
	if taskID == "" || origin == nil {
		return
	}
	task := &delegatedTask{
		ReqID:     taskID,
		UserID:    userID,
		SessionID: sessionID,
		TargetID:  targetID,
		Origin:    *origin,
		CreatedAt: createdAt,
	}
	s.trackDelegatedTask(task)
	s.startDelegatedTask(task)
}

// SendDelegationReply 把文本直接发回数字分身来源渠道，用于无法继续执行或补发已完成结果。
func (s *Server) SendDelegationReply(ctx context.Context, origin messages.DelegationOrigin, content string) error {
	if s.opts.DelegationReplies == nil {
		return errors.New("delegation reply sink unavailable")
	}
	return s.opts.DelegationReplies.SendDelegatedText(ctx, origin.Channel, origin.ChatID, content)
}

func (s *Server) notifyTaskEnded(task *delegatedTask) {
	if task.started && s.opts.DelegationObserver != nil {
		s.opts.DelegationObserver.TaskEnded(task.UserID)
	}
}

// CancelLatest 取消来源会话最近创建的活动委派任务。
func (s *Server) CancelLatest(_ context.Context, origin messages.DelegationOrigin) (bool, error) {
	s.delegationMu.Lock()
	var latest *delegatedTask
	for _, task := range s.delegatedTasks {
		if !sameDelegationOrigin(task.Origin, origin) {
			continue
		}
		if latest == nil || task.CreatedAt.After(latest.CreatedAt) {
			latest = task
		}
	}
	if latest == nil {
		s.delegationMu.Unlock()
		return false, nil
	}
	delete(s.delegatedTasks, latest.ReqID)
	s.delegationMu.Unlock()
	s.notifyTaskEnded(latest)

	if s.opts.Canceller != nil {
		s.opts.Canceller.Cancel(latest.SessionID)
	} else {
		s.log.Warn("delegation canceller unavailable", "task", latest.ReqID, "session", latest.SessionID)
	}
	return true, nil
}

func sameDelegationOrigin(a, b messages.DelegationOrigin) bool {
	return a.Channel == b.Channel &&
		a.AccountID == b.AccountID &&
		a.ChatID == b.ChatID &&
		a.SenderID == b.SenderID
}

func (s *Server) dropDelegatedTask(reqID string) {
	s.delegationMu.Lock()
	delete(s.delegatedTasks, reqID)
	s.delegationMu.Unlock()
}

func (s *Server) takeDelegatedTask(reqID string) (*delegatedTask, bool) {
	s.delegationMu.Lock()
	task, ok := s.delegatedTasks[reqID]
	if !ok {
		s.delegationMu.Unlock()
		return nil, false
	}
	delete(s.delegatedTasks, reqID)
	s.delegationMu.Unlock()
	s.notifyTaskEnded(task)
	return task, ok
}

// HasActiveDelegatedTask 返回用户是否有尚未结束的数字分身任务。
func (s *Server) HasActiveDelegatedTask(userID string) bool {
	s.delegationMu.Lock()
	defer s.delegationMu.Unlock()
	for _, task := range s.delegatedTasks {
		if task.UserID == userID {
			return true
		}
	}
	return false
}

func (s *Server) runDelegationResults(ctx context.Context) {
	defer s.delegationWG.Done()
	if s.opts.Bus == nil {
		return
	}
	sub, err := s.opts.Bus.SubscribeEvent()
	if err != nil {
		s.log.Error("delegation result subscription failed", "error", err)
		return
	}
	defer sub.Close()

	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-sub.Channel:
			if !ok {
				return
			}
			s.handleDelegationResult(event)
		}
	}
}

func (s *Server) handleDelegationResult(event *messages.Event) {
	if event == nil || event.ReqID == "" {
		return
	}
	switch event.Type {
	case messages.EventMessageCompleted:
		if event.Message == nil || event.Message.Content == "" {
			return
		}
		s.delegationMu.Lock()
		if task := s.delegatedTasks[event.ReqID]; task != nil {
			task.LastText = event.Message.Content
		}
		s.delegationMu.Unlock()
	case messages.EventError:
		if !event.Terminal {
			return
		}
		task, ok := s.takeDelegatedTask(event.ReqID)
		if !ok {
			return
		}
		content := "分身执行失败"
		if event.Message != nil && event.Message.Content != "" {
			content = "分身执行失败：" + event.Message.Content
		}
		s.sendDelegatedResult(task, content)
	case messages.EventUserInput, messages.EventApproval:
		task, ok := s.takeDelegatedTask(event.ReqID)
		if !ok {
			return
		}
		if s.opts.Canceller != nil {
			s.opts.Canceller.Cancel(task.SessionID)
		} else {
			s.log.Warn("delegation canceller unavailable", "task", task.ReqID, "session", task.SessionID)
		}
		s.sendDelegatedResult(task, "当前任务需要人工确认，请在 Web 页面处理后重新发起")
	case messages.EventFinished:
		task, ok := s.takeDelegatedTask(event.ReqID)
		if !ok {
			return
		}
		content := task.LastText
		if content == "" {
			content = "任务已完成，但系统未返回文本结果"
		}
		s.sendDelegatedResult(task, content)
	}
}

func (s *Server) sendDelegatedResult(task *delegatedTask, content string) {
	if s.opts.DelegationReplies == nil {
		s.log.Warn("delegation reply sink unavailable", "task", task.ReqID, "target", task.TargetID)
		return
	}
	go func() {
		parent := s.ctx
		if parent == nil {
			parent = context.Background()
		}
		ctx, cancel := context.WithTimeout(parent, delegatedReplyTimeout)
		defer cancel()
		if err := s.opts.DelegationReplies.SendDelegatedText(ctx, task.Origin.Channel, task.Origin.ChatID, content); err != nil {
			s.log.Error("send delegation result failed", "task", task.ReqID, "channel", task.Origin.Channel, "error", err)
		}
	}()
}
