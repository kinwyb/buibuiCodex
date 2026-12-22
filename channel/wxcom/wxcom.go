// Package wxcom provides enterprise WeChat (企业微信) intelligent robot channel implementation.
// Based on WebSocket long connection for message sending/receiving, streaming replies, template cards, etc.
package wxcom

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kinwyb/buibuiCodex/channel"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// TempFilePath 临时文件目录
var TempFilePath, _ = filepath.Abs("./tmp")

// Channel 企业微信智能机器人Channel实现
type Channel struct {
	*channel.BaseChannel
	// WebSocket管理器
	wsManager *WsManager
	// 消息处理器
	handler *MessageHandler
	// 配置
	config *WxComConfig
	// 流式消息缓冲
	streamBuf *channel.StreamBuffer
	// logger
	logger *slog.Logger
	// 运行状态
	running   bool
	runningMu sync.Mutex
	// streamid count
	streamIDMapLock sync.RWMutex
	streamIDMap     map[string]int
}

// NewWxComChannel 创建企业微信Channel
func NewWxComChannel(msgBus *common.MessageBus, cfg *WxComConfig, canceler channel.Canceller) (*Channel, error) {
	return NewWxComChannelWithAccount(msgBus, cfg, "", "", canceler, nil, nil, nil)
}

// NewWxComChannelWithAccount 创建企业微信Channel（带账号标识）
// accountID 用于多账号场景，生成唯一 channel 名称：wxCom:accountID
// defaultAgent 用于指定默认处理的 agent 名称
func NewWxComChannelWithAccount(
	msgBus *common.MessageBus,
	cfg *WxComConfig,
	accountID string,
	defaultAgent string,
	canceler channel.Canceller,
	delegator channel.Delegator,
	digitalTwin *config.DigitalTwinConfig,
	allowedIDs []string,
) (*Channel, error) {
	// 设置默认值
	cfg.SetDefaults()

	// 验证配置
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	// 生成唯一的 channel 名称
	channelName := channel.WxComChannel
	if accountID != "" {
		channelName = channel.WxComChannel + ":" + accountID
	}

	logger := slog.Default().With("channel", channelName, "bot_id", cfg.BotID)

	// 创建基础配置
	baseConfig := channel.BaseChannelConfig{
		Enabled:    cfg.Enabled,
		AccountID:  cfg.BotID,
		Name:       channelName,
		AllowedIDs: append([]string(nil), allowedIDs...),
	}

	// 创建基础实现
	base := channel.NewChannelBase(channelName, cfg.BotID, baseConfig, msgBus, defaultAgent)

	// 创建WebSocket管理器
	wsManager := NewWsManager(cfg, logger)

	// 创建消息处理器
	handler := NewMessageHandler(logger)

	c := &Channel{
		BaseChannel: base,
		wsManager:   wsManager,
		handler:     handler,
		config:      cfg,
		logger:      logger,
		streamIDMap: make(map[string]int),
	}
	policy := channel.DigitalTwinPolicy{}
	if digitalTwin != nil {
		policy.Enabled = digitalTwin.Enabled
		policy.Mode = messages.DelegationMode(digitalTwin.ModeOrDefault())
		policy.PrivateChatOnly = digitalTwin.PrivateChatOnlyEnabled()
		policy.AllowedSenders = digitalTwin.AllowedSenders
		policy.UserMap = digitalTwin.UserMap
	}
	base.ConfigureDigitalTwin(delegator, canceler, c, policy)
	c.streamBuf = channel.NewStreamBufferWithDone(messages.StreamingModeAccumulate, c.sendStream, c.cleanupStreamID)
	return c, nil
}

// Start 启动Channel
func (c *Channel) Start(ctx context.Context) error {
	if !c.config.Enabled {
		c.logger.Info("WxCom channel is disabled")
		return nil
	}

	c.runningMu.Lock()
	if c.running {
		c.runningMu.Unlock()
		return nil
	}
	c.running = true
	c.runningMu.Unlock()

	c.logger.Info("Starting WxCom channel")

	// 设置WebSocket回调
	c.setupCallbacks()

	// 建立WebSocket连接
	if err := c.wsManager.Connect(ctx); err != nil {
		return fmt.Errorf("failed to connect WebSocket: %w", err)
	}

	// 调用基础实现的Start
	c.BaseChannel.Start(ctx)

	c.logger.Info("WxCom channel started")

	return nil
}

// setupCallbacks 设置WebSocket回调
func (c *Channel) setupCallbacks() {
	c.wsManager.SetOnConnected(func() {
		c.logger.Info("WebSocket connected")
	})

	c.wsManager.SetOnAuthenticated(func() {
		c.logger.Info("WebSocket authenticated")
	})

	c.wsManager.SetOnDisconnected(func(reason string) {
		c.logger.Warn("WebSocket disconnected", "reason", reason)
	})

	c.wsManager.SetOnReconnecting(func(attempt int) {
		c.logger.Info("WebSocket reconnecting", "attempt", attempt)
	})

	c.wsManager.SetOnError(func(err error) {
		c.logger.Error("WebSocket error", "error", err)
	})

	// 消息回调
	c.wsManager.SetOnMessage(func(frame *WsFrame) {
		go c.handleMessage(frame)
	})

	// 事件回调
	c.wsManager.SetOnEvent(func(frame *WsFrame) {
		go c.handleEvent(frame)
	})
}

// handleMessage 处理企业微信收到的消息内容
func (c *Channel) handleMessage(frame *WsFrame) {
	msg, err := c.handler.ParseInboundMessage(frame)
	if err != nil {
		c.logger.Error("Failed to parse inbound message", "error", err)
		return
	}

	msg.Content = strings.TrimSpace(msg.Content)
	// 清理@消息
	if strings.HasPrefix(msg.Content, "@") {
		re := regexp.MustCompile(`^@\S+\s?`)
		msg.Content = strings.TrimSpace(re.ReplaceAllString(msg.Content, ""))
	}

	// 转换为bus消息，使用 channel 自己的名称（支持多账号场景）
	inbound := c.handler.ConvertToInbound(msg, c.Name(), c.config.BotID)
	if inbound == nil { //忽略空消息
		return
	}

	// 下载并解密媒体文件
	if len(inbound.Media) > 0 {
		c.processMedia(context.Background(), inbound)
	}

	// 发布入站消息
	if err = c.PublishInbound(context.Background(), inbound); err != nil {
		if errors.Is(err, channel.ErrSenderNotAllowed) {
			if replyErr := c.ReplyMarkdown(
				context.Background(),
				frame.Headers["req_id"],
				channel.SenderNotAllowedText,
			); replyErr != nil {
				c.logger.Error("Failed to reply sender rejection", "error", replyErr)
			}
			return
		}
		c.logger.Error("Failed to publish inbound message", "error", err)
	}
}

// handleEvent 处理企业微信收到的事件
func (c *Channel) handleEvent(frame *WsFrame) {
	event, err := c.handler.ParseEvent(frame)
	if err != nil {
		c.logger.Error("Failed to parse event", "error", err)
		return
	}

	c.logger.Debug("Received event", "event_type", event.EventType, "user_id", event.UserID)

	// 处理进入会话事件
	if event.EventType == EventTypeEnterChat {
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
		//	StreamingMode: messages.StreamingModeAccumulate,
		//	Timestamp:     event.EventTime,
		//	Metadata: map[string]interface{}{
		//		"event_type": EventTypeEnterChat,
		//		"req_id":     frame.Headers["req_id"],
		//	},
		//}
		//c.PublishInbound(context.Background(), inbound)
	}

	// 处理模板卡片事件
	if event.EventType == EventTypeTemplateCardEvent {
		chatID := event.ChatID
		if chatID == "" {
			chatID = event.UserID
		}
		decision := strings.ToLower(strings.TrimSpace(event.EventKey))
		if handled, resolveErr := c.ResolveUIApproval(chatID, event.UserID, event.TaskID, decision); handled {
			title, desc := "审批已处理", "数字分身正在执行"
			if resolveErr != nil {
				title, desc = "审批处理失败", resolveErr.Error()
			} else if decision == "decline" {
				desc = "已拒绝，操作未执行"
			}
			card := newApprovalResultCard(title, desc, event.TaskID)
			c.updateApprovalCardAsync(frame.Headers["req_id"], card, event.TaskID)
			return
		}
		if strings.HasPrefix(event.TaskID, "ui-") {
			card := newApprovalResultCard("审批已失效", "该审批已处理或过期，操作未执行", event.TaskID)
			c.updateApprovalCardAsync(frame.Headers["req_id"], card, event.TaskID)
			return
		}
		inbound := &messages.InputMessage{
			ID: frame.Headers["req_id"],
			Sender: &messages.Sender{
				Channel:   c.Name(),
				AccountID: c.config.BotID,
				SenderID:  event.UserID,
				ChatID:    event.ChatID,
			},
			Content:   fmt.Sprintf("模板卡片事件: %s", event.EventKey),
			Timestamp: event.EventTime,
			Metadata:  messages.NewMetaData(),
		}
		inbound.Metadata.SetValue("event_type", EventTypeTemplateCardEvent)
		inbound.Metadata.SetValue("event_key", event.EventKey)
		inbound.Metadata.SetTaskID(event.TaskID)
		inbound.Metadata.SetRequestID(frame.Headers["req_id"])
		c.PublishInboundEvent(context.Background(), inbound)
	}

	// 处理反馈事件
	if event.EventType == EventTypeFeedbackEvent {
		inbound := &messages.InputMessage{
			ID: frame.Headers["req_id"],
			Sender: &messages.Sender{
				Channel:   c.Name(),
				AccountID: c.config.BotID,
				SenderID:  event.UserID,
				ChatID:    event.ChatID,
			},
			Content:   "用户反馈事件",
			Timestamp: event.EventTime,
			Metadata:  messages.NewMetaData(),
		}
		inbound.Metadata.SetValue("event_type", EventTypeFeedbackEvent)
		inbound.Metadata.SetRequestID(frame.Headers["req_id"])
		c.PublishInboundEvent(context.Background(), inbound)
	}
}

// Stop 停止Channel
func (c *Channel) Stop() error {
	c.runningMu.Lock()
	if !c.running {
		c.runningMu.Unlock()
		return nil
	}
	c.running = false
	c.runningMu.Unlock()

	c.logger.Info("Stopping WxCom channel")

	// 停止流式缓冲
	if c.streamBuf != nil {
		c.streamBuf.Stop()
	}

	// 断开WebSocket连接
	c.wsManager.Disconnect()

	// 调用基础实现的Stop
	c.BaseChannel.Stop()

	c.logger.Info("WxCom channel stopped")

	return nil
}

// IsRunning 是否运行中
func (c *Channel) IsRunning() bool {
	c.runningMu.Lock()
	defer c.runningMu.Unlock()
	return c.running && c.wsManager.IsConnected()
}

// Send 发送完整消息
func (c *Channel) Send(ctx context.Context, event *messages.Event) error {
	if !c.IsRunning() {
		return nil
	}

	//slog.Info("receve msg", "event", fmt.Sprintf("%v", event), "message", fmt.Sprintf("%v", event.Message))

	if c.streamBuf != nil {
		c.streamBuf.Push(event)
		return nil
	}
	return c.sendStream(ctx, event)
}

// sendStream 发送流式消息的实际实现（作为 StreamBuffer 回调）
func (c *Channel) sendStream(ctx context.Context, event *messages.Event) error {
	cmd := WsCmdResponse

	// 从metadata获取req_id
	reqID := event.ReqID
	msg := event.Message
	if msg.Content == "" && msg.ReasoningContent == "" { //没有内容的消息不发送
		return nil
	}

	// 如果是事件消息，使用专用回复方法（流式最终帧）
	if eventType := c.getEventType(event); eventType != "" && !msg.IsDetla {
		return c.sendEventReply(ctx, reqID, eventType, msg)
	}

	if reqID == "" || strings.HasPrefix(reqID, "task_") {
		reqID = generateReqID(WsCmdSendMsg)
		cmd = WsCmdSendMsg
	}

	// req_id 作为 streamID
	streamID := reqID

	// 发送流式消息
	finish := !msg.IsDetla

	if cmd == WsCmdResponse {
		c.streamIDMapLock.RLock()
		streamCount, _ := c.streamIDMap[reqID]
		c.streamIDMapLock.RUnlock()
		// req_id 作为 streamID
		if streamCount > 0 {
			streamID = fmt.Sprintf("%s_%d", reqID, streamCount)
		}
		if finish { //如果消息完结，流式ID+1，可以区分后面的新数据
			c.streamIDMapLock.Lock()
			c.streamIDMap[reqID] = streamCount + 1
			c.streamIDMapLock.Unlock()
			//c.logger.Error("Stream finish", "count", streamCount+1)
		}
	}

	if msg.ReasoningContent == "" && msg.Content == "" { //空消息不用发送
		return nil
	}

	body := c.handler.BuildStreamReply(streamID, msg.ReasoningContent, msg.Content, finish, nil, nil)

	if cmd == WsCmdSendMsg {
		if !finish {
			return nil
		}
		body = c.handler.BuildMarkdownReply(msg.Content)
		body["chatid"] = event.Sender.ChatID
	}

	_, err := c.wsManager.SendReply(ctx, reqID, body, cmd)
	if err != nil {
		c.logger.Error("Failed to send stream message", "error", err)
		if strings.Contains(err.Error(), "stream message update expired") { //如果流式输出超时不允许更新了，修改流式数据ID尝试重新发送
			if event.Metadata.GetBool("is_retry") { //如果is_retry已经存在，还是提示失败就不再重复处理
				c.logger.Info("retry send by update streaming id fail")
			} else {
				c.logger.Info("retry send by update streaming id")
				c.streamIDMapLock.Lock()
				c.streamIDMap[reqID] = c.streamIDMap[reqID] + 1
				c.streamIDMapLock.Unlock()
				if event.Metadata == nil {
					event.Metadata = messages.NewMetaData()
				}
				event.Metadata.SetValue("is_retry", true)
				c.sendStream(ctx, event) //尝试重新发送消息
			}
		}
		return err
	}

	return nil
}

// getEventType 从消息元数据中获取事件类型
func (c *Channel) getEventType(msg *messages.Event) string {
	return msg.Metadata.GetString("event_type")
}

// sendEventReply 使用专用回复方法回复事件
func (c *Channel) sendEventReply(ctx context.Context, reqID, eventType string, msg *messages.Message) error {
	content := msg.Content
	//if msg.Error != "" {
	//	content = msg.Error
	//}

	switch eventType {
	case EventTypeEnterChat:
		if content == "" {
			content = "你好"
		}
		return c.ReplyWelcome(ctx, reqID, content)

	case EventTypeTemplateCardEvent:
		return c.UpdateTemplateCard(ctx, reqID, NewTextNoticeCard("任务完成", content), nil)

	case EventTypeFeedbackEvent:
		return c.ReplyWelcome(ctx, reqID, content)

	default:
		_, err := c.wsManager.SendReply(ctx, reqID, c.handler.BuildTextReply(content), WsCmdResponse)
		return err
	}
}

// HandleEvent 处理聊天事件（仅状态通知）
func (c *Channel) HandleEvent(ctx context.Context, event *messages.Event) error {
	if !c.IsRunning() {
		return nil
	}

	// ChatEvent 现在只做状态通知，不携带内容
	// 内容通过 OutboundMessage 发送，由 Send/SendStream 处理
	switch event.Type {
	case messages.EventMessageStart:
		// 开始处理（可选：显示 loading 状态）
		c.logger.Info("Chat message started", "chat_id", event.Sender.ChatID)

	case messages.EventReasoningStart:
		// 开始处理（可选：显示 loading 状态）
		c.logger.Info("Chat reasoning started", "chat_id", event.Sender.ChatID)

	case messages.EventToolStart:
		for _, tool := range event.Message.ToolCalls {
			c.logger.Info("Tool started", "tool_id", tool.ID, "tool_name", tool.Name, "chat_id", event.Sender.ChatID, "args", tool.Params)
		}

	case messages.EventToolCompleted:
		for _, tool := range event.Message.ToolCalls {
			c.logger.Info("Tool completed", "tool_id", tool.ID, "tool_name", tool.Name, "chat_id", event.Sender.ChatID)
		}

	case messages.EventApproval:
		if isUIActionApproval(event) {
			return c.sendUIActionApproval(ctx, event)
		}

	case messages.EventRequestResolved:
		if event.Sender.ChatID != "" {
			return c.SendText(ctx, event.Sender.ChatID, "审批已失效，操作未执行")
		}

	case messages.EventError: // 错误
		c.logger.Error("Chat error", "error", event.Message.Content, "chat_id", event.Sender.ChatID)
		_ = c.sendStream(ctx, event)
	}
	return nil
}

func isUIActionApproval(event *messages.Event) bool {
	if event == nil || event.Message == nil || event.Message.Approval == nil {
		return false
	}
	return event.Message.Approval.Method == "uiActApproval"
}

func (c *Channel) sendUIActionApproval(ctx context.Context, event *messages.Event) error {
	if event.Sender.ChatID == "" {
		return errors.New("审批事件缺少来源会话")
	}
	return c.SendTemplateCard(ctx, event.Sender.ChatID, uiActionApprovalCard(event))
}

func uiActionApprovalCard(event *messages.Event) *TemplateCard {
	title := event.Message.Content
	if title == "" {
		title = "需要确认"
	}
	summary := event.Message.Approval.Reason
	if summary == "" {
		summary = "数字分身准备执行一项需要确认的操作"
	}
	card := NewButtonInteractionCard("数字分身需要确认", summary, []CardButtonOption{
		{ID: "accept", Text: "允许"},
		{ID: "decline", Text: "拒绝"},
	}, event.EventID)
	card.MainTitle.Title = title
	card.Source = &CardSource{Desc: "数字分身"}
	return card
}

func newApprovalResultCard(title, desc, taskID string) *TemplateCard {
	card := NewButtonInteractionCard(title, desc, []CardButtonOption{
		{ID: "done", Text: "已处理"},
	}, taskID)
	card.Source = &CardSource{Desc: "审批结果"}
	return card
}

func (c *Channel) updateApprovalCardAsync(reqID string, card *TemplateCard, taskID string) {
	if reqID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := c.UpdateTemplateCard(ctx, reqID, card, nil); err != nil {
			c.logger.Error("Failed to update approval card", "task_id", taskID, "error", err)
		}
	}()
}

func (c *Channel) cleanupStreamID(reqID string) {
	if reqID == "" {
		return
	}
	c.streamIDMapLock.Lock()
	delete(c.streamIDMap, reqID)
	c.streamIDMapLock.Unlock()
}

// IsAllowed 检查发送者是否允许
func (c *Channel) IsAllowed(senderID string) bool {
	return c.BaseChannel.IsAllowed(senderID)
}

// ReplyWelcome 回复欢迎语 (需在收到enter_chat事件5秒内调用)
func (c *Channel) ReplyWelcome(ctx context.Context, reqID string, content string) error {
	if !c.IsRunning() {
		return ErrNotConnected
	}

	body := c.handler.BuildTextReply(content)
	_, err := c.wsManager.SendReply(ctx, reqID, body, WsCmdResponseWelcome)
	return err
}

// ReplyMarkdown 回复Markdown消息
func (c *Channel) ReplyMarkdown(ctx context.Context, reqID string, content string) error {
	if !c.IsRunning() {
		return ErrNotConnected
	}

	body := c.handler.BuildMarkdownReply(content)
	_, err := c.wsManager.SendReply(ctx, reqID, body, WsCmdResponse)
	return err
}

// SendMessage 主动发送消息
func (c *Channel) SendMessage(ctx context.Context, chatID string, content string) error {
	if !c.IsRunning() {
		return ErrNotConnected
	}

	reqID := generateReqID(WsCmdSendMsg)
	body := c.handler.BuildSendMessage(chatID, c.handler.BuildMarkdownReply(content))
	_, err := c.wsManager.SendReply(ctx, reqID, body, WsCmdSendMsg)
	return err
}

// SendText 向企业微信主动发送一段文本，供数字分身最终结果回传使用。
func (c *Channel) SendText(ctx context.Context, chatID string, content string) error {
	return c.SendMessage(ctx, chatID, content)
}

// ReplyTemplateCard 回复模板卡片消息
func (c *Channel) ReplyTemplateCard(ctx context.Context, reqID string, card *TemplateCard, feedback *CardFeedback) error {
	if !c.IsRunning() {
		return ErrNotConnected
	}

	body := c.handler.BuildTemplateCardReply(card, feedback)
	_, err := c.wsManager.SendReply(ctx, reqID, body, WsCmdResponse)
	return err
}

// ReplyStreamWithCard 发送流式消息+模板卡片组合回复
func (c *Channel) ReplyStreamWithCard(ctx context.Context, reqID, streamID, content string, finish bool,
	card *TemplateCard, cardFeedback *CardFeedback) error {
	if !c.IsRunning() {
		return ErrNotConnected
	}

	body := c.handler.BuildStreamWithCardReply(streamID, content, finish, nil, nil, card, cardFeedback)
	_, err := c.wsManager.SendReply(ctx, reqID, body, WsCmdResponse)
	return err
}

// UpdateTemplateCard 更新模板卡片 (需在收到template_card_event事件5秒内调用)
func (c *Channel) UpdateTemplateCard(ctx context.Context, reqID string, card *TemplateCard, userIDs []string) error {
	if !c.IsRunning() {
		return ErrNotConnected
	}

	body := c.handler.BuildUpdateTemplateCard(card, userIDs)
	_, err := c.wsManager.SendReply(ctx, reqID, body, WsCmdResponseUpdate)
	return err
}

// SendTemplateCard 主动发送模板卡片消息
func (c *Channel) SendTemplateCard(ctx context.Context, chatID string, card *TemplateCard) error {
	if !c.IsRunning() {
		return ErrNotConnected
	}

	reqID := generateReqID(WsCmdSendMsg)
	body := c.handler.BuildSendMessage(chatID, c.handler.BuildTemplateCardReply(card, nil))
	_, err := c.wsManager.SendReply(ctx, reqID, body, WsCmdSendMsg)
	return err
}

// HandleRequest 处理请求消息（如 send_file）
func (c *Channel) HandleRequest(ctx context.Context, tp messages.SyncEventType, event *messages.Event) (*messages.InputMessage, error) {
	// 根据请求类型处理
	switch tp {
	case messages.SyncEventTypeSendFile:
		return c.handleSendFileRequest(ctx, event)
	default:
		// 不支持的请求类型，返回 nil 表示不处理
		return nil, nil
	}
}

// handleSendFileRequest 处理发送文件请求
func (c *Channel) handleSendFileRequest(ctx context.Context, event *messages.Event) (*messages.InputMessage, error) {
	if !c.IsRunning() {
		return nil, errors.New("发送失败：通道未连接")
	}
	request := event.Message
	// 从 request.Media 获取文件路径
	if len(request.Media) == 0 {
		return nil, errors.New("发送失败：未提供文件")
	}

	filePath := request.Media[0].URL
	fileType := string(request.Media[0].Type)
	if fileType == string(messages.MediaTypeFile) {
		fileType = "file" //注意微信临时文件上传时文件类型是：file
	}
	caption := request.Media[0].Metadata.GetString("caption")

	// 实现微信发送文件逻辑
	c.logger.Info("Send file request received", "file_path", filePath, "chat_id", event.Sender.ChatID, "caption", caption, "media_type", request.Media[0].MimeType)

	// 1. 读取文件
	var fileData []byte
	var err error
	if !strings.HasPrefix(filePath, "http") {
		fileData, err = os.ReadFile(filePath)
	} else {
		// 1. 发起网络请求获取文件
		resp, herr := http.Get(filePath)
		if herr == nil {
			defer resp.Body.Close() // 记得用完关闭连接
			// 检查 HTTP 状态码是否为 200 OK
			if resp.StatusCode == http.StatusOK {
				// 2. 将网络流（Body）读取为 []byte 字节数组
				// 这步拿到的 fileBytes，就跟你用 os.ReadFile 读本地文件拿到的是一模一样的
				fileData, err = io.ReadAll(resp.Body)
			} else {
				err = fmt.Errorf("文件下载失败，状态码: %d", resp.StatusCode)
			}
		} else {
			err = fmt.Errorf("网络请求失败: %w", herr)
		}
	}
	if err != nil {
		return nil, err
	}

	// 2. 上传文件获取 media_id
	filename := filepath.Base(filePath)
	mediaID, err := c.UploadMedia(ctx, fileType, filename, fileData)
	if err != nil {
		return nil, fmt.Errorf("文件读取失败:%w", err)
	}

	// 3. 发送文件消息,这里用主动发送消息不要回复消息，因为回复的消息可能还在流式输出这会导致企业微信判断有2个客户端在回复数据，发生异常
	//reqID := request.Metadata["req_id"].(string)
	//cmd := WsCmdResponse
	//if reqID == "" {
	reqID := generateReqID(WsCmdSendMsg)
	cmd := WsCmdSendMsg
	//}
	body := c.handler.BuildSendMessage(event.Sender.ChatID, map[string]any{
		"msgtype": fileType,
		fileType: map[string]any{
			"media_id": mediaID,
		},
	})
	_, err = c.wsManager.SendReply(ctx, reqID, body, cmd)
	if err != nil {
		return nil, fmt.Errorf("文件发送失败:%w", err)
	}
	return &messages.InputMessage{
		Content: "✅ 文件已成功发送",
	}, nil
}

// getStringFromMap 从 map 中获取字符串值
func getStringFromMap(m map[string]any, key string) (string, bool) {
	if m == nil {
		return "", false
	}
	v, ok := m[key]
	if !ok {
		return "", false
	}
	if s, ok := v.(string); ok {
		return s, true
	}
	return "", false
}
