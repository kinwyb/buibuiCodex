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

	if got := cfg.DigitalTwin.OfflineFallbackOrDefault(); got != DigitalTwinOfflineFallbackAgent {
		t.Fatalf("未配置 offline_fallback 时应默认降级普通助手，实际 %q", got)
	}
	if !cfg.DigitalTwin.ValidOfflineFallback() {
		t.Fatal("默认离线降级方式应通过校验")
	}
	cfg.DigitalTwin.OfflineFallback = DigitalTwinOfflineFallbackFail
	if !cfg.DigitalTwin.ValidOfflineFallback() || cfg.DigitalTwin.OfflineFallbackOrDefault() != DigitalTwinOfflineFallbackFail {
		t.Fatal("fail 应为合法离线降级方式")
	}
	cfg.DigitalTwin.OfflineFallback = "queue"
	if cfg.DigitalTwin.ValidOfflineFallback() {
		t.Fatal("未知离线降级方式不应通过校验")
	}
}

func TestDigitalTwinFixedUserTablesRoundTrip(t *testing.T) {
	workspace := t.TempDir()
	key := []byte("0123456789abcdef0123456789abcdef")
	runtime := validRuntimeConfig(workspace)
	account := runtime.Channels.WxCom.Accounts["work"]
	account.DigitalTwin = &DigitalTwinConfig{
		Enabled:         true,
		Mode:            DigitalTwinModeAction,
		AllowedSenders:  []string{"u1"},
		FixedUser:       "employee-1",
		OfflineFallback: DigitalTwinOfflineFallbackFail,
	}
	runtime.Channels.WxCom.Accounts["work"] = account

	tables, err := runtimeToTables(runtime, key)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables.ChannelDigitalTwins) != 1 || tables.ChannelDigitalTwins[0].FixedUser != "employee-1" {
		t.Fatalf("digital twin row = %+v", tables.ChannelDigitalTwins)
	}
	got, err := tablesToRuntime(tables, key, workspace)
	if err != nil {
		t.Fatal(err)
	}
	twin := got.Channels.WxCom.Accounts["work"].DigitalTwin
	if twin == nil || twin.FixedUser != "employee-1" || twin.Mode != DigitalTwinModeAction ||
		len(twin.AllowedSenders) != 1 || twin.AllowedSenders[0] != "u1" {
		t.Fatalf("digital twin roundtrip = %+v", twin)
	}
}
