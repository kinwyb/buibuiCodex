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

	DelegationEnabled bool `gorm:"not null"`

	TwinRunnerEnabled               bool   `gorm:"not null;default:false"`
	TwinRunnerBaseURL               string `gorm:"size:512"`
	TwinRunnerSecretCiphertext      string `gorm:"type:text"`
	TwinRunnerReadyTimeoutSeconds   int    `gorm:"not null;default:10"`
	TwinRunnerIdleCloseMinutes      int    `gorm:"not null;default:10"`
	TwinRunnerRequestTimeoutSeconds int    `gorm:"not null;default:15"`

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
	PrivateChatOnly *bool
	AllowedSenders  string `gorm:"type:text"`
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
		{&tables.Channels, func() *gorm.DB { return db.Order("channel ASC") }},
		{&tables.ChannelAccounts, func() *gorm.DB { return db.Order("channel ASC, position ASC") }},
		{&tables.ChannelDigitalTwins, func() *gorm.DB { return db.Order("channel ASC, account_id ASC") }},
		{&tables.ThreadBindings, func() *gorm.DB { return db.Order("position ASC, id ASC") }},
		{&tables.RuntimeAllowedOrigins, func() *gorm.DB { return db.Order("position ASC") }},
		{&tables.UserMappings, func() *gorm.DB {
			return db.Order("type ASC, scope ASC, source ASC")
		}},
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
		&ConfigChannelAccount{},
		&ConfigChannelDigitalTwin{},
		&ConfigThreadBinding{},
		&ConfigChannel{},
		&ConfigRuntimeAllowedOrigin{},
		&ConfigUserMapping{},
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
	for i := range tables.RuntimeAllowedOrigins {
		tables.RuntimeAllowedOrigins[i].RuntimeID = configWorkID
		if err := tx.Create(&tables.RuntimeAllowedOrigins[i]).Error; err != nil {
			return err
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

	if err := createRows(tx, tables.Channels); err != nil {
		return err
	}
	if err := createRows(tx, tables.ChannelAccounts); err != nil {
		return err
	}
	if err := createRows(tx, tables.ChannelDigitalTwins); err != nil {
		return err
	}
	if err := createRows(tx, tables.UserMappings); err != nil {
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
