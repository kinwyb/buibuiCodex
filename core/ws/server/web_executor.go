package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/kinwyb/buibuiCodex/core/delegation"
	"github.com/kinwyb/buibuiCodex/core/types"
)

// Delegate 将一个通用委派任务投递给在线 Web 执行器并进入 Manager 输入流程。
func (s *Server) Delegate(ctx context.Context, req types.DelegationRequest) (*types.DelegationResult, error) {
	if !s.opts.Delegation.IsEnabled() {
		return nil, delegation.ErrDelegationDisabled
	}
	if !s.opts.Delegation.AllowsChannel(req.Origin.Channel) {
		return nil, delegation.ErrChannelDenied
	}
	if strings.TrimSpace(req.UserID) == "" {
		return nil, delegation.ErrIdentityInvalid
	}
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return nil, delegation.ErrContentRequired
	}
	executor, ok := s.hub.ActiveExecutor(req.UserID)
	if !ok {
		return nil, delegation.ErrTargetUnavailable
	}
	if s.opts.Bus == nil {
		return nil, errors.New("delegation message bus is unavailable")
	}

	taskID := uuid.NewString()
	msg := &types.InputMessage{
		ID:        taskID,
		Session:   executor.SessionID,
		Channel:   s.opts.Channel,
		AccountID: req.UserID,
		SenderID:  req.UserID,
		ChatID:    "twin_" + executor.TargetID,
		Content:   content,
		AgentName: req.AgentName,
		Delegation: &types.DelegationContext{
			TaskID:   taskID,
			Executor: types.ExecutorWeb,
			TargetID: executor.TargetID,
			Mode:     types.DelegationModeRead,
			Origin:   req.Origin,
		},
	}
	task := &delegatedTask{
		ReqID:     taskID,
		UserID:    req.UserID,
		SessionID: executor.SessionID,
		TargetID:  executor.TargetID,
		Origin:    req.Origin,
	}
	s.trackDelegatedTask(task)
	if err := s.opts.Bus.PublishInput(ctx, msg); err != nil {
		s.dropDelegatedTask(taskID)
		return nil, fmt.Errorf("publish delegated input: %w", err)
	}
	return &types.DelegationResult{
		TaskID:    taskID,
		SessionID: executor.SessionID,
		AckText:   "已转给在线数字分身，正在执行",
	}, nil
}

// CancelLatest 任务取消映射在后续结果关联阶段实现。
func (s *Server) CancelLatest(context.Context, types.DelegationOrigin) (bool, error) {
	return false, nil
}
