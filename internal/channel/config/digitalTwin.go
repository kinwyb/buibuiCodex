package config

import "gitee.com/kinwyb/conv"

const (
	DigitalTwinModeRead   = "read"
	DigitalTwinModeAction = "action"

	// DigitalTwinOfflineFallbackAgent 数字分身不可用时降级为普通助手处理。
	DigitalTwinOfflineFallbackAgent = "agent"
	// DigitalTwinOfflineFallbackFail 数字分身不可用时直接失败并提示。
	DigitalTwinOfflineFallbackFail = "fail"
)

// DigitalTwinConfig 是各渠道账号共用的数字分身分流配置。
type DigitalTwinConfig struct {
	Enabled         bool              `json:"enabled"`
	Mode            string            `json:"mode,omitempty"`
	PrivateChatOnly *bool             `json:"private_chat_only,omitempty"`
	AllowedSenders  []string          `json:"allowed_senders,omitempty"`
	UserMap         map[string]string `json:"user_map,omitempty"`
	// FixedUser 固定映射目标：非空时该账号所有发送者都映射到这个 Web 用户（数字员工），优先于 UserMap。
	FixedUser string `json:"fixed_user,omitempty"`
	// OfflineFallback 数字分身不可用时的处理方式：agent（默认，降级普通助手）或 fail（直接失败）。
	OfflineFallback string `json:"offline_fallback,omitempty"`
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

// OfflineFallbackOrDefault 返回数字分身不可用时的处理方式，未配置时默认降级为普通助手。
func (c *DigitalTwinConfig) OfflineFallbackOrDefault() string {
	if c == nil || c.OfflineFallback == "" {
		return DigitalTwinOfflineFallbackAgent
	}
	return c.OfflineFallback
}

// ValidOfflineFallback 判断数字分身离线降级方式是否合法。
func (c *DigitalTwinConfig) ValidOfflineFallback() bool {
	switch c.OfflineFallbackOrDefault() {
	case DigitalTwinOfflineFallbackAgent, DigitalTwinOfflineFallbackFail:
		return true
	default:
		return false
	}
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
