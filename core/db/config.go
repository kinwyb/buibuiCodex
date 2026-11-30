package db

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ConfigActionImport   = "import"
	ConfigActionUpdate   = "update"
	ConfigActionActivate = "activate"
	configActiveID       = 1
)

var (
	ErrConfigStoreUnavailable = errors.New("config storage is unavailable")
	ErrConfigRevisionNotFound = errors.New("config revision not found")
	ErrConfigActiveNotFound   = errors.New("active config revision not found")
	ErrConfigVersionConflict  = errors.New("config active revision changed")
)

type ConfigRevision struct {
	ID            uint64    `json:"id" gorm:"primaryKey;autoIncrement"`
	SchemaVersion int       `json:"schema_version" gorm:"not null"`
	Payload       string    `json:"-" gorm:"type:longtext;not null"`
	Checksum      string    `json:"checksum" gorm:"size:64;not null"`
	Note          string    `json:"note" gorm:"size:512"`
	CreatedBy     string    `json:"created_by" gorm:"size:128;not null"`
	CreatedAt     time.Time `json:"created_at" gorm:"index;not null"`
}

func (ConfigRevision) TableName() string {
	return "config_revision"
}

type ConfigActive struct {
	ID          uint8     `json:"id" gorm:"primaryKey"`
	RevisionID  uint64    `json:"revision_id" gorm:"index;not null"`
	ActivatedBy string    `json:"activated_by" gorm:"size:128;not null"`
	ActivatedAt time.Time `json:"activated_at" gorm:"not null"`
}

func (ConfigActive) TableName() string {
	return "config_active"
}

type ConfigAudit struct {
	ID                 uint64    `json:"id" gorm:"primaryKey;autoIncrement"`
	Action             string    `json:"action" gorm:"index;size:32;not null"`
	RevisionID         uint64    `json:"revision_id" gorm:"index;not null"`
	PreviousRevisionID *uint64   `json:"previous_revision_id,omitempty"`
	Actor              string    `json:"actor" gorm:"size:128;not null"`
	Note               string    `json:"note" gorm:"size:512"`
	CreatedAt          time.Time `json:"created_at" gorm:"index;not null"`
}

func (ConfigAudit) TableName() string {
	return "config_audit"
}

type IConfig interface {
	Init()
	CreateRevision(ctx context.Context, revision *ConfigRevision, action, actor, note string) error
	GetRevision(ctx context.Context, revisionID uint64) (*ConfigRevision, error)
	ListRevisions(ctx context.Context) ([]ConfigRevision, error)
	GetActive(ctx context.Context) (*ConfigActive, error)
	Activate(ctx context.Context, revisionID uint64, actor, note string) (previousRevisionID uint64, err error)
	ListAudit(ctx context.Context, revisionID uint64) ([]ConfigAudit, error)
}

type IConfigActivator interface {
	ActivateIfActive(
		ctx context.Context,
		revisionID uint64,
		expectedRevisionID uint64,
		actor,
		note string,
	) (previousRevisionID uint64, err error)
}

type configDefaultStorage struct{}

func (s *configDefaultStorage) Init() {}

func (s *configDefaultStorage) CreateRevision(context.Context, *ConfigRevision, string, string, string) error {
	return ErrConfigStoreUnavailable
}

func (s *configDefaultStorage) GetRevision(context.Context, uint64) (*ConfigRevision, error) {
	return nil, ErrConfigStoreUnavailable
}

func (s *configDefaultStorage) ListRevisions(context.Context) ([]ConfigRevision, error) {
	return nil, ErrConfigStoreUnavailable
}

func (s *configDefaultStorage) GetActive(context.Context) (*ConfigActive, error) {
	return nil, ErrConfigStoreUnavailable
}

func (s *configDefaultStorage) Activate(context.Context, uint64, string, string) (uint64, error) {
	return 0, ErrConfigStoreUnavailable
}

func (s *configDefaultStorage) ActivateIfActive(
	context.Context,
	uint64,
	uint64,
	string,
	string,
) (uint64, error) {
	return 0, ErrConfigStoreUnavailable
}

func (s *configDefaultStorage) ListAudit(context.Context, uint64) ([]ConfigAudit, error) {
	return nil, ErrConfigStoreUnavailable
}

type configStorage struct {
	db *gorm.DB
}

func newConfigStorage(db *gorm.DB) *configStorage {
	return &configStorage{db: db}
}

func (s *configStorage) Init() {
	if err := s.db.AutoMigrate(
		&ConfigRevision{},
		&ConfigActive{},
		&ConfigAudit{},
		&ConfigWork{},
		&ConfigRuntime{},
		&ConfigWebSocket{},
		&ConfigWebSocketAllowedOrigin{},
		&ConfigPageRouter{},
		&ConfigDelegation{},
		&ConfigDelegationChannel{},
		&ConfigMCPServer{},
		&ConfigMCPServerUserMap{},
		&ConfigProvider{},
		&ConfigMCP{},
		&ConfigMCPArg{},
		&ConfigMCPEnv{},
		&ConfigMCPHeader{},
		&ConfigAgent{},
		&ConfigAgentMCP{},
		&ConfigAgentMCPOverride{},
		&ConfigAgentMCPOverrideArg{},
		&ConfigAgentMCPOverrideEnv{},
		&ConfigAgentMCPOverrideHeader{},
		&ConfigTelegramChannel{},
		&ConfigWhatsAppChannel{},
		&ConfigFeishuChannel{},
		&ConfigCLIChannel{},
		&ConfigWxComChannel{},
		&ConfigChannelAccount{},
		&ConfigChannelAllowedID{},
		&ConfigWxComAccount{},
		&ConfigWxComAllowedID{},
		&ConfigWxComDigitalTwin{},
		&ConfigWxComDigitalTwinAllowedSender{},
		&ConfigWxComDigitalTwinUserMap{},
		&ConfigThreadBinding{},
	); err != nil {
		slog.Warn("迁移配置版本表失败", "error", err)
	}
}

func (s *configStorage) CreateRevision(
	ctx context.Context,
	revision *ConfigRevision,
	action string,
	actor string,
	note string,
) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if revision.CreatedAt.IsZero() {
			revision.CreatedAt = time.Now().UTC()
		}
		if err := tx.Create(revision).Error; err != nil {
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

func (s *configStorage) GetRevision(ctx context.Context, revisionID uint64) (*ConfigRevision, error) {
	var revision ConfigRevision
	err := s.db.WithContext(ctx).First(&revision, revisionID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrConfigRevisionNotFound
	}
	if err != nil {
		return nil, err
	}
	return &revision, nil
}

func (s *configStorage) ListRevisions(ctx context.Context) ([]ConfigRevision, error) {
	var revisions []ConfigRevision
	if err := s.db.WithContext(ctx).
		Select("id", "schema_version", "checksum", "note", "created_by", "created_at").
		Order("id DESC").
		Find(&revisions).Error; err != nil {
		return nil, err
	}
	return revisions, nil
}

func (s *configStorage) GetActive(ctx context.Context) (*ConfigActive, error) {
	var active ConfigActive
	err := s.db.WithContext(ctx).First(&active, configActiveID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrConfigActiveNotFound
	}
	if err != nil {
		return nil, err
	}
	return &active, nil
}

func (s *configStorage) Activate(
	ctx context.Context,
	revisionID uint64,
	actor string,
	note string,
) (uint64, error) {
	var previousRevisionID uint64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&ConfigRevision{}, revisionID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrConfigRevisionNotFound
			}
			return err
		}

		var active ConfigActive
		err := tx.First(&active, configActiveID).Error
		switch {
		case err == nil:
			previousRevisionID = active.RevisionID
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return err
		}

		now := time.Now().UTC()
		next := ConfigActive{
			ID:          configActiveID,
			RevisionID:  revisionID,
			ActivatedBy: actor,
			ActivatedAt: now,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{"revision_id", "activated_by", "activated_at"}),
		}).Create(&next).Error; err != nil {
			return err
		}
		return tx.Create(&ConfigAudit{
			Action:             ConfigActionActivate,
			RevisionID:         revisionID,
			PreviousRevisionID: nullableRevisionID(previousRevisionID),
			Actor:              actor,
			Note:               note,
			CreatedAt:          now,
		}).Error
	})
	return previousRevisionID, err
}

func (s *configStorage) ActivateIfActive(
	ctx context.Context,
	revisionID uint64,
	expectedRevisionID uint64,
	actor string,
	note string,
) (uint64, error) {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&ConfigRevision{}, revisionID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrConfigRevisionNotFound
			}
			return err
		}

		now := time.Now().UTC()
		if expectedRevisionID == 0 {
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
			result := tx.Model(&ConfigActive{}).
				Where("id = ? AND revision_id = ?", configActiveID, expectedRevisionID).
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

		return tx.Create(&ConfigAudit{
			Action:             ConfigActionActivate,
			RevisionID:         revisionID,
			PreviousRevisionID: nullableRevisionID(expectedRevisionID),
			Actor:              actor,
			Note:               note,
			CreatedAt:          now,
		}).Error
	})
	if err != nil {
		return 0, err
	}
	return expectedRevisionID, nil
}

func (s *configStorage) ListAudit(ctx context.Context, revisionID uint64) ([]ConfigAudit, error) {
	query := s.db.WithContext(ctx).Order("id ASC")
	if revisionID != 0 {
		query = query.Where("revision_id = ?", revisionID)
	}
	var audits []ConfigAudit
	if err := query.Find(&audits).Error; err != nil {
		return nil, err
	}
	return audits, nil
}

func nullableRevisionID(revisionID uint64) *uint64 {
	if revisionID == 0 {
		return nil
	}
	return &revisionID
}
