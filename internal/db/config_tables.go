package db

import "time"

const configWorkID = 1

// ConfigTables 是可读配置表的一次完整快照。
// 配置发布以“整份快照替换”的方式落库：子表通过名字引用父表，落库时再映射成自增 ID。
type ConfigTables struct {
	Runtime               *ConfigRuntime
	RuntimeAllowedOrigins []ConfigRuntimeAllowedOrigin
	UserMappings          []ConfigUserMapping

	Providers []ConfigProvider

	MCPs       []ConfigMCP
	MCPArgs    []ConfigMCPArg
	MCPEnvs    []ConfigMCPEnv
	MCPHeaders []ConfigMCPHeader

	Agents             []ConfigAgent
	AgentMCPs          []ConfigAgentMCP
	AgentOverrides     []ConfigAgentMCPOverride
	AgentOverrideArgs  []ConfigAgentMCPOverrideArg
	AgentOverrideEnvs  []ConfigAgentMCPOverrideEnv
	AgentOverrideHeads []ConfigAgentMCPOverrideHeader

	Channels            []ConfigChannel
	ChannelAccounts     []ConfigChannelAccount
	ChannelDigitalTwins []ConfigChannelDigitalTwin
	ThreadBindings      []ConfigThreadBinding
}

// ConfigWork 记录当前配置表对应的发布版本，用于并发发布的乐观锁校验。
type ConfigWork struct {
	ID         uint8     `gorm:"primaryKey"`
	RevisionID uint64    `gorm:"not null"`
	UpdatedAt  time.Time `gorm:"not null"`
}

func (ConfigWork) TableName() string { return "config_work" }

// ConfigRuntime 运行参数（全局单例）。
type ConfigRuntime struct {
	ID          uint8     `gorm:"primaryKey"`
	DockerImage string    `gorm:"size:255"`
	UpdatedAt   time.Time `gorm:"not null"`

	DelegationEnabled bool `gorm:"not null"`

	TwinRunnerEnabled               bool   `gorm:"not null;default:false"`
	TwinRunnerBaseURL               string `gorm:"size:512"`
	TwinRunnerSecretCiphertext      string `gorm:"type:text"`
	TwinRunnerReadyTimeoutSeconds   int    `gorm:"not null;default:10"`
	TwinRunnerRequestTimeoutSeconds int    `gorm:"not null;default:15"`
	TwinRunnerIdleCloseSeconds      int    `gorm:"not null;default:600"`

	WebSocketEnabled                bool   `gorm:"not null"`
	WebSocketPort                   int    `gorm:"not null"`
	WebSocketHost                   string `gorm:"size:255"`
	WebSocketPath                   string `gorm:"size:255"`
	WebSocketReadTimeout            int    `gorm:"not null"`
	WebSocketWriteTimeout           int    `gorm:"not null"`
	WebSocketMaxClients             int    `gorm:"not null"`
	WebSocketSendBuffer             int    `gorm:"not null"`
	WebSocketStreamCoalesce         *bool
	WebSocketStreamCoalesceMs       int    `gorm:"not null"`
	WebSocketStreamCoalesceMaxBytes int    `gorm:"not null"`
	WebSocketHeartbeatInterval      int    `gorm:"not null"`
	WebSocketForwardAllChannels     bool   `gorm:"not null"`
	WebSocketDefaultAgent           string `gorm:"size:128"`
	WebSocketChannel                string `gorm:"size:64"`
	WebSocketFileDir                string `gorm:"size:512"`
	WebSocketMaxUploadSize          int64  `gorm:"not null"`
	WebSocketFileTTL                int    `gorm:"not null"`
	WebSocketAgentFiles             bool   `gorm:"not null"`

	PageRouterEnabled          bool   `gorm:"not null"`
	PageRouterAPIKeyCiphertext string `gorm:"type:text"`
	PageRouterBaseURL          string `gorm:"size:512"`
	PageRouterModel            string `gorm:"size:128"`
	PageRouterDeepAction       *bool
	PageRouterAnnotate         *bool
	PageRouterTimeout          int `gorm:"not null"`
	PageRouterMaxPages         int `gorm:"not null"`
	PageRouterMaxActions       int `gorm:"not null"`

	MCPServerName                   string `gorm:"size:128"`
	MCPServerPort                   int    `gorm:"not null"`
	MCPServerVersion                string `gorm:"size:64"`
	MCPServerBaseURL                string `gorm:"size:512"`
	MCPServerHost                   string `gorm:"size:512"`
	MCPServerIssuer                 string `gorm:"size:512"`
	MCPServerAudience               string `gorm:"size:512"`
	MCPServerJWKSURL                string `gorm:"size:512"`
	MCPServerClientID               string `gorm:"size:255"`
	MCPServerClientSecretCiphertext string `gorm:"type:text"`
}

func (ConfigRuntime) TableName() string { return "config_runtime" }

type ConfigRuntimeAllowedOrigin struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	RuntimeID uint8  `gorm:"index;not null"`
	Position  int    `gorm:"not null"`
	Value     string `gorm:"size:512;not null"`
}

func (ConfigRuntimeAllowedOrigin) TableName() string {
	return "config_runtime_allowed_origins"
}

type ConfigUserMapping struct {
	ID       uint64 `gorm:"primaryKey;autoIncrement"`
	Type     string `gorm:"size:64;not null;uniqueIndex:idx_config_user_mapping,priority:1"`
	Scope    string `gorm:"size:128;not null;uniqueIndex:idx_config_user_mapping,priority:2"`
	Source   string `gorm:"column:source;size:255;not null;uniqueIndex:idx_config_user_mapping,priority:3"`
	Target   string `gorm:"column:target;size:512;not null"`
	Position int    `gorm:"not null"`
}

func (ConfigUserMapping) TableName() string { return "config_user_mappings" }

type ConfigProvider struct {
	ID               uint64    `gorm:"primaryKey;autoIncrement"`
	Name             string    `gorm:"size:128;uniqueIndex;not null"`
	ProviderType     string    `gorm:"size:64"`
	APIBaseURL       string    `gorm:"size:512"`
	DefaultModel     string    `gorm:"size:128"`
	APIKeyCiphertext string    `gorm:"type:text"`
	IsDefault        bool      `gorm:"index;not null"`
	UpdatedAt        time.Time `gorm:"not null"`
}

func (ConfigProvider) TableName() string { return "config_providers" }

type ConfigMCP struct {
	ID             uint64    `gorm:"primaryKey;autoIncrement"`
	Name           string    `gorm:"size:128;uniqueIndex;not null"`
	Enabled        bool      `gorm:"not null"`
	Command        string    `gorm:"type:text"`
	URL            string    `gorm:"size:512"`
	AuthCiphertext string    `gorm:"type:text"`
	Position       int       `gorm:"not null"`
	UpdatedAt      time.Time `gorm:"not null"`
}

func (ConfigMCP) TableName() string { return "config_mcps" }

type ConfigMCPArg struct {
	ID       uint64 `gorm:"primaryKey;autoIncrement"`
	MCPID    uint64 `gorm:"index;not null"`
	MCPName  string `gorm:"-"`
	Position int    `gorm:"not null"`
	Value    string `gorm:"type:text;not null"`
}

func (ConfigMCPArg) TableName() string { return "config_mcp_args" }

type ConfigMCPEnv struct {
	ID              uint64 `gorm:"primaryKey;autoIncrement"`
	MCPID           uint64 `gorm:"index;not null"`
	MCPName         string `gorm:"-"`
	Key             string `gorm:"column:env_key;size:255;not null"`
	ValueCiphertext string `gorm:"type:text"`
}

func (ConfigMCPEnv) TableName() string { return "config_mcp_envs" }

type ConfigMCPHeader struct {
	ID              uint64 `gorm:"primaryKey;autoIncrement"`
	MCPID           uint64 `gorm:"index;not null"`
	MCPName         string `gorm:"-"`
	Key             string `gorm:"column:header_key;size:255;not null"`
	ValueCiphertext string `gorm:"type:text"`
}

func (ConfigMCPHeader) TableName() string { return "config_mcp_headers" }

type ConfigAgent struct {
	ID           uint64    `gorm:"primaryKey;autoIncrement"`
	Name         string    `gorm:"size:128;uniqueIndex;not null"`
	Description  string    `gorm:"type:text"`
	Provider     string    `gorm:"size:128"`
	Model        string    `gorm:"size:128"`
	DockerImage  string    `gorm:"size:255"`
	EnableMemory bool      `gorm:"not null"`
	IsDefault    bool      `gorm:"index;not null"`
	Position     int       `gorm:"not null"`
	UpdatedAt    time.Time `gorm:"not null"`
}

func (ConfigAgent) TableName() string { return "config_agents" }

type ConfigAgentMCP struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	AgentID   uint64 `gorm:"index;not null"`
	AgentName string `gorm:"-"`
	MCPName   string `gorm:"size:128;not null"`
	Position  int    `gorm:"not null"`
}

func (ConfigAgentMCP) TableName() string { return "config_agent_mcps" }

type ConfigAgentMCPOverride struct {
	ID             uint64 `gorm:"primaryKey;autoIncrement"`
	AgentID        uint64 `gorm:"index;not null"`
	AgentName      string `gorm:"-"`
	MCPName        string `gorm:"size:128;not null"`
	Enabled        bool   `gorm:"not null"`
	Command        string `gorm:"type:text"`
	URL            string `gorm:"size:512"`
	AuthCiphertext string `gorm:"type:text"`
	Position       int    `gorm:"not null"`
}

func (ConfigAgentMCPOverride) TableName() string {
	return "config_agent_mcp_overrides"
}

type ConfigAgentMCPOverrideArg struct {
	ID         uint64 `gorm:"primaryKey;autoIncrement"`
	OverrideID uint64 `gorm:"index;not null"`
	AgentName  string `gorm:"-"`
	MCPName    string `gorm:"-"`
	Position   int    `gorm:"not null"`
	Value      string `gorm:"type:text;not null"`
}

func (ConfigAgentMCPOverrideArg) TableName() string {
	return "config_agent_mcp_override_args"
}

type ConfigAgentMCPOverrideEnv struct {
	ID              uint64 `gorm:"primaryKey;autoIncrement"`
	OverrideID      uint64 `gorm:"index;not null"`
	AgentName       string `gorm:"-"`
	MCPName         string `gorm:"-"`
	Key             string `gorm:"column:env_key;size:255;not null"`
	ValueCiphertext string `gorm:"type:text"`
}

func (ConfigAgentMCPOverrideEnv) TableName() string {
	return "config_agent_mcp_override_envs"
}

type ConfigAgentMCPOverrideHeader struct {
	ID              uint64 `gorm:"primaryKey;autoIncrement"`
	OverrideID      uint64 `gorm:"index;not null"`
	AgentName       string `gorm:"-"`
	MCPName         string `gorm:"-"`
	Key             string `gorm:"column:header_key;size:255;not null"`
	ValueCiphertext string `gorm:"type:text"`
}

func (ConfigAgentMCPOverrideHeader) TableName() string {
	return "config_agent_mcp_override_headers"
}

type ConfigChannel struct {
	ID                          uint64 `gorm:"primaryKey;autoIncrement"`
	Channel                     string `gorm:"size:32;uniqueIndex;not null"`
	Enabled                     bool   `gorm:"not null"`
	TokenCiphertext             string `gorm:"type:text"`
	BridgeURLCiphertext         string `gorm:"type:text"`
	AppID                       string `gorm:"size:255"`
	AppSecretCiphertext         string `gorm:"type:text"`
	EncryptKeyCiphertext        string `gorm:"type:text"`
	VerificationTokenCiphertext string `gorm:"type:text"`
	WebhookPort                 int    `gorm:"not null"`
	DefaultAgent                string `gorm:"size:128"`
	AllowedIDs                  string `gorm:"type:text"`
}

func (ConfigChannel) TableName() string { return "config_channels" }

type ConfigChannelAccount struct {
	ID                          uint64 `gorm:"primaryKey;autoIncrement"`
	Channel                     string `gorm:"size:32;uniqueIndex:idx_channel_account;not null"`
	AccountID                   string `gorm:"size:128;uniqueIndex:idx_channel_account;not null"`
	Name                        string `gorm:"size:255"`
	Enabled                     bool   `gorm:"not null"`
	TokenCiphertext             string `gorm:"type:text"`
	BridgeURLCiphertext         string `gorm:"type:text"`
	AppID                       string `gorm:"size:255"`
	AppSecretCiphertext         string `gorm:"type:text"`
	EncryptKeyCiphertext        string `gorm:"type:text"`
	VerificationTokenCiphertext string `gorm:"type:text"`
	WebhookPort                 int    `gorm:"not null"`
	DefaultAgent                string `gorm:"size:128"`
	BotID                       string `gorm:"size:255"`
	SecretCiphertext            string `gorm:"type:text"`
	WSURL                       string `gorm:"size:512"`
	HeartbeatInterval           int    `gorm:"not null"`
	ReconnectInterval           int    `gorm:"not null"`
	MaxReconnect                int    `gorm:"not null"`
	RequestTimeout              int    `gorm:"not null"`
	AllowedIDs                  string `gorm:"type:text"`
	Position                    int    `gorm:"not null"`
}

func (ConfigChannelAccount) TableName() string { return "config_channel_accounts" }

type ConfigChannelDigitalTwin struct {
	ID              uint64 `gorm:"primaryKey;autoIncrement"`
	Channel         string `gorm:"size:32;uniqueIndex:idx_channel_digital_twin;not null"`
	AccountID       string `gorm:"size:128;uniqueIndex:idx_channel_digital_twin;not null"`
	Enabled         bool   `gorm:"not null"`
	Mode            string `gorm:"size:16;not null;default:read"`
	OfflineFallback string `gorm:"size:16;not null;default:agent"`
	PrivateChatOnly *bool
	AllowedSenders  string `gorm:"type:text"`
	FixedUser       string `gorm:"size:255"`
}

func (ConfigChannelDigitalTwin) TableName() string { return "config_channel_digital_twins" }

type ConfigThreadBinding struct {
	ID            uint64 `gorm:"primaryKey;autoIncrement"`
	SessionKey    string `gorm:"size:255;index;not null"`
	TargetChannel string `gorm:"size:128;not null"`
	TargetAgent   string `gorm:"size:128"`
	Priority      int    `gorm:"not null"`
	Position      int    `gorm:"not null"`
}

func (ConfigThreadBinding) TableName() string { return "config_thread_bindings" }
