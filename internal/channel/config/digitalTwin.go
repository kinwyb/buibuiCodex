package config

import "gitee.com/kinwyb/conv"

const (
	DigitalTwinModeRead   = "read"
	DigitalTwinModeAction = "action"
)

// DigitalTwinConfig 是各渠道账号共用的数字分身分流配置。
type DigitalTwinConfig struct {
	Enabled         bool              `json:"enabled"`
	Mode            string            `json:"mode,omitempty"`
	PrivateChatOnly *bool             `json:"private_chat_only,omitempty"`
	AllowedSenders  []string          `json:"allowed_senders,omitempty"`
	UserMap         map[string]string `json:"user_map,omitempty"`
}

// ModeOrDefault 返回配置的分身模式，未配置时默认只读。
func (c *DigitalTwinConfig) ModeOrDefault() string {
	if c == nil || c.Mode == "" {
		return DigitalTwinModeRead
	}
	return c.Mode
}

// ValidMode 判断配置的分身模式是否合法。
func (c *DigitalTwinConfig) ValidMode() bool {
	mode := c.ModeOrDefault()
	return mode == DigitalTwinModeRead || mode == DigitalTwinModeAction
}

// PrivateChatOnlyEnabled 是否只允许私聊触发分身，默认 true。
func (c *DigitalTwinConfig) PrivateChatOnlyEnabled() bool {
	if c == nil {
		return true
	}
	return conv.ToBoolDefault(c.PrivateChatOnly, true)
}

// DigitalTwinEnabled 当前企业微信账号是否启用数字分身分流。
func (c *WxComAccountConfig) DigitalTwinEnabled() bool {
	return c != nil && c.DigitalTwin != nil && c.DigitalTwin.Enabled
}
