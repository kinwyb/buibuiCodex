package wiring

import (
	"fmt"

	coreconfig "github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/channel"
	channelconfig "github.com/kinwyb/buibuiCodex/internal/channel/config"
	"github.com/kinwyb/buibuiCodex/internal/channel/wxcom"
)

// ChannelConfigFromCore 把 core/config 的通道配置转换为 internal/channel 配置。
// 目前只有 wxcom 与 thread_bindings 进入 internal/channel，其余历史通道配置忽略。
func ChannelConfigFromCore(cfg *coreconfig.ChannelsConfig) *channel.ChannelsConfig {
	if cfg == nil {
		return nil
	}
	out := &channel.ChannelsConfig{
		ThreadBindings: channelThreadBindingsFromCore(cfg.ThreadBindings),
	}
	if cfg.WxCom != nil {
		accounts := make(map[string]channelconfig.WxComAccountConfig, len(cfg.WxCom.Accounts))
		for id, acc := range cfg.WxCom.Accounts {
			accounts[id] = channelconfig.WxComAccountConfig{
				Enabled:           acc.Enabled,
				BotID:             acc.BotID,
				Secret:            acc.Secret,
				WSURL:             acc.WSURL,
				HeartbeatInterval: acc.HeartbeatInterval,
				ReconnectInterval: acc.ReconnectInterval,
				MaxReconnect:      acc.MaxReconnect,
				RequestTimeout:    acc.RequestTimeout,
				AllowedIDs:        append([]string(nil), acc.AllowedIDs...),
				DefaultAgent:      acc.DefaultAgent,
				DigitalTwin:       channelDigitalTwinFromCore(acc.DigitalTwin),
			}
		}
		out.WxCom = &channelconfig.WxComChannelConfig{
			Enabled:  cfg.WxCom.Enabled,
			Accounts: accounts,
		}
	}
	return out
}

// ReloadWxComDigitalTwinSwitches 重新读取文件配置，同步已注册 wxcom 账号的数字分身开关。
// 启动时未注册的账号不会在运行中补建。
func ReloadWxComDigitalTwinSwitches(cfgPath string, manager *channel.Manager) error {
	cfg, err := coreconfig.Load(cfgPath)
	if err != nil {
		return err
	}
	if cfg.Channels == nil || cfg.Channels.WxCom == nil {
		return nil
	}
	for accountID, accountCfg := range cfg.Channels.WxCom.Accounts {
		channelName := string(wxcom.WxCom)
		if accountID != "" {
			channelName += ":" + accountID
		}
		if _, ok := manager.Get(channelName); !ok {
			continue
		}
		if err := manager.SetDigitalTwinEnabled(channelName, accountCfg.DigitalTwinEnabled()); err != nil {
			return fmt.Errorf("update %s digital twin switch: %w", channelName, err)
		}
	}
	return nil
}

func channelThreadBindingsFromCore(bindings []coreconfig.ThreadBindingConfig) []channelconfig.ThreadBindingConfig {
	if len(bindings) == 0 {
		return nil
	}
	out := make([]channelconfig.ThreadBindingConfig, 0, len(bindings))
	for _, b := range bindings {
		out = append(out, channelconfig.ThreadBindingConfig{
			SessionKey:    b.SessionKey,
			TargetChannel: b.TargetChannel,
			TargetAgent:   b.TargetAgent,
			Priority:      b.Priority,
		})
	}
	return out
}

func channelDigitalTwinFromCore(cfg *coreconfig.DigitalTwinConfig) *channelconfig.DigitalTwinConfig {
	if cfg == nil {
		return nil
	}
	out := &channelconfig.DigitalTwinConfig{
		Enabled:         cfg.Enabled,
		Mode:            cfg.Mode,
		OfflineFallback: cfg.OfflineFallback,
		AllowedSenders:  append([]string(nil), cfg.AllowedSenders...),
		FixedUser:       cfg.FixedUser,
	}
	if cfg.PrivateChatOnly != nil {
		v := *cfg.PrivateChatOnly
		out.PrivateChatOnly = &v
	}
	if cfg.UserMap != nil {
		out.UserMap = make(map[string]string, len(cfg.UserMap))
		for k, v := range cfg.UserMap {
			out.UserMap[k] = v
		}
	}
	return out
}
