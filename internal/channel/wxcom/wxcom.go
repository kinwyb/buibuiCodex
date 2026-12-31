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
	"strings"
	"sync"
	"uuid"

	"github.com/kinwyb/buibuiCodex/internal/channel/base"
	"github.com/kinwyb/buibuiCodex/internal/channel/config"
	"github.com/kinwyb/buibuiCodex/internal/channel/wxcom/sdk"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

const WxCom base.TypeName = "wxcom"

// tempFilePath 媒体文件临时目录（与旧实现一致：./tmp）
var tempFilePath, _ = filepath.Abs("./tmp")

var _ base.IChannel = (*Channel)(nil)

// Channel 企业微信智能机器人Channel实现
type Channel struct {
	*base.Channel
	// WebSocket管理器
	wsManager *sdk.WsManager
	// 消息处理器
	handler *wsHandler
	// 消息转换器
	convert *messageConvert
	// 配置
	config *sdk.WxComConfig
	// 流式消息缓冲
	streamBuf *base.StreamBuffer
	// logger
	logger *slog.Logger
	// streamid count
	streamIDMapLock sync.RWMutex
	streamIDMap     map[string]int
}

// NewWxComChannel 创建企业微信Channel
func NewWxComChannel(pusher base.InputMessagePusher, cfg *config.WxComAccountConfig, account string) (*Channel, error) {
	return NewWxComChannelWithAccount(pusher, &sdk.WxComConfig{
		Enabled:           cfg.Enabled,
		BotID:             cfg.BotID,
		Secret:            cfg.Secret,
		WSURL:             cfg.WSURL,
		HeartbeatInterval: cfg.HeartbeatInterval,
		ReconnectInterval: cfg.ReconnectInterval,
		MaxReconnect:      cfg.MaxReconnect,
		RequestTimeout:    cfg.RequestTimeout,
	}, account, cfg.DefaultAgent, nil, cfg.AllowedIDs)
}

// NewWxComChannelWithAccount 创建企业微信Channel（带账号标识）
// accountID 用于多账号场景，生成唯一 channel 名称：wxCom:accountID
// defaultAgent 用于指定默认处理的 agent 名称
func NewWxComChannelWithAccount(
	pusher base.InputMessagePusher,
	cfg *sdk.WxComConfig,
	accountID string,
	defaultAgent string,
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
	channelName := string(WxCom)
	if accountID != "" {
		channelName = string(WxCom) + ":" + accountID
	}

	logger := slog.Default().With("channel", channelName, "bot_id", cfg.BotID)

	// 创建基础实现
	baseChannel := base.NewBaseChannel(channelName, cfg.BotID, allowedIDs, defaultAgent, pusher)

	policy := messages.DigitalTwinPolicy{}
	if digitalTwin != nil {
		policy.Enabled = digitalTwin.Enabled
		policy.Mode = messages.DelegationMode(digitalTwin.ModeOrDefault())
		policy.PrivateChatOnly = digitalTwin.PrivateChatOnlyEnabled()
		policy.FallbackToAgent = digitalTwin.OfflineFallbackOrDefault() == config.DigitalTwinOfflineFallbackAgent
		policy.AllowedSenders = digitalTwin.AllowedSenders
		policy.UserMap = digitalTwin.UserMap
		policy.FixedUser = digitalTwin.FixedUser
	}
	baseChannel.SetPolicy(&policy)

	// 创建消息处理器
	handler := newWsHandler(context.Background(), logger, channelName, cfg.BotID, baseChannel)

	// 创建WebSocket管理器
	wsManager := sdk.NewWsManager(cfg, logger, handler, files.NewTempFile(tempFilePath))

	handler.SetWs(wsManager)

	c := &Channel{
		Channel:     baseChannel,
		wsManager:   wsManager,
		handler:     handler,
		config:      cfg,
		logger:      logger,
		streamIDMap: make(map[string]int),
		convert:     handler.convert,
	}
	c.streamBuf = base.NewStreamBufferWithDone(messages.StreamingModeAccumulate, c.sendStream, c.cleanupStreamID)
	return c, nil
}

func (c *Channel) TypeName() base.TypeName {
	return WxCom
}

// IsRunning 是否运行中（通道已启动且 WebSocket 已连接）
func (c *Channel) IsRunning() bool {
	return c.Channel.IsRunning() && c.wsManager.IsConnected()
}

// Start 启动Channel
func (c *Channel) Start(ctx context.Context) error {
	if !c.config.Enabled {
		c.logger.Info("WxCom channel is disabled")
		return nil
	}
	if c.Channel.IsRunning() {
		return nil
	}
	err := c.Channel.Start(ctx)
	if err != nil {
		return err
	}

	c.logger.Info("Starting WxCom channel")
	// 建立WebSocket连接
	if err := c.wsManager.Connect(ctx); err != nil {
		return fmt.Errorf("failed to connect WebSocket: %w", err)
	}

	c.logger.Info("WxCom channel started")

	return nil
}

// Stop 停止Channel
func (c *Channel) Stop() error {

	if !c.Channel.IsRunning() {
		return nil
	}

	c.Channel.Stop()

	c.logger.Info("Stopping WxCom channel")

	// 停止流式缓冲
	if c.streamBuf != nil {
		c.streamBuf.Stop()
	}

	// 断开WebSocket连接
	c.wsManager.Disconnect()

	c.logger.Info("WxCom channel stopped")

	return nil
}

// SendMessage 发送完整消息
func (c *Channel) SendMessage(ctx context.Context, event *messages.Event) error {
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
	cmd := sdk.WsCmdResponse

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
		reqID = generateReqID(sdk.WsCmdSendMsg)
		cmd = sdk.WsCmdSendMsg
	}

	// req_id 作为 streamID
	streamID := reqID

	// 发送流式消息
	finish := !msg.IsDetla

	if cmd == sdk.WsCmdResponse {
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

	body := c.convert.BuildStreamReply(streamID, msg.ReasoningContent, msg.Content, finish, nil, nil)

	if cmd == sdk.WsCmdSendMsg {
		if !finish {
			return nil
		}
		body = c.convert.BuildMarkdownReply(msg.Content)
		body["chatid"] = event.Sender.ChatID
	}

	_, err := c.wsManager.SendReply(ctx, reqID, body, cmd)
	if err != nil {
		c.logger.Error("Failed to send stream message", "error", err)
		if strings.Contains(err.Error(), "stream message update expired") { //如果流式输出超时不允许更新了，修改流式数据ID尝试重新发送
			isRetryMsg := false
			if event.Metadata != nil {
				isRetryMsg = event.Metadata.GetBool("is_retry")
			}
			if isRetryMsg { //如果is_retry已经存在，还是提示失败就不再重复处理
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
	if msg.Metadata == nil {
		return ""
	}
	return msg.Metadata.GetString("event_type")
}

// sendEventReply 使用专用回复方法回复事件
func (c *Channel) sendEventReply(ctx context.Context, reqID, eventType string, msg *messages.Message) error {
	content := msg.Content
	//if msg.Error != "" {
	//	content = msg.Error
	//}

	switch eventType {
	case sdk.EventTypeEnterChat:
		if content == "" {
			content = "你好"
		}
		return c.handler.ReplyWelcome(ctx, reqID, content)

	case sdk.EventTypeTemplateCardEvent:
		return c.handler.UpdateTemplateCard(ctx, reqID, NewTextNoticeCard("任务完成", content), nil)

	case sdk.EventTypeFeedbackEvent:
		return c.handler.ReplyWelcome(ctx, reqID, content)

	default:
		_, err := c.wsManager.SendReply(ctx, reqID, c.handler.convert.BuildTextReply(content), sdk.WsCmdResponse)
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
		if c.handler.isUIActionApproval(event) {
			return c.handler.sendUIActionApproval(ctx, event)
		}

	case messages.EventRequestResolved:
		if event.Sender.ChatID != "" {
			return c.handler.SendText(ctx, event.Sender.ChatID, "审批已失效，操作未执行")
		}

	case messages.EventError: // 错误
		c.logger.Error("Chat error", "error", event.Message.Content, "chat_id", event.Sender.ChatID)
		_ = c.sendStream(ctx, event)
	}
	return nil
}

// SendText 向企业微信主动发送一段文本（不走流式回复），供通道外部的提示/回传使用
func (c *Channel) SendText(ctx context.Context, chatID string, content string) error {
	return c.handler.SendText(ctx, chatID, content)
}

// SendStream 以流式消息回复原消息（reqID），同一 streamID 可原地覆盖同一条气泡。
func (c *Channel) SendStream(ctx context.Context, reqID, streamID, content string, finish bool) error {
	return c.handler.SendStream(ctx, reqID, streamID, content, finish)
}

func (c *Channel) cleanupStreamID(reqID string) {
	if reqID == "" {
		return
	}
	c.streamIDMapLock.Lock()
	delete(c.streamIDMap, reqID)
	c.streamIDMapLock.Unlock()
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
	caption := ""
	if request.Media[0].Metadata != nil {
		caption = request.Media[0].Metadata.GetString("caption")
	}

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
	mediaID, err := c.wsManager.UploadMedia(ctx, fileType, filename, fileData)
	if err != nil {
		return nil, fmt.Errorf("文件读取失败:%w", err)
	}

	// 3. 发送文件消息,这里用主动发送消息不要回复消息，因为回复的消息可能还在流式输出这会导致企业微信判断有2个客户端在回复数据，发生异常
	//reqID := request.Metadata["req_id"].(string)
	//cmd := WsCmdResponse
	//if reqID == "" {
	reqID := generateReqID(sdk.WsCmdSendMsg)
	cmd := sdk.WsCmdSendMsg
	//}
	body := c.convert.BuildSendMessage(event.Sender.ChatID, map[string]any{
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

// generateReqID 生成请求ID
func generateReqID(cmd string) string {
	return fmt.Sprintf("%s_%s", cmd, uuid.New().String()[:8])
}
