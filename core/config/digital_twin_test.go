package config

import "testing"

func TestDelegationConfigDefaultsClosed(t *testing.T) {
	var cfg *DelegationConfig
	if cfg.IsEnabled() {
		t.Fatal("未配置 delegation 时应默认关闭")
	}
}

func TestDigitalTwinConfigDefaults(t *testing.T) {
	var account *WxComAccountConfig
	if account.DigitalTwinEnabled() {
		t.Fatal("nil 企业微信账号不应启用分身")
	}

	private := false
	cfg := &WxComAccountConfig{
		DigitalTwin: &DigitalTwinConfig{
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
	if got := cfg.DigitalTwin.ModeOrDefault(); got != DigitalTwinModeRead {
		t.Fatalf("未配置 mode 时应默认 read，实际 %q", got)
	}
	cfg.DigitalTwin.Mode = DigitalTwinModeAction
	if !cfg.DigitalTwin.ValidMode() || cfg.DigitalTwin.ModeOrDefault() != DigitalTwinModeAction {
		t.Fatal("action 应为合法分身模式")
	}
	cfg.DigitalTwin.Mode = "admin"
	if cfg.DigitalTwin.ValidMode() {
		t.Fatal("未知分身模式不应通过校验")
	}

	cfg.DigitalTwin.PrivateChatOnly = nil
	if !cfg.DigitalTwin.PrivateChatOnlyEnabled() {
		t.Fatal("未配置 private_chat_only 时应默认只允许私聊")
	}
}
