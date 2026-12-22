package wxcom

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/kinwyb/buibuiCodex/channel"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

type fakeWxDelegator struct {
	req messages.DelegationRequest
}

func (f *fakeWxDelegator) Delegate(_ context.Context, req messages.DelegationRequest) (*messages.DelegationResult, error) {
	f.req = req
	return &messages.DelegationResult{AckText: "已转给在线数字分身"}, nil
}

func (f *fakeWxDelegator) CancelLatest(context.Context, messages.ExecutorType, messages.DelegationOrigin) (bool, error) {
	return false, nil
}

type fakeWxTextSender struct {
	chatID string
	text   string
}

func (s *fakeWxTextSender) SendText(_ context.Context, chatID, content string) error {
	s.chatID = chatID
	s.text = content
	return nil
}

func newWxInboundTestChannel(t *testing.T, delegator channel.Delegator, sender channel.TextSender) *Channel {
	t.Helper()
	msgBus := common.NewMessageBus(4)
	t.Cleanup(func() { msgBus.Close() })
	base := channel.NewChannelBase("wxcom:work", "bot-1", channel.BaseChannelConfig{Enabled: true}, msgBus, "codex")
	c := &Channel{
		BaseChannel: base,
		config:      &WxComConfig{Enabled: true, BotID: "bot-1", Secret: "secret"},
		logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		handler:     NewMessageHandler(slog.New(slog.NewTextHandler(io.Discard, nil))),
	}
	base.ConfigureDigitalTwin(delegator, nil, sender, channel.DigitalTwinPolicy{
		Enabled:         true,
		PrivateChatOnly: true,
		AllowedSenders:  []string{"wx-u1"},
		UserMap:         map[string]string{"wx-u1": "Emp001"},
	})
	return c
}

func TestWxComDelegatesNormalizedInboundThroughChannelBase(t *testing.T) {
	delegator := &fakeWxDelegator{}
	sender := &fakeWxTextSender{}
	c := newWxInboundTestChannel(t, delegator, sender)
	frame := &WsFrame{
		Headers: map[string]string{"req_id": "msg-1"},
		Body: map[string]any{
			"msgtype":  MsgTypeText,
			"chattype": "single",
			"from":     map[string]any{"userid": "wx-u1"},
			MsgTypeText: map[string]any{
				"content": "查询今天的订单",
			},
		},
	}

	c.handleMessage(frame)

	if delegator.req.UserID != "Emp001" || delegator.req.Content != "查询今天的订单" {
		t.Fatalf("委派内容不正确: %+v", delegator.req)
	}
	if delegator.req.Origin.Channel != "wxcom:work" || delegator.req.Origin.AccountID != "bot-1" ||
		delegator.req.Origin.ChatID != "wx-u1" || delegator.req.Origin.MessageID != "msg-1" {
		t.Fatalf("委派来源不正确: %+v", delegator.req.Origin)
	}
	if sender.chatID != "wx-u1" || sender.text != "已转给在线数字分身" {
		t.Fatalf("受理提示不正确: chatID=%q text=%q", sender.chatID, sender.text)
	}
}

func TestWxComMergedMediaIsDelegatedAsOneInput(t *testing.T) {
	delegator := &fakeWxDelegator{}
	sender := &fakeWxTextSender{}
	c := newWxInboundTestChannel(t, delegator, sender)
	pending := &messages.InputMessage{
		Media: []messages.Media{{
			Type: messages.MediaTypeFile,
			URL:  "/tmp/报价.xlsx",
		}},
	}
	const mediaKey = "wxcom:work_bot-1_wx-u1_wx-u1"
	c.handler.mediaMsgStore.Store(mediaKey, pending)
	msg := &WsMessage{
		Frame:    &WsFrame{Headers: map[string]string{"req_id": "msg-2"}},
		MsgType:  MsgTypeText,
		ChatType: "single",
		ChatID:   "wx-u1",
		UserID:   "wx-u1",
		Content:  "分析这个报价",
	}

	inbound := c.handler.ConvertToInbound(msg, c.Name(), c.config.BotID)
	if inbound == nil {
		t.Fatal("文件和后续文本应合并成一条入站消息")
	}
	if err := c.PublishInbound(context.Background(), inbound); err != nil {
		t.Fatalf("发布归一化消息失败: %v", err)
	}

	if delegator.req.Content != "分析这个报价" || len(delegator.req.Media) != 1 ||
		delegator.req.Media[0].URL != "/tmp/报价.xlsx" {
		t.Fatalf("文件和文本应整体委派: %+v", delegator.req)
	}
}

func TestWxComMixedImageIsDelegatedWithText(t *testing.T) {
	delegator := &fakeWxDelegator{}
	sender := &fakeWxTextSender{}
	c := newWxInboundTestChannel(t, delegator, sender)
	frame := &WsFrame{
		Headers: map[string]string{"req_id": "msg-3"},
		Body: map[string]any{
			"msgtype":  MsgTypeMixed,
			"chattype": "single",
			"from":     map[string]any{"userid": "wx-u1"},
			MsgTypeMixed: map[string]any{
				"msg_item": []any{
					map[string]any{
						"msgtype":   MsgTypeText,
						MsgTypeText: map[string]any{"content": "分析这张图"},
					},
					map[string]any{
						"msgtype":    MsgTypeImage,
						MsgTypeImage: map[string]any{"url": "https://example.com/chart.png", "aeskey": "key"},
					},
				},
			},
		},
	}

	msg, err := c.handler.ParseInboundMessage(frame)
	if err != nil {
		t.Fatalf("解析图文混排失败: %v", err)
	}
	inbound := c.handler.ConvertToInbound(msg, c.Name(), c.config.BotID)
	if inbound == nil {
		t.Fatal("图文混排应生成入站消息")
	}
	if err := c.PublishInbound(context.Background(), inbound); err != nil {
		t.Fatalf("发布归一化消息失败: %v", err)
	}

	if delegator.req.Content != "分析这张图" || len(delegator.req.Media) != 1 ||
		delegator.req.Media[0].Type != messages.MediaTypeImage ||
		delegator.req.Media[0].URL != "https://example.com/chart.png" {
		t.Fatalf("图文混排应带图片整体委派: %+v", delegator.req)
	}
}
