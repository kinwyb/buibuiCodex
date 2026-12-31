// Package delegation 数字分身接入层。
//
// 渠道层只负责把协议归一化成 InputMessage、做白名单校验，并把数字分身策略快照
// 附在 InputMessage.DelegationPolicy 上。本层根据策略决定是否把消息交给数字分身执行，
// 不依赖具体渠道或执行器实现。
//
// 后续在 agent manager 的消息入口先调用 Layer.Handle：返回 true 表示已被分身链路消费，
// 不再走常规流程；返回 false 表示按常规流程继续处理。
package delegation

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// Executor 数字分身执行器（由 Web 执行器实现）。
type Executor interface {
	Delegate(ctx context.Context, req *messages.DelegationRequest) (*messages.DelegationResult, error)
	CancelLatest(ctx context.Context, executor messages.ExecutorType, origin messages.DelegationOrigin) (bool, error)
}

// Canceler 取消常规 agent 会话处理；数字分身停止按线程作用域收窄取消范围。
type Canceler interface {
	Cancel(sessionID string)
	// CancelThread 只取消会话内属于 threadKey 的正在运行或排队中的任务。
	CancelThread(sessionID, threadKey string) bool
}

// TextSender 把提示/回执发回来源会话。
type TextSender interface {
	SendText(ctx context.Context, channelName, chatID, content string) error
}

// StreamReplySender 支持按原消息 reqID 以流式消息原地更新同一条气泡的通道（目前企业微信智能机器人实现）。
// 同一 reqID + streamID 的受理回执（finish=false）与终态（finish=true）是同一条气泡。
type StreamReplySender interface {
	SendStream(ctx context.Context, channelName, reqID, streamID, content string, finish bool) error
}

// 数字分身受理气泡的 streamID 后缀：与常规流式的 reqID / reqID_n 区分，且可跨重启稳定复用。
const delegationStreamSuffix = "_dt"

const stoppedDelegationText = "已停止当前数字分身任务"

func delegationStreamID(reqID string) string {
	return reqID + delegationStreamSuffix
}

// Layer 数字分身接入层。
type Layer struct {
	executor Executor
	canceler Canceler
	text     TextSender
	tasks    *Manager
	logger   *slog.Logger
}

// LayerOption 是 Layer 的构造选项。
type LayerOption func(*Layer)

// WithTaskManager 注入数字分身任务管理器：委派受理成功后登记任务，
// 供结果回发、任务取消与重启恢复共用。
func WithTaskManager(tasks *Manager) LayerOption {
	return func(l *Layer) {
		l.tasks = tasks
	}
}

// New 创建数字分身接入层。executor 为空时视为分身服务不可用；canceler/text 可为空。
func New(executor Executor, canceler Canceler, text TextSender, logger *slog.Logger, opts ...LayerOption) *Layer {
	if logger == nil {
		logger = slog.Default()
	}
	l := &Layer{
		executor: executor,
		canceler: canceler,
		text:     text,
		logger:   logger,
	}
	for _, opt := range opts {
		opt(l)
	}
	return l
}

// Handle 处理一条入站消息。
//
// 返回 true 表示消息已被分身链路消费（已委派、已提示拒绝或已处理停止命令），调用方不要再走常规流程；
// 返回 false 表示不需要分身，按常规流程继续。
func (l *Layer) Handle(ctx context.Context, msg *messages.InputMessage) bool {
	if l == nil || msg == nil || msg.Sender == nil {
		return false
	}
	policy := msg.DelegationPolicy
	if policy == nil || !policy.Enabled {
		return false
	}
	// 停止命令：定时任务内容是待执行指令，不按人工停止命令处理。
	if !isScheduledInbound(msg) && isStopCommand(msg.Content) {
		return l.handleStop(ctx, msg)
	}
	return l.tryDelegate(ctx, msg, policy)
}

// handleStop 停止当前数字分身任务；没有分身任务时停止常规会话处理。
func (l *Layer) handleStop(ctx context.Context, msg *messages.InputMessage) bool {
	origin := delegationOrigin(msg)
	if l.tasks != nil {
		handled, err := l.tasks.CancelLatest(ctx, origin)
		if err != nil {
			l.logger.Warn("停止数字分身任务失败",
				"channel", msg.Sender.Channel, "chat_id", msg.Sender.ChatID, "error", err)
		}
		if handled {
			// CancelLatest 已把被停止任务的受理气泡原地覆盖为停止结果，不再另发一条。
			return true
		}
	}
	if l.executor != nil {
		handled, err := l.executor.CancelLatest(ctx, messages.ExecutorWeb, origin)
		if err != nil {
			l.logger.Warn("停止数字分身任务失败",
				"channel", msg.Sender.Channel, "chat_id", msg.Sender.ChatID, "error", err)
		}
		if handled {
			l.reply(ctx, msg, stoppedDelegationText)
			return true
		}
	}
	if l.canceler != nil {
		l.canceler.Cancel(msg.Sender.SessionID())
	}
	l.reply(ctx, msg, "已停止当前处理")
	return true
}

// tryDelegate 按策略把消息交给数字分身。
func (l *Layer) tryDelegate(ctx context.Context, msg *messages.InputMessage, policy *messages.DigitalTwinPolicy) bool {
	if l.executor == nil {
		l.reply(ctx, msg, "数字分身服务当前不可用")
		return true
	}
	if policy.PrivateChatOnly && msg.Sender.ChatType != messages.ChatTypeDirect {
		l.reply(ctx, msg, "数字分身当前仅支持私聊")
		return true
	}
	content := strings.TrimSpace(msg.Content)
	if content == "" {
		// 无正文消息（如纯媒体）交给常规流程继续处理
		return false
	}
	if !senderAllowed(policy.AllowedSenders, msg.Sender.SenderID) {
		l.reply(ctx, msg, "你当前没有数字分身使用权限")
		return true
	}

	webUserID := strings.TrimSpace(policy.FixedUser)
	if webUserID == "" {
		webUserID = strings.TrimSpace(msg.Sender.SenderID)
		if mapped, ok := policy.UserMap[msg.Sender.SenderID]; ok {
			webUserID = strings.TrimSpace(mapped)
		}
	}
	if webUserID == "" {
		l.reply(ctx, msg, "未找到你的 Web 账号绑定，请联系管理员")
		return true
	}

	result, err := l.executor.Delegate(ctx, &messages.DelegationRequest{
		UserID:    webUserID,
		Executor:  messages.ExecutorWeb,
		Mode:      policy.Mode,
		Content:   content,
		Media:     msg.Media,
		AgentName: msg.AgentName,
		Origin:    delegationOrigin(msg),
	})
	if err != nil {
		l.logger.Warn("数字分身委派失败",
			"channel", msg.Sender.Channel, "sender", msg.Sender.SenderID,
			"chat_id", msg.Sender.ChatID, "error", err)
		// 数字分身不可用时按渠道策略降级为普通助手：明确告知原因与能力边界，
		// 并把降级原因写入元数据，供界面工具在调用时返回明确错误。
		if reason, ok := digitalTwinUnavailableReason(err); ok && policy.FallbackToAgent && !isScheduledInbound(msg) {
			l.logger.Info("数字分身不可用，降级普通助手",
				"channel", msg.Sender.Channel, "sender", msg.Sender.SenderID,
				"chat_id", msg.Sender.ChatID, "reason", reason)
			l.reply(ctx, msg, delegationFallbackNotice(reason))
			if msg.Metadata == nil {
				msg.Metadata = messages.NewMetaData()
			}
			msg.Metadata.SetValue(messages.MetaDataDelegationFallback, reason)
			return false
		}
		l.reply(ctx, msg, digitalTwinErrorText(err))
		return true
	}

	ack := ""
	if result != nil {
		ack = result.AckText
	}
	if ack == "" {
		ack = "已转给在线数字分身，正在执行"
	}
	if l.tasks != nil && result != nil && result.TaskID != "" {
		l.tasks.Track(Task{
			ReqID:     result.TaskID,
			UserID:    webUserID,
			SessionID: result.SessionID,
			Origin:    delegationOrigin(msg),
		})
	}
	l.replyAck(ctx, msg, ack)
	return true
}

// replyAck 回发受理回执：优先用流式消息占位，结果或停止时以同一 streamID 原地覆盖；
// 通道不支持流式或发送失败时退回普通文本。
func (l *Layer) replyAck(ctx context.Context, msg *messages.InputMessage, content string) {
	if sender, ok := l.text.(StreamReplySender); ok && msg.ID != "" {
		err := sender.SendStream(ctx, msg.Sender.Channel, msg.ID, delegationStreamID(msg.ID), content, false)
		if err == nil {
			return
		}
		l.logger.Warn("数字分身受理回执流式发送失败，退回普通文本",
			"channel", msg.Sender.Channel, "chat_id", msg.Sender.ChatID, "error", err)
	}
	l.reply(ctx, msg, content)
}

func (l *Layer) reply(ctx context.Context, msg *messages.InputMessage, content string) {
	if l.text == nil {
		l.logger.Warn("数字分身提示发送失败",
			"channel", msg.Sender.Channel, "chat_id", msg.Sender.ChatID, "error", "text sender unavailable")
		return
	}
	if err := l.text.SendText(ctx, msg.Sender.Channel, msg.Sender.ChatID, content); err != nil {
		l.logger.Warn("数字分身提示发送失败",
			"channel", msg.Sender.Channel, "chat_id", msg.Sender.ChatID, "error", err)
	}
}

func delegationOrigin(msg *messages.InputMessage) messages.DelegationOrigin {
	return messages.DelegationOrigin{
		Channel:   msg.Sender.Channel,
		AccountID: msg.Sender.AccountID,
		ChatID:    msg.Sender.ChatID,
		SenderID:  msg.Sender.SenderID,
		MessageID: msg.ID,
	}
}

func isScheduledInbound(msg *messages.InputMessage) bool {
	return msg.Metadata != nil && msg.Metadata.TaskID() != ""
}

func isStopCommand(content string) bool {
	switch strings.TrimSpace(strings.ToLower(content)) {
	case "停止", "stop", "/stop":
		return true
	default:
		return false
	}
}

func senderAllowed(allowed []string, senderID string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, item := range allowed {
		if strings.TrimSpace(item) == senderID {
			return true
		}
	}
	return false
}

func digitalTwinErrorText(err error) string {
	switch {
	case errors.Is(err, messages.ErrDelegationDisabled):
		return "数字分身未启用"
	case errors.Is(err, messages.ErrIdentityInvalid):
		return "未找到你的 Web 账号绑定，请联系管理员"
	case errors.Is(err, messages.ErrExecutorModeUnsupported):
		return "当前在线数字分身不支持可操作模式，请刷新 Web 系统后重试"
	default:
		if reason, ok := digitalTwinUnavailableReason(err); ok {
			return reason
		}
		return "数字分身暂时不可用，请稍后再试"
	}
}

// digitalTwinUnavailableReason 返回“分身当前不可用”的用户可读原因。
// 只有这类错误允许降级为普通助手；配置、权限、模式不支持等问题仍应明确失败。
func digitalTwinUnavailableReason(err error) (string, bool) {
	switch {
	case errors.Is(err, messages.ErrTwinOffline):
		return "分身不在线，请打开本机助手并启用数字分身", true
	case errors.Is(err, messages.ErrTargetUnavailable), errors.Is(err, messages.ErrExecutorUnavailable):
		return "当前没有在线数字分身，请先登录 Web 系统并开启分身模式", true
	case errors.Is(err, messages.ErrRunnerUnavailable):
		return "数字分身服务暂时不可达，请稍后重试", true
	case errors.Is(err, messages.ErrRunnerOpenFailed):
		return "数字分身页面打开失败，请稍后重试", true
	case errors.Is(err, messages.ErrRunnerCapacityExhausted):
		return "数字分身当前并发已满，请稍后重试", true
	case errors.Is(err, messages.ErrRunnerReadyTimeout):
		return "数字分身页面未就绪，登录态可能已失效", true
	case errors.Is(err, messages.ErrTokenUnavailable):
		return "数字分身登录态获取失败，请稍后重试", true
	default:
		return "", false
	}
}

func delegationFallbackNotice(reason string) string {
	return "数字分身当前不可用（" + reason + "）。本次由通用助手处理，无法使用 UI 工具操作系统。"
}
