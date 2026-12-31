package wxcom

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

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

func TestWxComChannelSendStreamUpdatesSameBubble(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var mu sync.Mutex
	var received []sdk.WsFrame
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var frame sdk.WsFrame
			if err := json.Unmarshal(raw, &frame); err != nil {
				return
			}
			mu.Lock()
			received = append(received, frame)
			mu.Unlock()
			// 回执：headers.req_id 与请求一致，让 SendReply 结束等待
			if err := conn.WriteJSON(&sdk.WsFrame{Headers: map[string]string{"req_id": frame.Headers["req_id"]}}); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	cfg := &config.WxComAccountConfig{
		Enabled: true,
		BotID:   "test_bot",
		Secret:  "test_secret",
		WSURL:   "ws" + strings.TrimPrefix(server.URL, "http"),
	}
	ch, err := NewWxComChannel(&fakeInputPusher{}, cfg, "work")
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.Start(context.Background()); err != nil {
		t.Fatalf("启动通道失败: %v", err)
	}
	defer ch.Stop()

	if err := ch.SendStream(context.Background(), "req-1", "req-1_dt", "已转给在线数字分身，正在执行", false); err != nil {
		t.Fatalf("受理回执流式发送失败: %v", err)
	}
	if err := ch.SendStream(context.Background(), "req-1", "req-1_dt", "最终结果", true); err != nil {
		t.Fatalf("结果覆盖流式发送失败: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	var streams []sdk.WsFrame
	for time.Now().Before(deadline) {
		mu.Lock()
		streams = streams[:0]
		for _, frame := range received {
			if frame.Cmd == sdk.WsCmdResponse {
				streams = append(streams, frame)
			}
		}
		mu.Unlock()
		if len(streams) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(streams) != 2 {
		t.Fatalf("应收到 2 条流式回复帧，实际 %d", len(streams))
	}

	wantContents := []string{"已转给在线数字分身，正在执行", "最终结果"}
	wantFinish := []bool{false, true}
	for i, frame := range streams {
		if frame.Headers["req_id"] != "req-1" {
			t.Fatalf("第 %d 帧未按原消息 req_id 回复: %+v", i, frame.Headers)
		}
		stream, ok := frame.Body["stream"].(map[string]any)
		if !ok {
			t.Fatalf("第 %d 帧不是 stream 消息: %+v", i, frame.Body)
		}
		if stream["id"] != "req-1_dt" || stream["content"] != wantContents[i] || stream["finish"] != wantFinish[i] {
			t.Fatalf("第 %d 帧应复用同一 streamID 原地覆盖: %+v", i, stream)
		}
	}
}
