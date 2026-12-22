package main

import (
	"context"

	coreconfig "github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/channel"
	channelconfig "github.com/kinwyb/buibuiCodex/internal/channel/config"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// channelConfigFromCore 把 core/config 的通道配置转换为 internal/channel 配置。
// 目前只有 wxcom 与 thread_bindings 进入 internal/channel，其余历史通道配置忽略。
func channelConfigFromCore(cfg *coreconfig.ChannelsConfig) *channel.ChannelsConfig {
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
		Enabled:        cfg.Enabled,
		Mode:           cfg.Mode,
		AllowedSenders: append([]string(nil), cfg.AllowedSenders...),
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

// channelInboundRouter 把 core/cron 的 PublishInbound 适配到 internal/channel.PushInputMessage。
type channelInboundRouter struct {
	channels *channel.Manager
}

func (r channelInboundRouter) PublishInbound(ctx context.Context, msg *messages.InputMessage) error {
	return r.channels.PushInputMessage(ctx, msg)
}
