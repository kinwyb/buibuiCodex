package config

import "testing"

func TestDelegationConfigDefaultsClosed(t *testing.T) {
	var cfg *DelegationConfig
	if cfg.IsEnabled() {
		t.Fatal("未配置 delegation 时应默认关闭")
	}
}

func TestWxComDigitalTwinConfigDefaults(t *testing.T) {
	var account *WxComAccountConfig
	if account.DigitalTwinEnabled() {
		t.Fatal("nil 企业微信账号不应启用分身")
	}

	private := false
	cfg := &WxComAccountConfig{
		DigitalTwin: &WxComDigitalTwinConfig{
			Enabled:         true,
			PrivateChatOnly: &private,
		},
	}
	if !cfg.DigitalTwinEnabled() {
		t.Fatal("显式启用后应返回 true")
	}
	if cfg.DigitalTwin.PrivateChatOnlyEnabled() {
		t.Fatal("private_chat_only=false 应被保留")
	}

	cfg.DigitalTwin.PrivateChatOnly = nil
	if !cfg.DigitalTwin.PrivateChatOnlyEnabled() {
		t.Fatal("未配置 private_chat_only 时应默认只允许私聊")
	}
}
