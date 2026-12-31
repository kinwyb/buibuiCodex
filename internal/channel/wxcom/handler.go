package wxcom

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"uuid"

	"github.com/kinwyb/buibuiCodex/internal/channel/base"
	"github.com/kinwyb/buibuiCodex/internal/channel/wxcom/sdk"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

var _ sdk.IWsHandler = (*wsHandler)(nil)

type wsHandler struct {
	convert *messageConvert
	logger  *slog.Logger
	channel *base.Channel
	ws      *sdk.WsManager
	ctx     context.Context
}

func newWsHandler(ctx context.Context, logger *slog.Logger,
	channelName string, botID string, channel *base.Channel) *wsHandler {
	return &wsHandler{
		ctx:     ctx,
		convert: newMessageConvert(logger, channelName, botID),
		logger:  logger,
		channel: channel,
	}
}

func (h *wsHandler) IsRunning() bool {
	return h.ws.IsConnected()
}

func (h *wsHandler) SetWs(ws *sdk.WsManager) {
	h.ws = ws
}

func (h *wsHandler) OnConnected() {
	h.logger.Info("WebSocket connected")
}

func (h *wsHandler) OnAuthenticated() {
	h.logger.Info("WebSocket authenticated")
}

func (h *wsHandler) OnDisconnected(reason string) {
	h.logger.Warn("WebSocket disconnected", "reason", reason)
}

func (h *wsHandler) OnReconnecting(attempt int) {
	h.logger.Info("WebSocket reconnecting", "attempt", attempt)
}

func (h *wsHandler) OnError(err error) {
	h.logger.Error("WebSocket error", "error", err)
}

func (h *wsHandler) OnMessage(frame *sdk.WsFrame) {
	// 与旧实现一致：回调内做媒体下载/总线投递，放到独立 goroutine，避免阻塞 ws 读循环（心跳与回执都靠它）
	go h.handleMessage(frame)
}

func (h *wsHandler) handleMessage(frame *sdk.WsFrame) {
	msg, err := h.convert.ToWsMessage(frame)
	if err != nil {
		h.logger.Error("Failed to parse inbound message", "error", err)
		return
	}

	msg.Content = strings.TrimSpace(msg.Content)
	// 清理@消息
	if strings.HasPrefix(msg.Content, "@") {
		re := regexp.MustCompile(`^@\S+\s?`)
		msg.Content = strings.TrimSpace(re.ReplaceAllString(msg.Content, ""))
	}

	// 转换为bus消息，使用 channel 自己的名称（支持多账号场景）
	inbound := h.convert.ToInputMessage(msg)
	if inbound == nil { //忽略空消息
		return
	}

	// 下载并解密媒体文件
	if len(inbound.Media) > 0 {
		h.ws.ProcessMedia(h.ctx, inbound)
	}

	// 发布入站消息（走 base.Channel，带白名单校验与默认 agent）
	if err = h.channel.PushInputMessage(h.ctx, inbound); err != nil {
		if errors.Is(err, base.ErrSenderNotAllowed) {
			if replyErr := h.ReplyMarkdown(
				h.ctx,
				frame.Headers["req_id"],
				base.SenderNotAllowedText,
			); replyErr != nil {
				h.logger.Error("Failed to reply sender rejection", "error", replyErr)
			}
			return
		}
		h.logger.Error("Failed to publish inbound message", "error", err)
	}
}

func (h *wsHandler) OnEvent(frame *sdk.WsFrame) {
	go h.handleEvent(frame)
}

func (h *wsHandler) handleEvent(frame *sdk.WsFrame) {
	event, err := h.convert.ToWsEvent(frame)
	if err != nil {
		h.logger.Error("Failed to parse event", "error", err)
		return
	}

	sender := &messages.Sender{
		Channel:   h.convert.channelName,
		AccountID: h.convert.botID,
		SenderID:  event.UserID,
		ChatID:    event.ChatID,
		ChatType:  messages.ChatTypeDirect,
	}

	h.logger.Debug("Received event", "event_type", event.EventType, "user_id", event.UserID)

	// 处理进入会话事件
	if event.EventType == sdk.EventTypeEnterChat {
		// 发送欢迎语 (可选)
		return
		// 需要在5秒内回复，这里不自动回复，由Agent处理
		//inbound := &bus.InboundMessage{
		//	ID:            frame.Headers["req_id"],
		//	Channel:       c.Name(),
		//	AccountID:     c.config.BotID,
		//	SenderID:      event.UserID,
		//	ChatID:        event.ChatID,
		//	Content:       "你好", // 空内容表示进入会话事件
		//	StreamingMode: bus.StreamingModeAccumulate,
		//	Timestamp:     event.EventTime,
		//	Metadata: map[string]interface{}{
		//		"event_type": EventTypeEnterChat,
		//		"req_id":     frame.Headers["req_id"],
		//	},
		//}
		//c.PublishInbound(context.Background(), inbound)
	}

	// 处理模板卡片事件
	if event.EventType == sdk.EventTypeTemplateCardEvent {
		decision := strings.ToLower(strings.TrimSpace(event.EventKey))
		if handled, resolveErr := h.resolveUIApproval(sender, event.TaskID, decision); handled {
			title, desc := "审批已处理", "数字分身正在执行"
			if resolveErr != nil {
				title, desc = "审批处理失败", resolveErr.Error()
			} else if decision == "decline" {
				desc = "已拒绝，操作未执行"
			}
			card := h.newApprovalResultCard(title, desc, event.TaskID)
			h.updateApprovalCardAsync(frame.Headers["req_id"], card, event.TaskID)
			return
		}
		if strings.HasPrefix(event.TaskID, "ui-") {
			card := h.newApprovalResultCard("审批已失效", "该审批已处理或过期，操作未执行", event.TaskID)
			h.updateApprovalCardAsync(frame.Headers["req_id"], card, event.TaskID)
			return
		}
		inbound := &messages.InputMessage{
			ID:        frame.Headers["req_id"],
			Sender:    sender,
			Content:   fmt.Sprintf("模板卡片事件: %s", event.EventKey),
			Timestamp: event.EventTime,
		}
		inbound.Metadata = messages.NewMetaData()
		inbound.Metadata.SetRequestID(frame.Headers["req_id"])
		inbound.Metadata.SetValue("event_type", sdk.EventTypeTemplateCardEvent)
		inbound.Metadata.SetValue("event_key", event.EventKey)
		inbound.Metadata.SetValue("event_task", event.TaskID)
		if err := h.channel.PushInputEvent(h.ctx, inbound); err != nil {
			h.logger.Error("Failed to publish template card event", "error", err)
		}
	}

	// 处理反馈事件
	if event.EventType == sdk.EventTypeFeedbackEvent {
		inbound := &messages.InputMessage{
			ID:        frame.Headers["req_id"],
			Sender:    sender,
			Content:   "用户反馈事件",
			Timestamp: event.EventTime,
		}
		inbound.Metadata = messages.NewMetaData()
		inbound.Metadata.SetRequestID(frame.Headers["req_id"])
		inbound.Metadata.SetValue("event_type", sdk.EventTypeFeedbackEvent)
		if err := h.channel.PushInputEvent(h.ctx, inbound); err != nil {
			h.logger.Error("Failed to publish feedback event", "error", err)
		}
	}
}

// ReplyMarkdown 回复Markdown消息
func (h *wsHandler) ReplyMarkdown(ctx context.Context, reqID string, content string) error {
	if !h.IsRunning() {
		return sdk.ErrNotConnected
	}

	body := h.convert.BuildMarkdownReply(content)
	_, err := h.ws.SendReply(ctx, reqID, body, sdk.WsCmdResponse)
	return err
}

func (h *wsHandler) uiActionApprovalCard(event *messages.Event) *sdk.TemplateCard {
	title := event.Message.Content
	if title == "" {
		title = "需要确认"
	}
	summary := ""
	if event.Message.Approval != nil {
		summary = event.Message.Approval.Reason
	}
	if summary == "" {
		summary = "数字分身准备执行一项需要确认的操作"
	}
	card := NewButtonInteractionCard("数字分身需要确认", summary, []sdk.CardButtonOption{
		{ID: "accept", Text: "允许"},
		{ID: "decline", Text: "拒绝"},
	}, event.EventID)
	card.MainTitle.Title = title
	card.Source = &sdk.CardSource{Desc: "数字分身"}
	return card
}

func (h *wsHandler) newApprovalResultCard(title, desc, taskID string) *sdk.TemplateCard {
	card := NewButtonInteractionCard(title, desc, []sdk.CardButtonOption{
		{ID: "done", Text: "已处理"},
	}, taskID)
	card.Source = &sdk.CardSource{Desc: "审批结果"}
	return card
}

func (h *wsHandler) updateApprovalCardAsync(reqID string, card *sdk.TemplateCard, taskID string) {
	if reqID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := h.updateTemplateCard(ctx, reqID, card, nil); err != nil {
			h.logger.Error("Failed to update approval card", "task_id", taskID, "error", err)
		}
	}()
}

// UpdateTemplateCard 更新模板卡片 (需在收到template_card_event事件5秒内调用)
func (h *wsHandler) updateTemplateCard(ctx context.Context, reqID string, card *sdk.TemplateCard, userIDs []string) error {
	if !h.ws.IsConnected() {
		return sdk.ErrNotConnected
	}
	body := h.convert.BuildUpdateTemplateCard(card, userIDs)
	_, err := h.ws.SendReply(ctx, reqID, body, sdk.WsCmdResponseUpdate)
	return err
}

// resolveUIApproval 把渠道上的审批回执交给等待中的界面动作。
func (h *wsHandler) resolveUIApproval(sender *messages.Sender, approvalID any, decision string) (bool, error) {
	if h.channel == nil {
		return false, nil
	}
	syncInput := messages.InputEvent{
		InputEventID:     uuid.NewV4().String(),
		EventType:        messages.InputEventTypeApproval,
		Sender:           sender,
		ApprovalID:       approvalID,
		ApprovalDecision: decision == "accept",
		ApprovalResult:   decision,
	}
	result, err := h.channel.SyncInput(h.ctx, &syncInput)
	if err != nil {
		// 没有注册审批层（未启用）按未处理走原有分支；其余错误说明匹配到审批但处理失败
		if errors.Is(err, common.SyncInputHandlerNotExist) {
			return false, nil
		}
		return true, err
	}
	if result == nil || !result.ApprovalRecived {
		return false, nil
	}
	if result.ApprovalID != nil && fmt.Sprint(result.ApprovalID) != fmt.Sprint(approvalID) {
		return false, nil
	}
	return true, nil
}

func (h *wsHandler) isUIActionApproval(event *messages.Event) bool {
	if event == nil || event.Message == nil || event.Message.Approval == nil {
		return false
	}
	return event.Message.Approval.Method == "uiActApproval"
}

func (h *wsHandler) sendUIActionApproval(ctx context.Context, event *messages.Event) error {
	if event.Sender.ChatID == "" {
		return errors.New("审批事件缺少来源会话")
	}
	return h.SendTemplateCard(ctx, event.Sender.ChatID, h.uiActionApprovalCard(event))
}

// ReplyWelcome 回复欢迎语 (需在收到enter_chat事件5秒内调用)
func (h *wsHandler) ReplyWelcome(ctx context.Context, reqID string, content string) error {
	if !h.ws.IsConnected() {
		return sdk.ErrNotConnected
	}

	body := h.convert.BuildTextReply(content)
	_, err := h.ws.SendReply(ctx, reqID, body, sdk.WsCmdResponseWelcome)
	return err
}

// SendText 向企业微信主动发送一段文本，供数字分身最终结果回传使用。
func (h *wsHandler) SendText(ctx context.Context, chatID string, content string) error {
	if !h.IsRunning() {
		return sdk.ErrNotConnected
	}

	reqID := generateReqID(sdk.WsCmdSendMsg)
	body := h.convert.BuildSendMessage(chatID, h.convert.BuildMarkdownReply(content))
	_, err := h.ws.SendReply(ctx, reqID, body, sdk.WsCmdSendMsg)
	return err
}

// SendStream 以流式消息回复原消息（reqID）；同一 streamID 的后续发送会原地覆盖同一条气泡。
// 数字分身受理回执用它占位，结果/停止时以同一 streamID + finish=true 覆盖。
func (h *wsHandler) SendStream(ctx context.Context, reqID, streamID, content string, finish bool) error {
	if !h.IsRunning() {
		return sdk.ErrNotConnected
	}

	body := h.convert.BuildStreamReply(streamID, "", content, finish, nil, nil)
	_, err := h.ws.SendReply(ctx, reqID, body, sdk.WsCmdResponse)
	return err
}

// ReplyTemplateCard 回复模板卡片消息
func (h *wsHandler) ReplyTemplateCard(ctx context.Context, reqID string, card *sdk.TemplateCard, feedback *sdk.CardFeedback) error {
	if !h.IsRunning() {
		return sdk.ErrNotConnected
	}

	body := h.convert.BuildTemplateCardReply(card, feedback)
	_, err := h.ws.SendReply(ctx, reqID, body, sdk.WsCmdResponse)
	return err
}

// ReplyStreamWithCard 发送流式消息+模板卡片组合回复
func (h *wsHandler) ReplyStreamWithCard(ctx context.Context, reqID, streamID, content string, finish bool,
	card *sdk.TemplateCard, cardFeedback *sdk.CardFeedback) error {
	if !h.IsRunning() {
		return sdk.ErrNotConnected
	}

	body := h.convert.BuildStreamWithCardReply(streamID, content, finish, nil, nil, card, cardFeedback)
	_, err := h.ws.SendReply(ctx, reqID, body, sdk.WsCmdResponse)
	return err
}

// UpdateTemplateCard 更新模板卡片 (需在收到template_card_event事件5秒内调用)
func (h *wsHandler) UpdateTemplateCard(ctx context.Context, reqID string, card *sdk.TemplateCard, userIDs []string) error {
	if !h.IsRunning() {
		return sdk.ErrNotConnected
	}

	body := h.convert.BuildUpdateTemplateCard(card, userIDs)
	_, err := h.ws.SendReply(ctx, reqID, body, sdk.WsCmdResponseUpdate)
	return err
}

// SendTemplateCard 主动发送模板卡片消息
func (h *wsHandler) SendTemplateCard(ctx context.Context, chatID string, card *sdk.TemplateCard) error {
	if !h.IsRunning() {
		return sdk.ErrNotConnected
	}

	reqID := generateReqID(sdk.WsCmdSendMsg)
	body := h.convert.BuildSendMessage(chatID, h.convert.BuildTemplateCardReply(card, nil))
	_, err := h.ws.SendReply(ctx, reqID, body, sdk.WsCmdSendMsg)
	return err
}
