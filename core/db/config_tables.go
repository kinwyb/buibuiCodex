package db

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const configWorkID = 1

// ConfigTables 是可读配置表的一次完整快照。
type ConfigTables struct {
	Runtime                 *ConfigRuntime
	WebSocket               *ConfigWebSocket
	WebSocketAllowedOrigins []ConfigWebSocketAllowedOrigin
	PageRouter              *ConfigPageRouter
	Delegation              *ConfigDelegation
	DelegationChannels      []ConfigDelegationChannel
	MCPServer               *ConfigMCPServer
	MCPServerUserMap        []ConfigMCPServerUserMap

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

	Telegram *ConfigTelegramChannel
	WhatsApp *ConfigWhatsAppChannel
	Feishu   *ConfigFeishuChannel
	CLI      *ConfigCLIChannel
	WxCom    *ConfigWxComChannel

	ChannelAccounts     []ConfigChannelAccount
	ChannelAllowedIDs   []ConfigChannelAllowedID
	WxComAccounts       []ConfigWxComAccount
	WxComAllowedIDs     []ConfigWxComAllowedID
	WxComDigitalTwins   []ConfigWxComDigitalTwin
	WxComDigitalSenders []ConfigWxComDigitalTwinAllowedSender
	WxComDigitalUserMap []ConfigWxComDigitalTwinUserMap
	ThreadBindings      []ConfigThreadBinding
}

type ConfigWork struct {
	ID         uint8     `gorm:"primaryKey"`
	RevisionID uint64    `gorm:"not null"`
	UpdatedAt  time.Time `gorm:"not null"`
}

func (ConfigWork) TableName() string { return "config_work" }

type ConfigRuntime struct {
	ID          uint8     `gorm:"primaryKey"`
	DockerImage string    `gorm:"size:255"`
	UpdatedAt   time.Time `gorm:"not null"`
}

func (ConfigRuntime) TableName() string { return "config_runtime" }

type ConfigWebSocket struct {
	ID                     uint8  `gorm:"primaryKey"`
	Enabled                bool   `gorm:"not null"`
	Port                   int    `gorm:"not null"`
	Host                   string `gorm:"size:255"`
	Path                   string `gorm:"size:255"`
	ReadTimeout            int    `gorm:"not null"`
	WriteTimeout           int    `gorm:"not null"`
	MaxClients             int    `gorm:"not null"`
	SendBuffer             int    `gorm:"not null"`
	StreamCoalesce         *bool
	StreamCoalesceMs       int       `gorm:"not null"`
	StreamCoalesceMaxBytes int       `gorm:"not null"`
	HeartbeatInterval      int       `gorm:"not null"`
	ForwardAllChannels     bool      `gorm:"not null"`
	DefaultAgent           string    `gorm:"size:128"`
	Channel                string    `gorm:"size:64"`
	FileDir                string    `gorm:"size:512"`
	MaxUploadSize          int64     `gorm:"not null"`
	FileTTL                int       `gorm:"not null"`
	AgentFiles             bool      `gorm:"not null"`
	UpdatedAt              time.Time `gorm:"not null"`
}

func (ConfigWebSocket) TableName() string { return "config_websocket" }

type ConfigWebSocketAllowedOrigin struct {
	ID          uint64 `gorm:"primaryKey;autoIncrement"`
	WebSocketID uint8  `gorm:"index;not null"`
	Position    int    `gorm:"not null"`
	Value       string `gorm:"size:512;not null"`
}

func (ConfigWebSocketAllowedOrigin) TableName() string {
	return "config_websocket_allowed_origins"
}

type ConfigPageRouter struct {
	ID               uint64 `gorm:"primaryKey;autoIncrement"`
	WebSocketID      uint8  `gorm:"uniqueIndex;not null"`
	Enabled          bool   `gorm:"not null"`
	APIKeyCiphertext string `gorm:"type:text"`
	BaseURL          string `gorm:"size:512"`
	Model            string `gorm:"size:128"`
	DeepAction       *bool
	Annotate         *bool
	Timeout          int `gorm:"not null"`
	MaxPages         int `gorm:"not null"`
	MaxActions       int `gorm:"not null"`
}

func (ConfigPageRouter) TableName() string { return "config_page_router" }

type ConfigDelegation struct {
	ID        uint8     `gorm:"primaryKey"`
	Enabled   bool      `gorm:"not null"`
	UpdatedAt time.Time `gorm:"not null"`
}

func (ConfigDelegation) TableName() string { return "config_delegation" }

type ConfigDelegationChannel struct {
	ID           uint64 `gorm:"primaryKey;autoIncrement"`
	DelegationID uint8  `gorm:"index;not null"`
	Position     int    `gorm:"not null"`
	Value        string `gorm:"size:128;not null"`
}

func (ConfigDelegationChannel) TableName() string { return "config_delegation_channels" }

type ConfigMCPServer struct {
	ID                     uint8  `gorm:"primaryKey"`
	Name                   string `gorm:"size:128"`
	Port                   int    `gorm:"not null"`
	Version                string `gorm:"size:64"`
	BaseURL                string `gorm:"size:512"`
	Host                   string `gorm:"size:512"`
	Issuer                 string `gorm:"size:512"`
	Audience               string `gorm:"size:512"`
	JWKSURL                string `gorm:"size:512"`
	ClientID               string `gorm:"size:255"`
	ClientSecretCiphertext string `gorm:"type:text"`
}

func (ConfigMCPServer) TableName() string { return "config_mcp_server" }

type ConfigMCPServerUserMap struct {
	ID          uint64 `gorm:"primaryKey;autoIncrement"`
	MCPServerID uint8  `gorm:"index;not null"`
	Key         string `gorm:"column:map_key;size:255;not null"`
	Value       string `gorm:"column:map_value;size:512;not null"`
}

func (ConfigMCPServerUserMap) TableName() string { return "config_mcp_server_user_map" }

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

type ConfigTelegramChannel struct {
	ID              uint64 `gorm:"primaryKey;autoIncrement"`
	Enabled         bool   `gorm:"not null"`
	TokenCiphertext string `gorm:"type:text"`
}

func (ConfigTelegramChannel) TableName() string { return "config_channel_telegram" }

type ConfigWhatsAppChannel struct {
	ID                  uint64 `gorm:"primaryKey;autoIncrement"`
	Enabled             bool   `gorm:"not null"`
	BridgeURLCiphertext string `gorm:"type:text"`
}

func (ConfigWhatsAppChannel) TableName() string { return "config_channel_whatsapp" }

type ConfigFeishuChannel struct {
	ID                          uint64 `gorm:"primaryKey;autoIncrement"`
	Enabled                     bool   `gorm:"not null"`
	AppID                       string `gorm:"size:255"`
	AppSecretCiphertext         string `gorm:"type:text"`
	EncryptKeyCiphertext        string `gorm:"type:text"`
	VerificationTokenCiphertext string `gorm:"type:text"`
	WebhookPort                 int    `gorm:"not null"`
}

func (ConfigFeishuChannel) TableName() string { return "config_channel_feishu" }

type ConfigCLIChannel struct {
	ID           uint64 `gorm:"primaryKey;autoIncrement"`
	Enabled      bool   `gorm:"not null"`
	DefaultAgent string `gorm:"size:128"`
}

func (ConfigCLIChannel) TableName() string { return "config_channel_cli" }

type ConfigWxComChannel struct {
	ID      uint64 `gorm:"primaryKey;autoIncrement"`
	Enabled bool   `gorm:"not null"`
}

func (ConfigWxComChannel) TableName() string { return "config_channel_wxcom" }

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
	Position                    int    `gorm:"not null"`
}

func (ConfigChannelAccount) TableName() string { return "config_channel_accounts" }

type ConfigChannelAllowedID struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	Channel   string `gorm:"size:32;index;not null"`
	AccountID string `gorm:"size:128;index"`
	Position  int    `gorm:"not null"`
	Value     string `gorm:"size:255;not null"`
}

func (ConfigChannelAllowedID) TableName() string { return "config_channel_allowed_ids" }

type ConfigWxComAccount struct {
	ID                uint64 `gorm:"primaryKey;autoIncrement"`
	AccountID         string `gorm:"size:128;uniqueIndex;not null"`
	Enabled           bool   `gorm:"not null"`
	BotID             string `gorm:"size:255"`
	SecretCiphertext  string `gorm:"type:text"`
	WSURL             string `gorm:"size:512"`
	HeartbeatInterval int    `gorm:"not null"`
	ReconnectInterval int    `gorm:"not null"`
	MaxReconnect      int    `gorm:"not null"`
	RequestTimeout    int    `gorm:"not null"`
	DefaultAgent      string `gorm:"size:128"`
	Position          int    `gorm:"not null"`
}

func (ConfigWxComAccount) TableName() string { return "config_wxcom_accounts" }

type ConfigWxComAllowedID struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	AccountID string `gorm:"size:128;index;not null"`
	Position  int    `gorm:"not null"`
	Value     string `gorm:"size:255;not null"`
}

func (ConfigWxComAllowedID) TableName() string { return "config_wxcom_allowed_ids" }

type ConfigWxComDigitalTwin struct {
	ID              uint64 `gorm:"primaryKey;autoIncrement"`
	AccountID       string `gorm:"size:128;uniqueIndex;not null"`
	Enabled         bool   `gorm:"not null"`
	PrivateChatOnly *bool
}

func (ConfigWxComDigitalTwin) TableName() string { return "config_wxcom_digital_twin" }

type ConfigWxComDigitalTwinAllowedSender struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	AccountID string `gorm:"size:128;index;not null"`
	Position  int    `gorm:"not null"`
	Value     string `gorm:"size:255;not null"`
}

func (ConfigWxComDigitalTwinAllowedSender) TableName() string {
	return "config_wxcom_digital_twin_senders"
}

type ConfigWxComDigitalTwinUserMap struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	AccountID string `gorm:"size:128;index;not null"`
	Key       string `gorm:"column:map_key;size:255;not null"`
	Value     string `gorm:"column:map_value;size:255;not null"`
}

func (ConfigWxComDigitalTwinUserMap) TableName() string {
	return "config_wxcom_digital_twin_user_map"
}

type ConfigThreadBinding struct {
	ID            uint64 `gorm:"primaryKey;autoIncrement"`
	SessionKey    string `gorm:"size:255;index;not null"`
	TargetChannel string `gorm:"size:128;not null"`
	TargetAgent   string `gorm:"size:128"`
	Priority      int    `gorm:"not null"`
	Position      int    `gorm:"not null"`
}

func (ConfigThreadBinding) TableName() string { return "config_thread_bindings" }

// IConfigTables 提供字段级配置表和发布事务。
type IConfigTables interface {
	LoadConfigTables(ctx context.Context) (*ConfigTables, error)
	WorkRevision(ctx context.Context) (uint64, error)
	CreateRevisionWithTables(
		ctx context.Context,
		revision *ConfigRevision,
		action, actor, note string,
		tables *ConfigTables,
		expectedWorkRevision uint64,
	) error
	ReplaceConfigTables(ctx context.Context, tables *ConfigTables, workRevision uint64) error
	ActivateIfActiveWithTables(
		ctx context.Context,
		revisionID, expectedRevision uint64,
		actor, note string,
		tables *ConfigTables,
	) (previousRevisionID uint64, err error)
}

func (s *configStorage) LoadConfigTables(ctx context.Context) (*ConfigTables, error) {
	tables := &ConfigTables{}
	db := s.db.WithContext(ctx)
	var runtime ConfigRuntime
	if err := db.First(&runtime, configWorkID).Error; err == nil {
		tables.Runtime = &runtime
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var websocket ConfigWebSocket
	if err := db.First(&websocket, configWorkID).Error; err == nil {
		tables.WebSocket = &websocket
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var router ConfigPageRouter
	if err := db.First(&router).Error; err == nil {
		tables.PageRouter = &router
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var delegation ConfigDelegation
	if err := db.First(&delegation, configWorkID).Error; err == nil {
		tables.Delegation = &delegation
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var mcpServer ConfigMCPServer
	if err := db.First(&mcpServer, configWorkID).Error; err == nil {
		tables.MCPServer = &mcpServer
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var telegram ConfigTelegramChannel
	if err := db.First(&telegram).Error; err == nil {
		tables.Telegram = &telegram
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var whatsapp ConfigWhatsAppChannel
	if err := db.First(&whatsapp).Error; err == nil {
		tables.WhatsApp = &whatsapp
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var feishu ConfigFeishuChannel
	if err := db.First(&feishu).Error; err == nil {
		tables.Feishu = &feishu
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var cli ConfigCLIChannel
	if err := db.First(&cli).Error; err == nil {
		tables.CLI = &cli
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var wxcom ConfigWxComChannel
	if err := db.First(&wxcom).Error; err == nil {
		tables.WxCom = &wxcom
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	for _, query := range []struct {
		dest any
		run  func() *gorm.DB
	}{
		{&tables.Providers, func() *gorm.DB { return db.Order("id ASC") }},
		{&tables.MCPs, func() *gorm.DB { return db.Order("position ASC, id ASC") }},
		{&tables.MCPArgs, func() *gorm.DB { return db.Order("mcp_id ASC, position ASC") }},
		{&tables.MCPEnvs, func() *gorm.DB { return db.Order("mcp_id ASC, env_key ASC") }},
		{&tables.MCPHeaders, func() *gorm.DB { return db.Order("mcp_id ASC, header_key ASC") }},
		{&tables.Agents, func() *gorm.DB { return db.Order("position ASC, id ASC") }},
		{&tables.AgentMCPs, func() *gorm.DB { return db.Order("agent_id ASC, position ASC") }},
		{&tables.AgentOverrides, func() *gorm.DB { return db.Order("agent_id ASC, position ASC") }},
		{&tables.AgentOverrideArgs, func() *gorm.DB { return db.Order("override_id ASC, position ASC") }},
		{&tables.AgentOverrideEnvs, func() *gorm.DB { return db.Order("override_id ASC, env_key ASC") }},
		{&tables.AgentOverrideHeads, func() *gorm.DB { return db.Order("override_id ASC, header_key ASC") }},
		{&tables.ChannelAccounts, func() *gorm.DB { return db.Order("channel ASC, position ASC") }},
		{&tables.ChannelAllowedIDs, func() *gorm.DB { return db.Order("channel ASC, account_id ASC, position ASC") }},
		{&tables.WxComAccounts, func() *gorm.DB { return db.Order("position ASC, id ASC") }},
		{&tables.WxComAllowedIDs, func() *gorm.DB { return db.Order("account_id ASC, position ASC") }},
		{&tables.WxComDigitalTwins, func() *gorm.DB { return db.Order("account_id ASC") }},
		{&tables.WxComDigitalSenders, func() *gorm.DB { return db.Order("account_id ASC, position ASC") }},
		{&tables.WxComDigitalUserMap, func() *gorm.DB { return db.Order("account_id ASC, map_key ASC") }},
		{&tables.ThreadBindings, func() *gorm.DB { return db.Order("position ASC, id ASC") }},
		{&tables.WebSocketAllowedOrigins, func() *gorm.DB { return db.Order("position ASC") }},
		{&tables.DelegationChannels, func() *gorm.DB { return db.Order("position ASC") }},
		{&tables.MCPServerUserMap, func() *gorm.DB { return db.Order("map_key ASC") }},
	} {
		if err := query.run().Find(query.dest).Error; err != nil {
			return nil, err
		}
	}
	return tables, nil
}

func (s *configStorage) WorkRevision(ctx context.Context) (uint64, error) {
	var work ConfigWork
	err := s.db.WithContext(ctx).First(&work, configWorkID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return work.RevisionID, nil
}

func (s *configStorage) CreateRevisionWithTables(
	ctx context.Context,
	revision *ConfigRevision,
	action, actor, note string,
	tables *ConfigTables,
	expectedWorkRevision uint64,
) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		currentWork, err := workRevisionTx(tx)
		if err != nil {
			return err
		}
		if expectedWorkRevision != 0 && currentWork != expectedWorkRevision {
			return ErrConfigVersionConflict
		}
		if revision.CreatedAt.IsZero() {
			revision.CreatedAt = time.Now().UTC()
		}
		if err := tx.Create(revision).Error; err != nil {
			return err
		}
		if err := replaceConfigTablesTx(tx, tables); err != nil {
			return err
		}
		if err := upsertWorkRevisionTx(tx, revision.ID); err != nil {
			return err
		}
		return tx.Create(&ConfigAudit{
			Action:     action,
			RevisionID: revision.ID,
			Actor:      actor,
			Note:       note,
			CreatedAt:  revision.CreatedAt,
		}).Error
	})
}

func (s *configStorage) ReplaceConfigTables(
	ctx context.Context,
	tables *ConfigTables,
	workRevision uint64,
) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := replaceConfigTablesTx(tx, tables); err != nil {
			return err
		}
		return upsertWorkRevisionTx(tx, workRevision)
	})
}

func (s *configStorage) ActivateIfActiveWithTables(
	ctx context.Context,
	revisionID, expectedRevision uint64,
	actor, note string,
	tables *ConfigTables,
) (uint64, error) {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&ConfigRevision{}, revisionID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrConfigRevisionNotFound
			}
			return err
		}
		now := time.Now().UTC()
		if expectedRevision == 0 {
			var count int64
			if err := tx.Model(&ConfigActive{}).Where("id = ?", configActiveID).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return ErrConfigVersionConflict
			}
			if err := tx.Create(&ConfigActive{
				ID:          configActiveID,
				RevisionID:  revisionID,
				ActivatedBy: actor,
				ActivatedAt: now,
			}).Error; err != nil {
				return ErrConfigVersionConflict
			}
		} else {
			if expectedRevision == revisionID {
				var count int64
				if err := tx.Model(&ConfigActive{}).
					Where("id = ? AND revision_id = ?", configActiveID, revisionID).
					Count(&count).Error; err != nil {
					return err
				}
				if count != 1 {
					return ErrConfigVersionConflict
				}
			} else {
				result := tx.Model(&ConfigActive{}).
					Where("id = ? AND revision_id = ?", configActiveID, expectedRevision).
					Updates(map[string]any{
						"revision_id":  revisionID,
						"activated_by": actor,
						"activated_at": now,
					})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return ErrConfigVersionConflict
				}
			}
		}
		if err := replaceConfigTablesTx(tx, tables); err != nil {
			return err
		}
		if err := upsertWorkRevisionTx(tx, revisionID); err != nil {
			return err
		}
		return tx.Create(&ConfigAudit{
			Action:             ConfigActionActivate,
			RevisionID:         revisionID,
			PreviousRevisionID: nullableRevisionID(expectedRevision),
			Actor:              actor,
			Note:               note,
			CreatedAt:          now,
		}).Error
	})
	if err != nil {
		return 0, err
	}
	return expectedRevision, nil
}

func workRevisionTx(tx *gorm.DB) (uint64, error) {
	var work ConfigWork
	query := tx
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := query.First(&work, configWorkID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return work.RevisionID, nil
}

func upsertWorkRevisionTx(tx *gorm.DB, revisionID uint64) error {
	return tx.Save(&ConfigWork{
		ID:         configWorkID,
		RevisionID: revisionID,
		UpdatedAt:  time.Now().UTC(),
	}).Error
}

func replaceConfigTablesTx(tx *gorm.DB, tables *ConfigTables) error {
	if tables == nil {
		return errors.New("config tables are required")
	}
	for _, model := range []any{
		&ConfigAgentMCPOverrideArg{},
		&ConfigAgentMCPOverrideEnv{},
		&ConfigAgentMCPOverrideHeader{},
		&ConfigAgentMCPOverride{},
		&ConfigAgentMCP{},
		&ConfigAgent{},
		&ConfigMCPArg{},
		&ConfigMCPEnv{},
		&ConfigMCPHeader{},
		&ConfigMCP{},
		&ConfigProvider{},
		&ConfigChannelAllowedID{},
		&ConfigChannelAccount{},
		&ConfigWxComAllowedID{},
		&ConfigWxComDigitalTwinAllowedSender{},
		&ConfigWxComDigitalTwinUserMap{},
		&ConfigWxComDigitalTwin{},
		&ConfigWxComAccount{},
		&ConfigThreadBinding{},
		&ConfigTelegramChannel{},
		&ConfigWhatsAppChannel{},
		&ConfigFeishuChannel{},
		&ConfigCLIChannel{},
		&ConfigWxComChannel{},
		&ConfigWebSocketAllowedOrigin{},
		&ConfigPageRouter{},
		&ConfigWebSocket{},
		&ConfigDelegationChannel{},
		&ConfigDelegation{},
		&ConfigMCPServerUserMap{},
		&ConfigMCPServer{},
		&ConfigRuntime{},
	} {
		if err := tx.Where("1 = 1").Delete(model).Error; err != nil {
			return err
		}
	}

	now := time.Now().UTC()
	if tables.Runtime != nil {
		tables.Runtime.ID = configWorkID
		tables.Runtime.UpdatedAt = now
		if err := tx.Create(tables.Runtime).Error; err != nil {
			return err
		}
	}
	if tables.WebSocket != nil {
		tables.WebSocket.ID = configWorkID
		tables.WebSocket.UpdatedAt = now
		if err := tx.Create(tables.WebSocket).Error; err != nil {
			return err
		}
		for i := range tables.WebSocketAllowedOrigins {
			tables.WebSocketAllowedOrigins[i].WebSocketID = configWorkID
			if err := tx.Create(&tables.WebSocketAllowedOrigins[i]).Error; err != nil {
				return err
			}
		}
		if tables.PageRouter != nil {
			tables.PageRouter.WebSocketID = configWorkID
			if err := tx.Create(tables.PageRouter).Error; err != nil {
				return err
			}
		}
	}
	if tables.Delegation != nil {
		tables.Delegation.ID = configWorkID
		tables.Delegation.UpdatedAt = now
		if err := tx.Create(tables.Delegation).Error; err != nil {
			return err
		}
		for i := range tables.DelegationChannels {
			tables.DelegationChannels[i].DelegationID = configWorkID
			if err := tx.Create(&tables.DelegationChannels[i]).Error; err != nil {
				return err
			}
		}
	}
	if tables.MCPServer != nil {
		tables.MCPServer.ID = configWorkID
		if err := tx.Create(tables.MCPServer).Error; err != nil {
			return err
		}
		for i := range tables.MCPServerUserMap {
			tables.MCPServerUserMap[i].MCPServerID = configWorkID
			if err := tx.Create(&tables.MCPServerUserMap[i]).Error; err != nil {
				return err
			}
		}
	}
	if err := createRows(tx, tables.Providers); err != nil {
		return err
	}

	mcpIDs := make(map[string]uint64, len(tables.MCPs))
	for i := range tables.MCPs {
		tables.MCPs[i].UpdatedAt = now
		if err := tx.Create(&tables.MCPs[i]).Error; err != nil {
			return err
		}
		mcpIDs[tables.MCPs[i].Name] = tables.MCPs[i].ID
	}
	for i := range tables.MCPArgs {
		if id := mcpIDs[tables.MCPArgs[i].MCPName]; id != 0 {
			tables.MCPArgs[i].MCPID = id
			if err := tx.Create(&tables.MCPArgs[i]).Error; err != nil {
				return err
			}
		}
	}
	for i := range tables.MCPEnvs {
		if id := mcpIDs[tables.MCPEnvs[i].MCPName]; id != 0 {
			tables.MCPEnvs[i].MCPID = id
			if err := tx.Create(&tables.MCPEnvs[i]).Error; err != nil {
				return err
			}
		}
	}
	for i := range tables.MCPHeaders {
		if id := mcpIDs[tables.MCPHeaders[i].MCPName]; id != 0 {
			tables.MCPHeaders[i].MCPID = id
			if err := tx.Create(&tables.MCPHeaders[i]).Error; err != nil {
				return err
			}
		}
	}

	agentIDs := make(map[string]uint64, len(tables.Agents))
	for i := range tables.Agents {
		tables.Agents[i].UpdatedAt = now
		if err := tx.Create(&tables.Agents[i]).Error; err != nil {
			return err
		}
		agentIDs[tables.Agents[i].Name] = tables.Agents[i].ID
	}
	for i := range tables.AgentMCPs {
		if id := agentIDs[tables.AgentMCPs[i].AgentName]; id != 0 {
			tables.AgentMCPs[i].AgentID = id
			if err := tx.Create(&tables.AgentMCPs[i]).Error; err != nil {
				return err
			}
		}
	}
	overrideIDs := make(map[string]uint64, len(tables.AgentOverrides))
	for i := range tables.AgentOverrides {
		if id := agentIDs[tables.AgentOverrides[i].AgentName]; id != 0 {
			tables.AgentOverrides[i].AgentID = id
			if err := tx.Create(&tables.AgentOverrides[i]).Error; err != nil {
				return err
			}
			overrideIDs[tables.AgentOverrides[i].AgentName+"\x00"+tables.AgentOverrides[i].MCPName] =
				tables.AgentOverrides[i].ID
		}
	}
	for i := range tables.AgentOverrideArgs {
		key := tables.AgentOverrideArgs[i].AgentName + "\x00" + tables.AgentOverrideArgs[i].MCPName
		if id := overrideIDs[key]; id != 0 {
			tables.AgentOverrideArgs[i].OverrideID = id
			if err := tx.Create(&tables.AgentOverrideArgs[i]).Error; err != nil {
				return err
			}
		}
	}
	for i := range tables.AgentOverrideEnvs {
		key := tables.AgentOverrideEnvs[i].AgentName + "\x00" + tables.AgentOverrideEnvs[i].MCPName
		if id := overrideIDs[key]; id != 0 {
			tables.AgentOverrideEnvs[i].OverrideID = id
			if err := tx.Create(&tables.AgentOverrideEnvs[i]).Error; err != nil {
				return err
			}
		}
	}
	for i := range tables.AgentOverrideHeads {
		key := tables.AgentOverrideHeads[i].AgentName + "\x00" + tables.AgentOverrideHeads[i].MCPName
		if id := overrideIDs[key]; id != 0 {
			tables.AgentOverrideHeads[i].OverrideID = id
			if err := tx.Create(&tables.AgentOverrideHeads[i]).Error; err != nil {
				return err
			}
		}
	}

	if tables.Telegram != nil {
		if err := tx.Create(tables.Telegram).Error; err != nil {
			return err
		}
	}
	if tables.WhatsApp != nil {
		if err := tx.Create(tables.WhatsApp).Error; err != nil {
			return err
		}
	}
	if tables.Feishu != nil {
		if err := tx.Create(tables.Feishu).Error; err != nil {
			return err
		}
	}
	if tables.CLI != nil {
		if err := tx.Create(tables.CLI).Error; err != nil {
			return err
		}
	}
	if tables.WxCom != nil {
		if err := tx.Create(tables.WxCom).Error; err != nil {
			return err
		}
	}
	if err := createRows(tx, tables.ChannelAccounts); err != nil {
		return err
	}
	if err := createRows(tx, tables.ChannelAllowedIDs); err != nil {
		return err
	}
	if err := createRows(tx, tables.WxComAccounts); err != nil {
		return err
	}
	if err := createRows(tx, tables.WxComAllowedIDs); err != nil {
		return err
	}
	if err := createRows(tx, tables.WxComDigitalTwins); err != nil {
		return err
	}
	if err := createRows(tx, tables.WxComDigitalSenders); err != nil {
		return err
	}
	if err := createRows(tx, tables.WxComDigitalUserMap); err != nil {
		return err
	}
	return createRows(tx, tables.ThreadBindings)
}

func createRows[T any](tx *gorm.DB, rows []T) error {
	if len(rows) == 0 {
		return nil
	}
	return tx.Create(&rows).Error
}
