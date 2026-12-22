package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

const (
	digitalTwinResponseSkillName = "digital-twin-response"
	digitalTwinResponseSkillPath = "/root/.codex/skills/digital-twin-response/SKILL.md"
)

// ValidateDelegationRequest 校验委派请求的公共入参。
func ValidateDelegationRequest(req *messages.DelegationRequest) error {
	if req == nil {
		return messages.ErrContentRequired
	}
	if strings.TrimSpace(req.UserID) == "" {
		return messages.ErrIdentityInvalid
	}
	if strings.TrimSpace(req.Content) == "" {
		return messages.ErrContentRequired
	}
	mode := req.Mode
	if mode == "" {
		mode = messages.DelegationModeRead
	}
	if !mode.Valid() {
		return messages.ErrExecutorModeUnsupported
	}
	return nil
}

// Delegate 将一个通用委派任务投递给在线 Web 执行器并进入 Manager 输入流程。
func (s *Server) Delegate(ctx context.Context, req *messages.DelegationRequest) (*messages.DelegationResult, error) {
	if !s.delegationEnabled.Load() {
		return nil, messages.ErrDelegationDisabled
	}
	if err := ValidateDelegationRequest(req); err != nil {
		return nil, err
	}
	content := strings.TrimSpace(req.Content)
	executor, ok := s.hub.ActiveExecutor(req.UserID)
	if !ok {
		return nil, messages.ErrTargetUnavailable
	}
	mode := req.Mode
	if mode == "" {
		mode = messages.DelegationModeRead
	}
	if mode == messages.DelegationModeAction && messages.DelegationMode(executor.Mode) != messages.DelegationModeAction {
		return nil, messages.ErrExecutorModeUnsupported
	}
	if s.opts.Bus == nil {
		return nil, errors.New("delegation message bus is unavailable")
	}

	taskID := uuid.NewString()
	origin := req.Origin
	msg := &messages.InputMessage{
		ID: taskID,
		Sender: &messages.Sender{
			Session:   executor.SessionID,
			Channel:   s.opts.Channel,
			AccountID: req.UserID,
			SenderID:  req.UserID,
			ChatID:    "twin_" + executor.TargetID,
		},
		Content:   content,
		Media:     req.Media,
		AgentName: req.AgentName,
		// 分身用户看不到 Web 页面，固定加载回复规范，避免向外部渠道描述界面过程。
		Skills: []messages.Skill{{
			Name:        digitalTwinResponseSkillName,
			DisplayName: "数字分身回复",
			Path:        digitalTwinResponseSkillPath,
			Enabled:     true,
		}},
		Delegation: &messages.DelegationContext{
			TaskID:   taskID,
			Executor: messages.ExecutorWeb,
			TargetID: executor.TargetID,
			Mode:     mode,
			Origin:   &origin,
		},
	}
	if err := s.opts.Bus.PushInptMessage(ctx, msg); err != nil {
		return nil, fmt.Errorf("publish delegated input: %w", err)
	}
	return &messages.DelegationResult{
		TaskID:    taskID,
		SessionID: executor.SessionID,
		AckText:   "已转给在线数字分身，正在执行",
	}, nil
}

// CancelLatest 取消来源会话最近创建的活动委派任务。
// 任务状态由 internal/delegation.Manager 统一维护，这里透传以便作为执行器兜底。
func (s *Server) CancelLatest(ctx context.Context, _ messages.ExecutorType, origin messages.DelegationOrigin) (bool, error) {
	if s.opts.DelegationTasks == nil {
		return false, nil
	}
	return s.opts.DelegationTasks.CancelLatest(ctx, origin)
}

// HasActiveDelegatedTask 返回用户是否有尚未结束的数字分身任务。
func (s *Server) HasActiveDelegatedTask(userID string) bool {
	return s.opts.DelegationTasks != nil && s.opts.DelegationTasks.HasActiveTask(userID)
}
