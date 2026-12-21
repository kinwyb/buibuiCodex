package sdk

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
)

func TestWxComConfigDefaults(t *testing.T) {
	cfg := &WxComConfig{BotID: "test_bot", Secret: "test_secret"}
	cfg.SetDefaults()

	if cfg.WSURL != DefaultWSURL {
		t.Errorf("Expected WSURL %s, got %s", DefaultWSURL, cfg.WSURL)
	}
	if cfg.HeartbeatInterval != DefaultHeartbeatInterval {
		t.Errorf("Expected HeartbeatInterval %d, got %d", DefaultHeartbeatInterval, cfg.HeartbeatInterval)
	}
	if cfg.ReconnectInterval != DefaultReconnectInterval {
		t.Errorf("Expected ReconnectInterval %d, got %d", DefaultReconnectInterval, cfg.ReconnectInterval)
	}
	if cfg.MaxReconnect != DefaultMaxReconnect {
		t.Errorf("Expected MaxReconnect %d, got %d", DefaultMaxReconnect, cfg.MaxReconnect)
	}
	if cfg.RequestTimeout != DefaultRequestTimeout {
		t.Errorf("Expected RequestTimeout %d, got %d", DefaultRequestTimeout, cfg.RequestTimeout)
	}
}

func TestWxComConfigValidation(t *testing.T) {
	cfg := &WxComConfig{Secret: "test_secret"}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != ErrBotIDRequired {
		t.Errorf("Expected ErrBotIDRequired, got %v", err)
	}

	cfg = &WxComConfig{BotID: "test_bot"}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != ErrSecretRequired {
		t.Errorf("Expected ErrSecretRequired, got %v", err)
	}

	cfg = &WxComConfig{BotID: "test_bot", Secret: "test_secret"}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		t.Errorf("Expected no error, got %v", err)
	}
}

func TestWxComError(t *testing.T) {
	if ErrBotIDRequired.Error() != "bot_id is required" || ErrBotIDRequired.Code != 1001 {
		t.Errorf("WxComError 内容不正确: %+v", ErrBotIDRequired)
	}
}

func TestConstants(t *testing.T) {
	if WsCmdSubscribe != "aibot_subscribe" {
		t.Errorf("Expected WsCmdSubscribe 'aibot_subscribe', got '%s'", WsCmdSubscribe)
	}
	if MsgTypeText != "text" {
		t.Errorf("Expected MsgTypeText 'text', got '%s'", MsgTypeText)
	}
	if EventTypeEnterChat != "enter_chat" {
		t.Errorf("Expected EventTypeEnterChat 'enter_chat', got '%s'", EventTypeEnterChat)
	}
	if DefaultWSURL != "wss://openws.work.weixin.qq.com" {
		t.Errorf("Expected DefaultWSURL 'wss://openws.work.weixin.qq.com', got '%s'", DefaultWSURL)
	}
}

func TestCardTypeConstants(t *testing.T) {
	if CardTypeTextNotice != "text_notice" || CardTypeButtonInteraction != "button_interaction" ||
		CardTypeVoteInteraction != "vote_interaction" || CardTypeMultipleInteraction != "multiple_interaction" {
		t.Fatal("卡片类型常量值不正确")
	}
}

func TestUploadCommandConstants(t *testing.T) {
	if WsCmdUploadMediaInit != "aibot_upload_media_init" ||
		WsCmdUploadMediaChunk != "aibot_upload_media_chunk" ||
		WsCmdUploadMediaFinish != "aibot_upload_media_finish" {
		t.Fatal("上传命令常量值不正确")
	}
}

func TestComputeMD5(t *testing.T) {
	if got := fmt.Sprintf("%x", computeMD5([]byte("hello"))); got != "5d41402abc4b2a76b9719d911017c592" {
		t.Errorf("MD5 不正确: %s", got)
	}
	if got := fmt.Sprintf("%x", computeMD5([]byte{})); got != "d41d8cd98f00b204e9800998ecf8427e" {
		t.Errorf("空数据 MD5 不正确: %s", got)
	}
}

func TestGetStringFromMap(t *testing.T) {
	if v, ok := getStringFromMap(map[string]any{"key": "value"}, "key"); !ok || v != "value" {
		t.Errorf("Expected 'value', got '%v', ok=%v", v, ok)
	}
	if _, ok := getStringFromMap(map[string]any{"key": "value"}, "missing"); ok {
		t.Error("missing key 不应返回 ok")
	}
	if _, ok := getStringFromMap(nil, "key"); ok {
		t.Error("nil map 不应返回 ok")
	}
	if _, ok := getStringFromMap(map[string]any{"num": 123}, "num"); ok {
		t.Error("非 string 值不应返回 ok")
	}
}

func TestUploadMediaRejectsLargeFile(t *testing.T) {
	m := &WsManager{isConnected: true, logger: slog.Default()}
	// 超过 100 分片（100 * 512KB + 1）
	data := make([]byte, 100*512*1024+1)
	if _, err := m.UploadMedia(context.Background(), "file", "large.bin", data); err == nil {
		t.Fatal("超过 100 分片应报错")
	}
}

func TestUploadMediaNotConnected(t *testing.T) {
	m := &WsManager{logger: slog.Default()}
	if _, err := m.UploadMedia(context.Background(), "file", "test.txt", []byte("hello")); err != ErrNotConnected {
		t.Errorf("Expected ErrNotConnected, got %v", err)
	}
}
