package config

import "testing"

func TestDelegationConfigDefaultsClosedAndDeniesSources(t *testing.T) {
	var cfg *DelegationConfig
	if cfg.IsEnabled() {
		t.Fatal("未配置 delegation 时应默认关闭")
	}
	if cfg.AllowsChannel("wxcom:bot-main") {
		t.Fatal("nil 数字分身配置不应放行来源渠道")
	}
}

func TestDelegationConfigAllowsExactRegisteredChannel(t *testing.T) {
	cfg := &DelegationConfig{
		Enabled:         true,
		AllowedChannels: []string{" wxcom:bot-main ", ""},
	}
	if !cfg.AllowsChannel("wxcom:bot-main") {
		t.Fatal("配置的来源通道应允许")
	}
	if cfg.AllowsChannel("wxcom:other") {
		t.Fatal("多账号来源必须精确匹配，不能按前缀放行")
	}
	if cfg.AllowsChannel("") {
		t.Fatal("空来源通道不允许")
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
