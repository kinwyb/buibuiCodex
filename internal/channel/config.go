package channel

import (
	"github.com/kinwyb/buibuiCodex/internal/channel/config"
)

// ChannelsConfig 通道配置
type ChannelsConfig struct {
	WxCom          *config.WxComChannelConfig   `json:"wxcom"`
	ThreadBindings []config.ThreadBindingConfig `json:"thread_bindings"`
}
