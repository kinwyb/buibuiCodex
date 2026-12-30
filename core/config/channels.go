package config

// ChannelsConfig 通道配置
type ChannelsConfig struct {
	Telegram       *TelegramChannelConfig `json:"telegram"`
	WhatsApp       *WhatsAppChannelConfig `json:"whatsapp"`
	Feishu         *FeishuChannelConfig   `json:"feishu"`
	CLI            *CLIChannelConfig      `json:"cli"`
	WxCom          *WxComChannelConfig    `json:"wxcom"`
	ThreadBindings []ThreadBindingConfig  `json:"thread_bindings"`
}

// WxComChannelConfig 企业微信通道配置
type WxComChannelConfig struct {
	Enabled  bool                          `json:"enabled"`
	Accounts map[string]WxComAccountConfig `json:"accounts"` // 所有账号从这里配置
}

// WxComAccountConfig 企业微信账号配置
type WxComAccountConfig struct {
	Enabled           bool     `json:"enabled"`
	BotID             string   `json:"bot_id"`
	Secret            string   `json:"secret"`
	WSURL             string   `json:"ws_url,omitempty"`             // 可选，自定义 WebSocket 地址
	HeartbeatInterval int      `json:"heartbeat_interval,omitempty"` // 可选，心跳间隔(ms)
	ReconnectInterval int      `json:"reconnect_interval,omitempty"` // 可选，重连延迟(ms)
	MaxReconnect      int      `json:"max_reconnect,omitempty"`      // 可选，最大重连次数
	RequestTimeout    int      `json:"request_timeout,omitempty"`    // 可选，请求超时(ms)
	AllowedIDs        []string `json:"allowed_ids"`
	DefaultAgent      string   `json:"default_agent"` // 可选，默认处理的 agent 名称
	// DigitalTwin 企业微信分身分流配置。默认关闭。
	DigitalTwin *DigitalTwinConfig `json:"digital_twin,omitempty"`
}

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
	return boolOr(c.PrivateChatOnly, true)
}

// DigitalTwinEnabled 当前企业微信账号是否启用数字分身分流。
func (c *WxComAccountConfig) DigitalTwinEnabled() bool {
	return c != nil && c.DigitalTwin != nil && c.DigitalTwin.Enabled
}

// AccountConfig 通道账号配置（支持多账号）
type AccountConfig struct {
	Enabled    bool     `json:"enabled"`
	Name       string   `json:"name"` // 账号显示名称
	AllowedIDs []string `json:"allowed_ids"`
	// Telegram 专用
	Token string `json:"token"`
	// WhatsApp 专用
	BridgeURL string `json:"bridge_url"`
	// Feishu 专用
	AppID             string `json:"app_id"`
	AppSecret         string `json:"app_secret"`
	EncryptKey        string `json:"encrypt_key"`
	VerificationToken string `json:"verification_token"`
	WebhookPort       int    `json:"webhook_port"`
	// 默认处理的 agent 名称
	DefaultAgent string `json:"default_agent"`
}

// TelegramChannelConfig Telegram 通道配置
type TelegramChannelConfig struct {
	Enabled    bool                     `json:"enabled"`
	Token      string                   `json:"token"`
	AllowedIDs []string                 `json:"allowed_ids"`
	Accounts   map[string]AccountConfig `json:"accounts"` // 多账号配置
}

// WhatsAppChannelConfig WhatsApp 通道配置
type WhatsAppChannelConfig struct {
	Enabled    bool                     `json:"enabled"`
	BridgeURL  string                   `json:"bridge_url"`
	AllowedIDs []string                 `json:"allowed_ids"`
	Accounts   map[string]AccountConfig `json:"accounts"` // 多账号配置
}

// FeishuChannelConfig 飞书通道配置
type FeishuChannelConfig struct {
	Enabled           bool                     `json:"enabled"`
	AppID             string                   `json:"app_id"`
	AppSecret         string                   `json:"app_secret"`
	EncryptKey        string                   `json:"encrypt_key"`
	VerificationToken string                   `json:"verification_token"`
	WebhookPort       int                      `json:"webhook_port"`
	AllowedIDs        []string                 `json:"allowed_ids"`
	Accounts          map[string]AccountConfig `json:"accounts"` // 多账号配置
}

// CLIChannelConfig CLI 通道配置
type CLIChannelConfig struct {
	Enabled      bool     `json:"enabled"`
	AllowedIDs   []string `json:"allowed_ids"`   // CLI 通常不需要限制
	DefaultAgent string   `json:"default_agent"` // 可选，默认处理的 agent 名称
}

// ThreadBindingConfig 会话绑定配置
type ThreadBindingConfig struct {
	SessionKey    string `json:"session_key"`    // Channel:ChatID (如 "tui:chat123")
	TargetChannel string `json:"target_channel"` // 目标通道名称 (如 "telegram")
	TargetAgent   string `json:"target_agent"`   // 可选：指定 agent
	Priority      int    `json:"priority"`       // 优先级
}
