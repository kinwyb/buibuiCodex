package server

import (
	"context"
	"slices"

	"github.com/kinwyb/buibuiCodex/core/ws/conn"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

const executorBridgeVersion = 1

var defaultExecutorCapabilities = []string{"ui.observe", "ui.navigate", "ui.act"}

// handleExecutorReady 将当前浏览器标签页注册为用户的 Web 数字分身执行器。
func (s *Server) handleExecutorReady(_ context.Context, c *conn.Client, env *protocol.Envelope) {
	if !s.delegationEnabled.Load() {
		c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeDigitalTwinDisabled, Message: "数字分身未启用"})
		return
	}
	var data protocol.ExecutorReadyData
	if err := env.DecodeData(&data); err != nil {
		c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeBadRequest, Message: "执行器参数解析失败", Detail: err.Error()})
		return
	}
	if data.TargetID == "" || data.TargetID != c.ViewerID() {
		c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeExecutorTargetMismatch, Message: "执行器标识不一致"})
		return
	}
	mode := messages.DelegationMode(data.Mode)
	if mode == "" {
		mode = messages.DelegationModeRead
	}
	if !mode.Valid() {
		c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeBadRequest, Message: "不支持的执行器模式"})
		return
	}
	if !data.UIReady || data.BridgeVersion != executorBridgeVersion {
		c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeExecutorNotReady, Message: "页面桥尚未就绪"})
		return
	}
	if active, ok := s.hub.ActiveExecutor(c.UserID()); ok && active.ClientID != c.ID() && s.HasActiveDelegatedTask(c.UserID()) {
		c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeExecutorBusy, Message: "数字分身正在执行任务"})
		return
	}
	capabilities := data.Capabilities
	if len(capabilities) == 0 {
		capabilities = slices.Clone(defaultExecutorCapabilities)
	}
	sessionID := s.commands.SessionKey(c.UserID(), "twin_"+c.ViewerID())
	previous, replaced := s.hub.SetExecutor(c, conn.ExecutorBinding{
		TargetID:     data.TargetID,
		SessionID:    sessionID,
		Mode:         string(mode),
		Capabilities: capabilities,
	})
	s.hub.Subscribe(c, sessionID)
	if replaced && previous.ClientID != c.ID() {
		s.hub.UnsubscribeClient(previous.ClientID, previous.SessionID)
		s.hub.DispatchClient(previous.ClientID, protocol.NewEnvelope(protocol.KindSystem, protocol.TypeExecutorRevoked).
			WithData(&protocol.ExecutorRevokedData{Reason: "another_tab_ready"}))
		if s.opts.DelegationObserver != nil && previous.TargetID != data.TargetID {
			s.opts.DelegationObserver.ExecutorRevoked(c.UserID(), previous.TargetID)
		}
	}
	c.ReplyAck(env, &protocol.AckData{OK: true, SessionID: sessionID, Message: "执行器已就绪"})
}

// handleExecutorUnready 取消当前连接的执行器身份。
func (s *Server) handleExecutorUnready(_ context.Context, c *conn.Client, env *protocol.Envelope) {
	if active, ok := s.hub.ActiveExecutor(c.UserID()); ok && active.ClientID == c.ID() && s.HasActiveDelegatedTask(c.UserID()) {
		c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeExecutorBusy, Message: "数字分身正在执行任务"})
		return
	}
	binding, ok := s.hub.ClearExecutor(c)
	if ok {
		s.hub.Unsubscribe(c, binding.SessionID)
	}
	c.ReplyAck(env, &protocol.AckData{OK: true, Message: "执行器已关闭"})
}
