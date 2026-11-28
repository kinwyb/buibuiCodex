package config

import "strings"

// DelegationConfig 数字分身总开关与来源渠道白名单。
type DelegationConfig struct {
	Enabled         bool     `json:"enabled"`
	AllowedChannels []string `json:"allowed_channels"`
}

// AllowsChannel 判断来源通道是否允许向数字分身总线委派。未配置时默认拒绝。
func (c *DelegationConfig) AllowsChannel(channel string) bool {
	if c == nil || !c.Enabled {
		return false
	}
	channel = strings.TrimSpace(channel)
	if channel == "" {
		return false
	}
	for _, allowed := range c.AllowedChannels {
		if strings.TrimSpace(allowed) == channel {
			return true
		}
	}
	return false
}

// IsEnabled 返回数字分身总开关是否启用。
func (c *DelegationConfig) IsEnabled() bool {
	return c != nil && c.Enabled
}
