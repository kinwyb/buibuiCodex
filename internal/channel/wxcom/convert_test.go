package wxcom

import (
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/channel/wxcom/sdk"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

func TestToWsMessageText(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "bot")
	frame := &sdk.WsFrame{
		Cmd:     sdk.WsCmdCallback,
		Headers: map[string]string{"req_id": "req-1"},
		Body: map[string]any{
			"msgtype":       sdk.MsgTypeText,
			"chattype":      "group",
			"chatid":        "test_chat",
			sdk.MsgTypeText: map[string]any{"content": "Hello, World!"},
		},
	}

	msg, err := conv.ToWsMessage(frame)
	if err != nil {
		t.Fatalf("解析消息失败: %v", err)
	}
	if msg.MsgType != sdk.MsgTypeText || msg.Content != "Hello, World!" || msg.ChatID != "test_chat" {
		t.Fatalf("解析结果不正确: %+v", msg)
	}
}

func TestToWsMessagePrivateChatUsesUserIDAsChatID(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "bot")
	frame := &sdk.WsFrame{
		Cmd:     sdk.WsCmdCallback,
		Headers: map[string]string{"req_id": "req-1"},
		Body: map[string]any{
			"msgtype":       sdk.MsgTypeText,
			"chattype":      "single",
			"from":          map[string]any{"userid": "zhangsan"},
			sdk.MsgTypeText: map[string]any{"content": "Hello!"},
		},
	}

	msg, err := conv.ToWsMessage(frame)
	if err != nil {
		t.Fatalf("解析消息失败: %v", err)
	}
	if msg.UserID != "zhangsan" || msg.ChatID != "zhangsan" {
		t.Fatalf("私聊 ChatID 应等于 UserID: %+v", msg)
	}
}

func TestToWsMessageImage(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "bot")
	frame := &sdk.WsFrame{
		Cmd:     sdk.WsCmdCallback,
		Headers: map[string]string{"req_id": "req-1"},
		Body: map[string]any{
			"msgtype": sdk.MsgTypeImage,
			sdk.MsgTypeImage: map[string]any{
				"url":    "https://example.com/image.jpg",
				"aeskey": "test_aes_key",
			},
			"chatid": "test_chat",
		},
	}

	msg, err := conv.ToWsMessage(frame)
	if err != nil {
		t.Fatalf("解析消息失败: %v", err)
	}
	if len(msg.Media) != 1 || msg.Media[0].URL != "https://example.com/image.jpg" ||
		msg.Media[0].AesKey != "test_aes_key" {
		t.Fatalf("图片媒体解析不正确: %+v", msg.Media)
	}
}

func TestToWsMessageMixedKeepsImage(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "bot")
	frame := &sdk.WsFrame{
		Cmd:     sdk.WsCmdCallback,
		Headers: map[string]string{"req_id": "req-1"},
		Body: map[string]any{
			"msgtype":  sdk.MsgTypeMixed,
			"chattype": "single",
			"from":     map[string]any{"userid": "zhangsan"},
			sdk.MsgTypeMixed: map[string]any{
				"msg_item": []any{
					map[string]any{
						"msgtype":       sdk.MsgTypeText,
						sdk.MsgTypeText: map[string]any{"content": "分析这张图"},
					},
					map[string]any{
						"msgtype":        sdk.MsgTypeImage,
						sdk.MsgTypeImage: map[string]any{"url": "https://example.com/chart.png", "aeskey": "mixed_aes_key"},
					},
				},
			},
		},
	}

	msg, err := conv.ToWsMessage(frame)
	if err != nil {
		t.Fatalf("解析消息失败: %v", err)
	}
	if msg.Content != "分析这张图" {
		t.Fatalf("图文混排文字解析不正确: %q", msg.Content)
	}
	if len(msg.Media) != 1 || msg.Media[0].Type != sdk.MsgTypeImage ||
		msg.Media[0].URL != "https://example.com/chart.png" || msg.Media[0].AesKey != "mixed_aes_key" {
		t.Fatalf("图文混排图片解析不正确: %+v", msg.Media)
	}
}

func TestToWsEvent(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "bot")
	frame := &sdk.WsFrame{
		Cmd:     sdk.WsCmdEventCallback,
		Headers: map[string]string{"req_id": "req-1"},
		Body: map[string]any{
			"msgtype": "event",
			"event": map[string]any{
				"eventtype": sdk.EventTypeEnterChat,
				"userid":    "test_user",
				"chatid":    "test_chat",
			},
		},
	}

	event, err := conv.ToWsEvent(frame)
	if err != nil {
		t.Fatalf("解析事件失败: %v", err)
	}
	if event.EventType != sdk.EventTypeEnterChat || event.UserID != "test_user" {
		t.Fatalf("事件解析不正确: %+v", event)
	}
}

func TestToInputMessage(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom:work", "test_bot")
	wsMsg := &sdk.WsMessage{
		Frame:    &sdk.WsFrame{Headers: map[string]string{"req_id": "req-1"}},
		MsgType:  sdk.MsgTypeText,
		ChatType: "single",
		ChatID:   "test_chat",
		UserID:   "test_user",
		Content:  "Hello",
	}

	inbound := conv.ToInputMessage(wsMsg)
	if inbound == nil {
		t.Fatal("应转换为入站消息")
	}
	if inbound.Sender.Channel != "wxcom:work" || inbound.Sender.AccountID != "test_bot" ||
		inbound.Sender.SenderID != "test_user" || inbound.Sender.ChatID != "test_chat" ||
		inbound.Sender.ChatType != messages.ChatTypeDirect {
		t.Fatalf("Sender 字段不正确: %+v", inbound.Sender)
	}
	if inbound.Content != "Hello" {
		t.Fatalf("Content = %q", inbound.Content)
	}
	if inbound.Metadata == nil || inbound.Metadata.RequestID() != "req-1" ||
		inbound.Metadata.GetString("wx_msgtype") != sdk.MsgTypeText {
		t.Fatalf("Metadata 不正确: %+v", inbound.Metadata)
	}
}

func TestToInputMessageMediaWaitsForNextText(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "test_bot")
	image := &sdk.WsFrame{Headers: map[string]string{"req_id": "req-img"}}
	imgMsg := &sdk.WsMessage{
		Frame:    image,
		MsgType:  sdk.MsgTypeImage,
		ChatType: "single",
		ChatID:   "u1",
		UserID:   "u1",
		Media:    []sdk.WsMedia{{Type: sdk.MsgTypeImage, URL: "https://example.com/a.png", AesKey: "k"}},
	}
	if inbound := conv.ToInputMessage(imgMsg); inbound != nil {
		t.Fatalf("无文字图片消息应先暂存，不直接发布: %+v", inbound)
	}

	textMsg := &sdk.WsMessage{
		Frame:    &sdk.WsFrame{Headers: map[string]string{"req_id": "req-text"}},
		MsgType:  sdk.MsgTypeText,
		ChatType: "single",
		ChatID:   "u1",
		UserID:   "u1",
		Content:  "看下图",
	}
	inbound := conv.ToInputMessage(textMsg)
	if inbound == nil {
		t.Fatal("后续文字消息应携带暂存图片发布")
	}
	if inbound.Content != "看下图" || len(inbound.Media) != 1 || inbound.Media[0].URL != "https://example.com/a.png" {
		t.Fatalf("图片未合并到文字消息: %+v", inbound)
	}
	if inbound.Media[0].Metadata == nil || inbound.Media[0].Metadata.AesKey() != "k" {
		t.Fatalf("媒体 aeskey 丢失: %+v", inbound.Media[0].Metadata)
	}
}

func TestBuildStreamReply(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "bot")
	body := conv.BuildStreamReply("stream_123", "", "Hello", false, nil, nil)
	if body["msgtype"] != sdk.MsgTypeStream {
		t.Fatalf("msgtype = %v", body["msgtype"])
	}
	stream, ok := body["stream"].(map[string]any)
	if !ok {
		t.Fatal("缺少 stream")
	}
	if stream["id"] != "stream_123" || stream["content"] != "Hello" || stream["finish"] != false {
		t.Fatalf("stream 内容不正确: %+v", stream)
	}
}

func TestBuildMarkdownReply(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "bot")
	body := conv.BuildMarkdownReply("# Hello\nThis is **markdown**")
	if body["msgtype"] != sdk.MsgTypeMarkdown {
		t.Fatalf("msgtype = %v", body["msgtype"])
	}
	markdown, ok := body["markdown"].(map[string]any)
	if !ok || markdown["content"] != "# Hello\nThis is **markdown**" {
		t.Fatalf("markdown 内容不正确: %+v", body["markdown"])
	}
}

func TestBuildTemplateCardReply(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "bot")
	card := NewTextNoticeCard("通知标题", "通知内容")
	body := conv.BuildTemplateCardReply(card, &sdk.CardFeedback{ButtonDesc: "点击反馈"})
	if body["msgtype"] != sdk.MsgTypeTemplateCard {
		t.Fatalf("msgtype = %v", body["msgtype"])
	}
	cardMap, ok := body["template_card"].(map[string]any)
	if !ok {
		t.Fatal("缺少 template_card")
	}
	if cardMap["card_type"] != sdk.CardTypeTextNotice {
		t.Fatalf("card_type = %v", cardMap["card_type"])
	}
	feedback, ok := cardMap["feedback"].(map[string]any)
	if !ok || feedback["button_desc"] != "点击反馈" {
		t.Fatalf("feedback 不正确: %+v", cardMap["feedback"])
	}
}

func TestBuildStreamWithCardReply(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "bot")
	card := NewTextNoticeCard("卡片标题", "卡片内容")
	body := conv.BuildStreamWithCardReply("stream_123", "流式内容", false, nil, nil, card, &sdk.CardFeedback{ButtonDesc: "卡片反馈"})
	if body["msgtype"] != "stream_with_template_card" {
		t.Fatalf("msgtype = %v", body["msgtype"])
	}
	streamMap, ok := body["stream"].(map[string]any)
	if !ok || streamMap["id"] != "stream_123" {
		t.Fatalf("stream 不正确: %+v", body["stream"])
	}
	if cardMap, ok := body["template_card"].(map[string]any); !ok || cardMap["card_type"] != sdk.CardTypeTextNotice {
		t.Fatalf("template_card 不正确: %+v", body["template_card"])
	}
}

func TestBuildUpdateTemplateCard(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "bot")
	card := NewTextNoticeCard("更新标题", "更新内容")
	card.TaskID = "task_update"
	body := conv.BuildUpdateTemplateCard(card, []string{"user1", "user2"})
	if body["response_type"] != "update_template_card" {
		t.Fatalf("response_type = %v", body["response_type"])
	}
	userIDs, ok := body["userids"].([]string)
	if !ok || len(userIDs) != 2 {
		t.Fatalf("userids 不正确: %+v", body["userids"])
	}
}

func TestCardToMapWithAllFields(t *testing.T) {
	conv := newMessageConvert(nil, "wxcom", "bot")
	card := &sdk.TemplateCard{
		CardType:  sdk.CardTypeMultipleInteraction,
		Source:    &sdk.CardSource{IconURL: "https://icon.url", Desc: "来源描述"},
		MainTitle: &sdk.CardMainTitle{Title: "主标题", Desc: "主标题描述"},
		SubTitle:  &sdk.CardSubTitle{Title: "副标题", Desc: "副标题描述"},
		TaskID:    "task_full",
		SelectList: []sdk.CardSelectItem{
			{
				QuestionKey: "q1",
				Title:       "问题1",
				OptionList: []sdk.CardSelectOption{
					{ID: "opt1", Text: "选项1"},
					{ID: "opt2", Text: "选项2"},
				},
			},
		},
		SubmitButton: &sdk.CardSubmitButton{Text: "提交", Key: "submit_key"},
	}

	cardMap := conv.cardToMap(card)
	if cardMap["card_type"] != sdk.CardTypeMultipleInteraction || cardMap["task_id"] != "task_full" {
		t.Fatalf("卡片基础字段不正确: %+v", cardMap)
	}
	selectList, ok := cardMap["select_list"].([]map[string]any)
	if !ok || len(selectList) != 1 {
		t.Fatalf("select_list 不正确: %+v", cardMap["select_list"])
	}
}

func TestNewCards(t *testing.T) {
	text := NewTextNoticeCard("标题", "描述内容")
	if text.CardType != sdk.CardTypeTextNotice || text.MainTitle == nil || text.MainTitle.Title != "标题" {
		t.Fatalf("文本通知卡片不正确: %+v", text)
	}

	button := NewButtonInteractionCard("选择操作", "请选择", []sdk.CardButtonOption{
		{ID: "btn1", Text: "按钮1"},
		{ID: "btn2", Text: "按钮2"},
	}, "task_123")
	if button.CardType != sdk.CardTypeButtonInteraction || len(button.ButtonList) != 2 || button.TaskID != "task_123" {
		t.Fatalf("按钮交互卡片不正确: %+v", button)
	}
	if button.ButtonList[0].Key != "btn1" || button.ButtonList[1].Key != "btn2" {
		t.Fatalf("按钮 key 不正确: %+v", button.ButtonList)
	}

	vote := NewVoteInteractionCard("投票标题", []sdk.CardSelectOption{
		{ID: "opt1", Text: "选项1"},
		{ID: "opt2", Text: "选项2"},
	}, "vote_123")
	if vote.CardType != sdk.CardTypeVoteInteraction || len(vote.SelectList) != 1 || vote.TaskID != "vote_123" {
		t.Fatalf("投票卡片不正确: %+v", vote)
	}

	multi := NewMultipleInteractionCard("多选标题", vote.SelectList, "multi_123")
	if multi.CardType != sdk.CardTypeMultipleInteraction || multi.SubmitButton == nil || multi.TaskID != "multi_123" {
		t.Fatalf("多选卡片不正确: %+v", multi)
	}
}

func TestGenerateReqID(t *testing.T) {
	reqID := generateReqID(sdk.WsCmdSubscribe)
	if len(reqID) <= len(sdk.WsCmdSubscribe) || reqID[:len(sdk.WsCmdSubscribe)] != sdk.WsCmdSubscribe {
		t.Fatalf("reqID 前缀不正确: %q", reqID)
	}
	if reqID == generateReqID(sdk.WsCmdSubscribe) {
		t.Fatal("reqID 应唯一")
	}
}
