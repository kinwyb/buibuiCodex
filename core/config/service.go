package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/db"
)

const (
	ConfigSchemaVersion = 1
	AdminActor          = "admin-key"
)

var (
	ErrConfigSchemaVersion   = errors.New("unsupported config schema version")
	ErrConfigChecksum        = errors.New("config payload checksum mismatch")
	ErrConfigVersionConflict = db.ErrConfigVersionConflict
)

type Service struct {
	store     db.IConfig
	tables    db.IConfigTables
	key       []byte
	workspace string
}

func NewService(store db.IConfig, key []byte, workspace string) (*Service, error) {
	if store == nil {
		return nil, errors.New("config store is required")
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("%w: length is %d, expected 32", ErrConfigKeyInvalid, len(key))
	}
	if workspace == "" {
		return nil, newValidationError("workspace", "workspace is required")
	}
	tables, ok := store.(db.IConfigTables)
	if !ok {
		return nil, errors.New("config storage does not support field-level config tables")
	}
	return &Service{
		store:     store,
		tables:    tables,
		key:       key,
		workspace: workspace,
	}, nil
}

// Import 校验完整运行配置后创建不可变 revision，不自动激活。
func (s *Service) Import(ctx context.Context, runtime *RuntimeConfig, note string) (uint64, error) {
	return s.createRevision(ctx, runtime, db.ConfigActionImport, note, 0)
}

func (s *Service) createRevision(
	ctx context.Context,
	runtime *RuntimeConfig,
	action string,
	note string,
	expectedWorkRevision uint64,
) (uint64, error) {
	if runtime == nil {
		return 0, newValidationError("runtime", "runtime config is required")
	}
	if runtime.Workspace == "" {
		runtime.Workspace = s.workspace
	}
	if err := runtime.ValidateRuntime(); err != nil {
		return 0, err
	}
	tables, err := runtimeToTables(runtime, s.key)
	if err != nil {
		return 0, err
	}
	plaintext, err := json.Marshal(runtime)
	if err != nil {
		return 0, fmt.Errorf("marshal runtime config: %w", err)
	}
	payload, err := EncryptPayload(s.key, plaintext)
	if err != nil {
		return 0, err
	}
	sum := sha256.Sum256(plaintext)
	revision := &db.ConfigRevision{
		SchemaVersion: ConfigSchemaVersion,
		Payload:       payload,
		Checksum:      hex.EncodeToString(sum[:]),
		Note:          note,
		CreatedBy:     AdminActor,
		CreatedAt:     time.Now().UTC(),
	}
	if err := s.tables.CreateRevisionWithTables(
		ctx,
		revision,
		action,
		AdminActor,
		note,
		tables,
		expectedWorkRevision,
	); err != nil {
		return 0, err
	}
	return revision.ID, nil
}

// Load 解密并完整校验指定 revision，再把 bootstrap workspace 注入运行配置。
func (s *Service) Load(ctx context.Context, revisionID uint64) (*RuntimeConfig, error) {
	revision, err := s.store.GetRevision(ctx, revisionID)
	if err != nil {
		return nil, err
	}
	if revision.SchemaVersion != ConfigSchemaVersion {
		return nil, fmt.Errorf(
			"%w: got %d, expected %d",
			ErrConfigSchemaVersion,
			revision.SchemaVersion,
			ConfigSchemaVersion,
		)
	}
	plaintext, err := DecryptPayload(s.key, revision.Payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(plaintext)
	if checksum := hex.EncodeToString(sum[:]); checksum != revision.Checksum {
		return nil, ErrConfigChecksum
	}

	var runtime RuntimeConfig
	if err := json.Unmarshal(plaintext, &runtime); err != nil {
		return nil, fmt.Errorf("unmarshal runtime config revision %d: %w", revisionID, err)
	}
	runtime.Workspace = s.workspace
	if err := runtime.ValidateRuntime(); err != nil {
		return nil, err
	}
	return &runtime, nil
}

func (s *Service) LoadActive(ctx context.Context) (uint64, *RuntimeConfig, error) {
	active, err := s.store.GetActive(ctx)
	if err != nil {
		return 0, nil, err
	}
	runtime, err := s.Load(ctx, active.RevisionID)
	if err != nil {
		return 0, nil, err
	}
	return active.RevisionID, runtime, nil
}

func (s *Service) ActiveRevision(ctx context.Context) (uint64, error) {
	active, err := s.store.GetActive(ctx)
	if err != nil {
		return 0, err
	}
	return active.RevisionID, nil
}

// Activate 先解密并完整校验目标 revision，再事务化切换 active 指针。
func (s *Service) Activate(ctx context.Context, revisionID uint64, note string) (uint64, error) {
	runtime, err := s.Load(ctx, revisionID)
	if err != nil {
		return 0, err
	}
	tables, err := runtimeToTables(runtime, s.key)
	if err != nil {
		return 0, err
	}
	var expectedRevision uint64
	active, err := s.store.GetActive(ctx)
	switch {
	case err == nil:
		expectedRevision = active.RevisionID
	case !errors.Is(err, db.ErrConfigActiveNotFound):
		return 0, err
	}
	previous, err := s.tables.ActivateIfActiveWithTables(
		ctx,
		revisionID,
		expectedRevision,
		AdminActor,
		note,
		tables,
	)
	if err != nil {
		return 0, fmt.Errorf("activate config revision %d: %w", revisionID, err)
	}
	return previous, nil
}

func (s *Service) ListRevisions(ctx context.Context) ([]db.ConfigRevision, error) {
	return s.store.ListRevisions(ctx)
}
