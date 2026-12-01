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

const (
	digitalTwinResponseSkillName = "digital-twin-response"
	digitalTwinResponseSkillPath = "/root/.codex/skills/digital-twin-response/SKILL.md"
)

// Delegate 将一个通用委派任务投递给在线 Web 执行器并进入 Manager 输入流程。
func (s *Server) Delegate(ctx context.Context, req types.DelegationRequest) (*types.DelegationResult, error) {
	if !s.delegationEnabled.Load() {
		return nil, delegation.ErrDelegationDisabled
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
	mode := req.Mode
	if mode == "" {
		mode = types.DelegationModeRead
	}
	if !mode.Valid() {
		return nil, delegation.ErrExecutorModeUnsupported
	}
	if mode == types.DelegationModeAction && types.DelegationMode(executor.Mode) != types.DelegationModeAction {
		return nil, delegation.ErrExecutorModeUnsupported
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
		Media:     req.Media,
		AgentName: req.AgentName,
		// 分身用户看不到 Web 页面，固定加载回复规范，避免向外部渠道描述界面过程。
		Skills: []types.Skill{{
			Name:        digitalTwinResponseSkillName,
			DisplayName: "数字分身回复",
			Path:        digitalTwinResponseSkillPath,
			Enabled:     true,
		}},
		Delegation: &types.DelegationContext{
			TaskID:   taskID,
			Executor: types.ExecutorWeb,
			TargetID: executor.TargetID,
			Mode:     mode,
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
