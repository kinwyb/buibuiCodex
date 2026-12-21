package db

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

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

// LoadConfigTables 读出当前全部配置表，按界面展示顺序返回。
func (s *configStorage) LoadConfigTables(ctx context.Context) (*ConfigTables, error) {
	tables := &ConfigTables{}
	db := s.db.WithContext(ctx)

	var runtime ConfigRuntime
	if err := db.First(&runtime, configWorkID).Error; err == nil {
		tables.Runtime = &runtime
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	for _, table := range []struct {
		dest  any
		order string
	}{
		{&tables.Providers, "id ASC"},
		{&tables.MCPs, "position ASC, id ASC"},
		{&tables.MCPArgs, "mcp_id ASC, position ASC"},
		{&tables.MCPEnvs, "mcp_id ASC, env_key ASC"},
		{&tables.MCPHeaders, "mcp_id ASC, header_key ASC"},
		{&tables.Agents, "position ASC, id ASC"},
		{&tables.AgentMCPs, "agent_id ASC, position ASC"},
		{&tables.AgentOverrides, "agent_id ASC, position ASC"},
		{&tables.AgentOverrideArgs, "override_id ASC, position ASC"},
		{&tables.AgentOverrideEnvs, "override_id ASC, env_key ASC"},
		{&tables.AgentOverrideHeads, "override_id ASC, header_key ASC"},
		{&tables.Channels, "channel ASC"},
		{&tables.ChannelAccounts, "channel ASC, position ASC"},
		{&tables.ChannelDigitalTwins, "channel ASC, account_id ASC"},
		{&tables.ThreadBindings, "position ASC, id ASC"},
		{&tables.RuntimeAllowedOrigins, "position ASC"},
		{&tables.UserMappings, "type ASC, scope ASC, source ASC"},
	} {
		if err := db.Order(table.order).Find(table.dest).Error; err != nil {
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

// CreateRevisionWithTables 在同一事务里创建配置版本并替换配置表。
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

func (s *configStorage) ReplaceConfigTables(ctx context.Context, tables *ConfigTables, workRevision uint64) error {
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
		} else if expectedRevision == revisionID {
			// 重复激活当前版本：确认当前指向未变即可。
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

// replaceConfigTablesTx 清空并按依赖顺序重建全部字段级配置表。
func replaceConfigTablesTx(tx *gorm.DB, tables *ConfigTables) error {
	if tables == nil {
		return errors.New("config tables are required")
	}
	if err := clearConfigTablesTx(tx); err != nil {
		return err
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
	if err := insertMCPTablesTx(tx, tables, now); err != nil {
		return err
	}
	if err := insertAgentTablesTx(tx, tables, now); err != nil {
		return err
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

// clearConfigTablesTx 按“子表先删、父表后删”的顺序清空配置表。
func clearConfigTablesTx(tx *gorm.DB) error {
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
	return nil
}

// insertMCPTablesTx 插入 MCP 及其参数/环境变量/请求头，并把名字引用映射成自增 ID。
func insertMCPTablesTx(tx *gorm.DB, tables *ConfigTables, now time.Time) error {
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
	return nil
}

// insertAgentTablesTx 插入 agent、agent-MCP 关联与 MCP 覆盖项，并映射名字引用到 ID。
func insertAgentTablesTx(tx *gorm.DB, tables *ConfigTables, now time.Time) error {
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
		agentID := agentIDs[tables.AgentOverrides[i].AgentName]
		if agentID == 0 {
			continue
		}
		tables.AgentOverrides[i].AgentID = agentID
		if err := tx.Create(&tables.AgentOverrides[i]).Error; err != nil {
			return err
		}
		key := tables.AgentOverrides[i].AgentName + "\x00" + tables.AgentOverrides[i].MCPName
		overrideIDs[key] = tables.AgentOverrides[i].ID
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
	return nil
}

func createRows[T any](tx *gorm.DB, rows []T) error {
	if len(rows) == 0 {
		return nil
	}
	return tx.Create(&rows).Error
}

var _ IConfigTables = (*configStorage)(nil)
