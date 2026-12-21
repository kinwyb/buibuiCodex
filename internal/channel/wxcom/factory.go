package wxcom

import (
	"context"
	"fmt"

	"github.com/kinwyb/buibuiCodex/internal/channel"
	"github.com/kinwyb/buibuiCodex/internal/channel/base"
	"github.com/kinwyb/buibuiCodex/internal/channel/config"
	"github.com/kinwyb/buibuiCodex/internal/channel/wxcom/sdk"
)

func init() {
	channel.RegisterFactory(NewWxComFactory())
}

type wxcomFactory struct{}

func (w *wxcomFactory) TypeName() base.TypeName {
	return WxCom
}

func (w *wxcomFactory) CreateFromConfig(ctx context.Context, cfg *channel.ChannelsConfig, common *base.CommonConfig) ([]base.IChannel, error) {
	// 提取 wxcom 配置
	if cfg.WxCom == nil || !cfg.WxCom.Enabled {
		return nil, nil
	}

	wxcomCfg := cfg.WxCom
	var channels []base.IChannel

	// 从 accounts 创建实例
	for accountID, accountCfg := range wxcomCfg.Accounts {
		if !accountCfg.Enabled {
			continue
		}

		// 验证必要字段
		if accountCfg.BotID == "" || accountCfg.Secret == "" {
			return nil, fmt.Errorf("account '%s': bot_id and secret are required", accountID)
		}

		// 转换配置
		wxConfig := w.toWxComConfig(&accountCfg)

		// 创建实例，传入账号标识和默认 agent
		ch, err := NewWxComChannelWithAccount(
			common.Pusher,
			wxConfig,
			accountID,
			accountCfg.DefaultAgent,
			accountCfg.DigitalTwin,
			accountCfg.AllowedIDs,
		)
		if err != nil {
			return nil, fmt.Errorf("account '%s': %w", accountID, err)
		}
		channels = append(channels, ch)
	}

	return channels, nil
}

// toWxComConfig 将 config.WxComAccountConfig 转换为 wxcom.WxComConfig
func (w *wxcomFactory) toWxComConfig(cfg *config.WxComAccountConfig) *sdk.WxComConfig {
	return &sdk.WxComConfig{
		Enabled:           cfg.Enabled,
		BotID:             cfg.BotID,
		Secret:            cfg.Secret,
		WSURL:             cfg.WSURL,
		HeartbeatInterval: cfg.HeartbeatInterval,
		ReconnectInterval: cfg.ReconnectInterval,
		MaxReconnect:      cfg.MaxReconnect,
		RequestTimeout:    cfg.RequestTimeout,
	}
}

func NewWxComFactory() channel.IFactory {
	return &wxcomFactory{}
}
