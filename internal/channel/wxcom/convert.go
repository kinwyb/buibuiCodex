package wxcom

import (
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/channel/wxcom/sdk"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// messageConvert 消息处理器
// 负责解析WebSocket帧并转换为bus消息格式
type messageConvert struct {
	logger        *slog.Logger
	mediaMsgStore *sync.Map
	channelName   string
	botID         string
}

// newMessageConvert 创建消息转换器
func newMessageConvert(logger *slog.Logger, channelName string, botID string) *messageConvert {
	return &messageConvert{
		logger:        logger,
		mediaMsgStore: &sync.Map{},
		channelName:   channelName,
		botID:         botID,
	}
}

// ToWsMessage 将WebSocket帧解析为入站消息
func (h *messageConvert) ToWsMessage(frame *sdk.WsFrame) (*sdk.WsMessage, error) {
	body := frame.Body
	if body == nil {
		return nil, fmt.Errorf("frame body is nil")
	}

	msgType, ok := body["msgtype"].(string)
	if !ok {
		return nil, fmt.Errorf("msgtype not found in body")
	}

	// 获取基本信息
	var userID, chatID, chatType string
	if from, ok := body["from"].(map[string]any); ok {
		userID = getString(from, "userid")
	}
	if rawChatType, ok := body["chattype"].(string); ok {
		chatType = rawChatType
		if chatType == "group" {
			if cid, ok := body["chatid"].(string); ok {
				chatID = cid
			}
		} else if chatType == "single" {
			chatID = userID // 私聊场景使用 userid 作为 chatid
		}
	}

	msg := &sdk.WsMessage{
		Frame:    frame,
		MsgType:  msgType,
		ChatType: chatType,
		ChatID:   chatID,
		UserID:   userID,
		MsgTime:  time.Now(),
	}

	// 根据消息类型解析内容
	switch msgType {
	case sdk.MsgTypeText:
		if text, ok := body[sdk.MsgTypeText].(map[string]any); ok {
			msg.Content = getString(text, "content")
		}

	case sdk.MsgTypeImage:
		if image, ok := body[sdk.MsgTypeImage].(map[string]any); ok {
			msg.Media = []sdk.WsMedia{{
				Type:   sdk.MsgTypeImage,
				URL:    getString(image, "url"),
				AesKey: getString(image, "aeskey"),
			}}
		}

	case sdk.MsgTypeMixed:
		if mixed, ok := body[sdk.MsgTypeMixed].(map[string]any); ok {
			items, _ := mixed["msg_item"].([]any)
			for _, item := range items {
				itemMap, ok := item.(map[string]any)
				if !ok {
					continue
				}
				switch getString(itemMap, "msgtype") {
				case sdk.MsgTypeText:
					if text, ok := itemMap[sdk.MsgTypeText].(map[string]any); ok {
						msg.Content = getString(text, "content")
					}
				case sdk.MsgTypeImage:
					if image, ok := itemMap[sdk.MsgTypeImage].(map[string]any); ok {
						msg.Media = append(msg.Media, sdk.WsMedia{
							Type:   sdk.MsgTypeImage,
							URL:    getString(image, "url"),
							AesKey: getString(image, "aeskey"),
						})
					}
				}
			}
		}

	case sdk.MsgTypeVoice:
		if voice, ok := body[sdk.MsgTypeVoice].(map[string]any); ok {
			msg.Content = getString(voice, "content") // 语音转文本内容
		}

	case sdk.MsgTypeFile:
		if file, ok := body[sdk.MsgTypeFile].(map[string]any); ok {
			msg.Media = []sdk.WsMedia{{
				Type:   sdk.MsgTypeFile,
				URL:    getString(file, "url"),
				AesKey: getString(file, "aeskey"),
			}}
		}
	}

	return msg, nil
}

// ToWsEvent 将WebSocket帧解析为事件
func (h *messageConvert) ToWsEvent(frame *sdk.WsFrame) (*sdk.WsEvent, error) {
	body := frame.Body
	if body == nil {
		return nil, fmt.Errorf("frame body is nil")
	}

	eventData, ok := body["event"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("event not found in body")
	}

	eventType := getString(eventData, "eventtype")
	eventKey := getString(eventData, "event_key")
	taskID := getString(eventData, "task_id")
	if cardEvent, ok := eventData["template_card_event"].(map[string]any); ok {
		if eventKey == "" {
			eventKey = getString(cardEvent, "event_key")
		}
		if taskID == "" {
			taskID = getString(cardEvent, "task_id")
		}
	}

	userID := getString(eventData, "userid")
	if from, ok := body["from"].(map[string]any); ok {
		userID = getString(from, "userid")
	}
	chatID := getString(body, "chatid")
	if chatID == "" {
		chatID = getString(eventData, "chatid")
	}
	if chatID == "" {
		chatID = userID
	}

	event := &sdk.WsEvent{
		Frame:     frame,
		EventType: eventType,
		UserID:    userID,
		ChatID:    chatID,
		EventKey:  eventKey,
		TaskID:    taskID,
		EventTime: time.Now(),
	}

	return event, nil
}

// ToInputMessage 将WsMessage转换为bus.InboundMessage
func (h *messageConvert) ToInputMessage(msg *sdk.WsMessage) *messages.InputMessage {
	chatType := messages.ChatType("")
	switch msg.ChatType {
	case "single":
		chatType = messages.ChatTypeDirect
	case "group":
		chatType = messages.ChatTypeGroup
	}
	inbound := &messages.InputMessage{
		ID:        msg.Frame.Headers["req_id"],
		Content:   strings.TrimSpace(msg.Content),
		Timestamp: msg.MsgTime,
	}
	inbound.Sender = &messages.Sender{
		Channel:   h.channelName,
		AccountID: h.botID,
		SenderID:  msg.UserID,
		ChatID:    msg.ChatID,
		ChatType:  chatType,
	}

	inbound.Metadata = messages.NewMetaData()
	inbound.Metadata.SetRequestID(inbound.ID)
	inbound.Metadata.SetValue("wx_msgtype", msg.MsgType) // 设置消息类型

	// 处理媒体
	for _, item := range msg.Media {
		media := messages.Media{
			URL:      item.URL,
			Metadata: messages.NewMediaMetaData(),
		}
		if item.AesKey != "" {
			media.Metadata.SetAesKey(item.AesKey)
		}
		switch item.Type {
		case sdk.MsgTypeImage:
			media.Type = messages.MediaTypeImage
		case sdk.MsgTypeFile:
			media.Type = messages.MediaTypeFile
		default:
			continue
		}
		inbound.Media = append(inbound.Media, media)
	}

	mediaKey := fmt.Sprintf("%s_%s_%s_%s", inbound.Sender.Channel, inbound.Sender.AccountID, inbound.Sender.ChatID, inbound.Sender.SenderID)
	if mediaData, ok := h.mediaMsgStore.LoadAndDelete(mediaKey); ok {
		oldIn := mediaData.(*messages.InputMessage)
		inbound.Media = append(inbound.Media, oldIn.Media...)
	}
	if inbound.Content == "" { //没有内容的的消息忽略
		if len(inbound.Media) > 0 { //附带图片或者文件的消息存储，等待下一条用户消息指令一起处理
			h.mediaMsgStore.Store(mediaKey, inbound)
		}
		return nil
	}

	return inbound
}

// BuildStreamReply 构建流式回复消息体
func (h *messageConvert) BuildStreamReply(streamID, reason string, content string, finish bool, msgItem []sdk.MixedItem, feedback *sdk.StreamFeedback) map[string]any {
	stream := map[string]any{
		"id":      streamID,
		"content": content,
		"finish":  finish,
	}
	if reason != "" && !finish {
		stream["content"] = "<think>" + reason + "</think>" + content
	}

	if finish && len(msgItem) > 0 {
		items := make([]map[string]any, len(msgItem))
		for i, item := range msgItem {
			itemMap := map[string]any{
				"msgtype": item.MsgType,
			}
			if item.Text != nil {
				itemMap[sdk.MsgTypeText] = map[string]any{
					"content": item.Text.Content,
				}
			}
			if item.Image != nil {
				itemMap[sdk.MsgTypeImage] = map[string]any{
					"url":    item.Image.URL,
					"aeskey": item.Image.AesKey,
				}
			}
			items[i] = itemMap
		}
		stream["msg_item"] = items
	}

	if feedback != nil {
		stream["feedback"] = map[string]any{
			"button_desc": feedback.ButtonDesc,
		}
	}

	return map[string]any{
		"msgtype": sdk.MsgTypeStream,
		"stream":  stream,
	}
}

// BuildMarkdownReply 构建Markdown回复消息体
func (h *messageConvert) BuildMarkdownReply(content string) map[string]any {
	return map[string]any{
		"msgtype": sdk.MsgTypeMarkdown,
		"markdown": map[string]any{
			"content": content,
		},
	}
}

// BuildTextReply 构建文本回复消息体
func (h *messageConvert) BuildTextReply(content string) map[string]any {
	return map[string]any{
		"msgtype": sdk.MsgTypeText,
		sdk.MsgTypeText: map[string]any{
			"content": content,
		},
	}
}

// BuildSendMessage 构建主动发送消息体
func (h *messageConvert) BuildSendMessage(chatID string, body map[string]any) map[string]any {
	result := map[string]any{
		"chatid": chatID,
	}
	maps.Copy(result, body)
	return result
}

// MessageToReply 将messages消息转换为回复消息
func (h *messageConvert) MessageToReply(message *messages.Message, streamID string) map[string]any {
	if message.IsDetla {
		// 使用流式回复格式
		return h.BuildStreamReply(streamID, message.ReasoningContent, message.Content, true, nil, nil)
	}
	content := message.Content
	reason := message.ReasoningContent
	if reason != "" {
		content = "<think>" + reason + "</think>" + content
	}
	return h.BuildMarkdownReply(content)
}

// getString 从map中获取字符串值
func getString(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// ParseBodyFromJSON 从JSON字符串解析消息体
func ParseBodyFromJSON(jsonStr string) (map[string]any, error) {
	var body map[string]any
	if err := json.Unmarshal([]byte(jsonStr), &body); err != nil {
		return nil, err
	}
	return body, nil
}

// MarshalFrame 将帧序列化为JSON
func MarshalFrame(frame *sdk.WsFrame) ([]byte, error) {
	return json.Marshal(frame)
}

// BuildTemplateCardReply 构建模板卡片回复消息体
func (h *messageConvert) BuildTemplateCardReply(card *sdk.TemplateCard, feedback *sdk.CardFeedback) map[string]any {
	cardMap := h.cardToMap(card)
	if feedback != nil {
		cardMap["feedback"] = map[string]any{
			"button_desc": feedback.ButtonDesc,
		}
	}

	return map[string]any{
		"msgtype":       sdk.MsgTypeTemplateCard,
		"template_card": cardMap,
	}
}

// BuildStreamWithCardReply 构建流式消息+模板卡片组合回复
func (h *messageConvert) BuildStreamWithCardReply(streamID, content string, finish bool,
	msgItem []sdk.MixedItem, streamFeedback *sdk.StreamFeedback, card *sdk.TemplateCard, cardFeedback *sdk.CardFeedback) map[string]any {

	stream := map[string]any{
		"id":      streamID,
		"content": content,
		"finish":  finish,
	}

	if finish && len(msgItem) > 0 {
		items := make([]map[string]any, len(msgItem))
		for i, item := range msgItem {
			itemMap := map[string]any{
				"msgtype": item.MsgType,
			}
			if item.Text != nil {
				itemMap[sdk.MsgTypeText] = map[string]any{
					"content": item.Text.Content,
				}
			}
			if item.Image != nil {
				itemMap[sdk.MsgTypeImage] = map[string]any{
					"url":    item.Image.URL,
					"aeskey": item.Image.AesKey,
				}
			}
			items[i] = itemMap
		}
		stream["msg_item"] = items
	}

	if streamFeedback != nil {
		stream["feedback"] = map[string]any{
			"button_desc": streamFeedback.ButtonDesc,
		}
	}

	body := map[string]any{
		"msgtype": "stream_with_template_card",
		"stream":  stream,
	}

	if card != nil {
		cardMap := h.cardToMap(card)
		if cardFeedback != nil {
			cardMap["feedback"] = map[string]any{
				"button_desc": cardFeedback.ButtonDesc,
			}
		}
		body["template_card"] = cardMap
	}

	return body
}

// BuildUpdateTemplateCard 构建更新模板卡片消息体
func (h *messageConvert) BuildUpdateTemplateCard(card *sdk.TemplateCard, userIDs []string) map[string]any {
	body := map[string]any{
		"response_type": "update_template_card",
		"template_card": h.cardToMap(card),
	}

	if len(userIDs) > 0 {
		body["userids"] = userIDs
	}

	return body
}

// cardToMap 将TemplateCard转换为map
func (h *messageConvert) cardToMap(card *sdk.TemplateCard) map[string]any {
	if card == nil {
		return nil
	}

	cardMap := map[string]any{
		"card_type": card.CardType,
	}

	if card.Source != nil {
		cardMap["source"] = map[string]any{
			"icon_url": card.Source.IconURL,
			"desc":     card.Source.Desc,
		}
	}

	if card.MainTitle != nil {
		cardMap["main_title"] = map[string]any{
			"title": card.MainTitle.Title,
			"desc":  card.MainTitle.Desc,
		}
	}

	if card.SubTitle != nil {
		cardMap["sub_title"] = map[string]any{
			"title": card.SubTitle.Title,
			"desc":  card.SubTitle.Desc,
		}
	}

	if card.EmphasisTitle != nil {
		cardMap["emphasis_title"] = map[string]any{
			"title": card.EmphasisTitle.Title,
			"desc":  card.EmphasisTitle.Desc,
		}
	}

	if card.TaskID != "" {
		cardMap["task_id"] = card.TaskID
	}

	if card.CardAction != nil {
		action := map[string]any{}
		if card.CardAction.Type > 0 {
			action["type"] = card.CardAction.Type
		}
		if card.CardAction.URL != "" {
			action["url"] = card.CardAction.URL
		}
		if card.CardAction.AppID != "" {
			action["appid"] = card.CardAction.AppID
		}
		if card.CardAction.PagePath != "" {
			action["pagepath"] = card.CardAction.PagePath
		}
		cardMap["card_action"] = action
	}

	if len(card.ButtonList) > 0 {
		buttons := make([]map[string]any, len(card.ButtonList))
		for i, button := range card.ButtonList {
			buttons[i] = map[string]any{
				"text": button.Text,
				"key":  button.Key,
			}
			if button.Style > 0 {
				buttons[i]["style"] = button.Style
			}
		}
		cardMap["button_list"] = buttons
	}

	if card.ButtonSelection != nil {
		selection := map[string]any{
			"question_key": card.ButtonSelection.QuestionKey,
			"title":        card.ButtonSelection.Title,
			"disable":      card.ButtonSelection.Disable,
			"selected_id":  card.ButtonSelection.SelectedID,
		}
		if len(card.ButtonSelection.OptionList) > 0 {
			options := make([]map[string]any, len(card.ButtonSelection.OptionList))
			for i, opt := range card.ButtonSelection.OptionList {
				options[i] = map[string]any{
					"id":      opt.ID,
					"text":    opt.Text,
					"disable": opt.Disable,
				}
			}
			selection["option_list"] = options
		}
		cardMap["button_selection"] = selection
	}

	if card.ButtonTextArea != nil {
		cardMap["button_textarea"] = map[string]any{
			"question_key": card.ButtonTextArea.QuestionKey,
			"title":        card.ButtonTextArea.Title,
			"disable":      card.ButtonTextArea.Disable,
			"placeholder":  card.ButtonTextArea.Placeholder,
			"value":        card.ButtonTextArea.Value,
		}
	}

	if len(card.SelectList) > 0 {
		selectList := make([]map[string]any, len(card.SelectList))
		for i, item := range card.SelectList {
			selectItem := map[string]any{
				"question_key": item.QuestionKey,
				"title":        item.Title,
				"disable":      item.Disable,
				"selected_id":  item.SelectedID,
			}
			if len(item.OptionList) > 0 {
				options := make([]map[string]any, len(item.OptionList))
				for j, opt := range item.OptionList {
					options[j] = map[string]any{
						"id":      opt.ID,
						"text":    opt.Text,
						"disable": opt.Disable,
					}
				}
				selectItem["option_list"] = options
			}
			selectList[i] = selectItem
		}
		cardMap["select_list"] = selectList
	}

	if card.SubmitButton != nil {
		cardMap["submit_button"] = map[string]any{
			"text":    card.SubmitButton.Text,
			"key":     card.SubmitButton.Key,
			"disable": card.SubmitButton.Disable,
		}
	}

	if card.ImageTextArea != nil {
		cardMap["image_text_area"] = map[string]any{
			"type":      card.ImageTextArea.Type,
			"url":       card.ImageTextArea.URL,
			"title":     card.ImageTextArea.Title,
			"desc":      card.ImageTextArea.Desc,
			"image_url": card.ImageTextArea.ImageURL,
		}
	}

	if len(card.VerticalContent) > 0 {
		content := make([]map[string]any, len(card.VerticalContent))
		for i, item := range card.VerticalContent {
			content[i] = map[string]any{
				"title": item.Title,
				"desc":  item.Desc,
			}
		}
		cardMap["vertical_content"] = content
	}

	return cardMap
}

// NewTextNoticeCard 创建文本通知卡片
func NewTextNoticeCard(title, desc string) *sdk.TemplateCard {
	return &sdk.TemplateCard{
		CardType: sdk.CardTypeTextNotice,
		MainTitle: &sdk.CardMainTitle{
			Title: title,
			Desc:  desc,
		},
	}
}

// NewButtonInteractionCard 创建按钮交互卡片
func NewButtonInteractionCard(title, desc string, buttons []sdk.CardButtonOption, taskID string) *sdk.TemplateCard {
	buttonList := make([]sdk.CardButton, len(buttons))
	for i, button := range buttons {
		buttonList[i] = sdk.CardButton{Text: button.Text, Key: button.ID, Style: 1}
	}
	return &sdk.TemplateCard{
		CardType: sdk.CardTypeButtonInteraction,
		MainTitle: &sdk.CardMainTitle{
			Title: title,
			Desc:  desc,
		},
		ButtonList: buttonList,
		TaskID:     taskID,
	}
}

// NewVoteInteractionCard 创建投票选择卡片
func NewVoteInteractionCard(title string, options []sdk.CardSelectOption, taskID string) *sdk.TemplateCard {
	return &sdk.TemplateCard{
		CardType: sdk.CardTypeVoteInteraction,
		MainTitle: &sdk.CardMainTitle{
			Title: title,
		},
		SelectList: []sdk.CardSelectItem{
			{
				OptionList: options,
			},
		},
		TaskID: taskID,
	}
}

// NewMultipleInteractionCard 创建多项选择卡片
func NewMultipleInteractionCard(title string, selectItems []sdk.CardSelectItem, taskID string) *sdk.TemplateCard {
	return &sdk.TemplateCard{
		CardType: sdk.CardTypeMultipleInteraction,
		MainTitle: &sdk.CardMainTitle{
			Title: title,
		},
		SelectList:   selectItems,
		SubmitButton: &sdk.CardSubmitButton{Text: "提交"},
		TaskID:       taskID,
	}
}
