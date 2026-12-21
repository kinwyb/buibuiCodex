package wxcom

import (
	"context"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/channel/config"
	"github.com/kinwyb/buibuiCodex/internal/channel/wxcom/sdk"
)

func TestWxComChannelAllowedIDs(t *testing.T) {
	cfg := &sdk.WxComConfig{Enabled: true, BotID: "test_bot", Secret: "test_secret"}
	ch, err := NewWxComChannelWithAccount(&fakeInputPusher{}, cfg, "work", "main", nil, []string{"user1"})
	if err != nil {
		t.Fatal(err)
	}
	if !ch.IsAllowed("user1") || ch.IsAllowed("user2") {
		t.Fatal("白名单校验不正确")
	}

	open, err := NewWxComChannelWithAccount(&fakeInputPusher{}, cfg, "open", "main", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !open.IsAllowed("anyone") {
		t.Fatal("空白名单应允许所有发送者")
	}
}

func TestNewWxComChannelWiresChannelNameAndDefaultAgent(t *testing.T) {
	pusher := &fakeInputPusher{}
	cfg := &config.WxComAccountConfig{
		Enabled:      true,
		BotID:        "test_bot",
		Secret:       "test_secret",
		DefaultAgent: "main",
		AllowedIDs:   []string{"user1"},
	}
	ch, err := NewWxComChannel(pusher, cfg, "work")
	if err != nil {
		t.Fatal(err)
	}
	if ch.handler.convert.channelName != "wxcom:work" || ch.handler.convert.botID != "test_bot" {
		t.Fatalf("channel 名称或账号 ID 映射不正确: %q %q",
			ch.handler.convert.channelName, ch.handler.convert.botID)
	}
	if ch.Name() != "wxcom:work" {
		t.Fatalf("Name = %q, 期望 wxcom:work", ch.Name())
	}
	if ch.AccountID() != "test_bot" {
		t.Fatalf("AccountID = %q, 期望 test_bot", ch.AccountID())
	}

	frame := &sdk.WsFrame{
		Headers: map[string]string{"req_id": "req-1"},
		Body: map[string]any{
			"msgtype":       sdk.MsgTypeText,
			"chattype":      "single",
			"from":          map[string]any{"userid": "user1"},
			sdk.MsgTypeText: map[string]any{"content": "hello"},
		},
	}
	ch.handler.handleMessage(frame)
	if len(pusher.pushed) != 1 || pusher.pushed[0].AgentName != "main" {
		t.Fatalf("默认 agent 未生效: %+v", pusher.pushed)
	}
}

func TestIsRunningRequiresConnectedWebSocket(t *testing.T) {
	cfg := &sdk.WxComConfig{Enabled: true, BotID: "test_bot", Secret: "test_secret"}
	ch, err := NewWxComChannelWithAccount(&fakeInputPusher{}, cfg, "work", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ch.IsRunning() {
		t.Fatal("未启动时不应视为运行中")
	}
	if err := ch.Channel.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer ch.Channel.Stop()
	if ch.IsRunning() {
		t.Fatal("WebSocket 未连接时不应视为运行中")
	}
}
