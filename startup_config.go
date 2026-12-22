package main

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/kinwyb/buibuiCodex/core/adminapi"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

type loadedRuntimeConfig struct {
	Data            *db.Data
	Config          *config.RuntimeConfig
	Source          string
	SchemaVersion   int
	RunningRevision uint64
	AdminService    *config.Service
	AdminAuthKey    []byte
}

func logLoadedRuntimeConfig(loaded *loadedRuntimeConfig) {
	slog.Info(
		"runtime config loaded",
		"source", loaded.Source,
		"schema_version", loaded.SchemaVersion,
		"running_revision", loaded.RunningRevision,
	)
}

func loadRuntimeConfig(
	ctx context.Context,
	bootstrap *config.Config,
	getenv func(string) string,
) (*loadedRuntimeConfig, error) {
	if err := bootstrap.BootstrapConfig.Validate(); err != nil {
		return nil, err
	}
	data, err := openDataStorage(bootstrap)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*loadedRuntimeConfig, error) {
		data.Close()
		return nil, err
	}

	source := bootstrap.RuntimeConfigSource
	adminEnabled := bootstrap.AdminAPI != nil && bootstrap.AdminAPI.Enabled
	var configKey []byte
	if source == config.RuntimeConfigSourceDB || adminEnabled {
		configKey, err = config.LoadConfigKey(getenv)
		if err != nil {
			return fail(err)
		}
	}
	var service *config.Service
	if len(configKey) > 0 {
		service, err = config.NewService(data.Config(), configKey, bootstrap.Workspace)
		if err != nil {
			return fail(err)
		}
	}
	var adminAuthKey []byte
	if adminEnabled {
		adminAuthKey, err = config.DeriveAdminAuthKey(configKey)
		if err != nil {
			return fail(err)
		}
	}

	switch source {
	case config.RuntimeConfigSourceFile:
		if err := bootstrap.RuntimeConfig.ValidateRuntime(); err != nil {
			return fail(fmt.Errorf("validate file runtime config: %w", err))
		}
		return &loadedRuntimeConfig{
			Data:          data,
			Config:        &bootstrap.RuntimeConfig,
			Source:        source,
			SchemaVersion: config.ConfigSchemaVersion,
			AdminService:  service,
			AdminAuthKey:  adminAuthKey,
		}, nil

	case config.RuntimeConfigSourceDB:
		runningRevision, runtime, err := service.LoadActive(ctx)
		if err != nil {
			return fail(fmt.Errorf("load active runtime config: %w", err))
		}
		return &loadedRuntimeConfig{
			Data:            data,
			Config:          runtime,
			Source:          source,
			SchemaVersion:   config.ConfigSchemaVersion,
			RunningRevision: runningRevision,
			AdminService:    service,
			AdminAuthKey:    adminAuthKey,
		}, nil

	default:
		return fail(fmt.Errorf("unsupported runtime config source %q", source))
	}
}

func startAdminServer(ctx context.Context, cfg *config.Config, loaded *loadedRuntimeConfig) (*adminapi.Server, error) {
	if cfg.AdminAPI == nil || !cfg.AdminAPI.Enabled {
		return nil, nil
	}
	server, err := adminapi.New(adminapi.Options{
		Address:         cfg.AdminAPI.Address(),
		AuthKey:         loaded.AdminAuthKey,
		Config:          loaded.AdminService,
		Sessions:        loaded.Data.Session(),
		RunningRevision: loaded.RunningRevision,
	})
	if err != nil {
		return nil, err
	}
	if err := server.Start(ctx); err != nil {
		return nil, err
	}
	slog.Info("admin API started", "address", server.Address())
	return server, nil
}

func openDataStorage(cfg *config.Config) (*db.Data, error) {
	var storage db.IStorage
	var err error
	if cfg.DataBase != nil {
		storage, err = db.NewMysqlStorage(
			cfg.DataBase.Username,
			cfg.DataBase.Password,
			cfg.DataBase.Server,
			cfg.DataBase.Database,
		)
	} else {
		storage, err = db.NewSQLiteStorage(filepath.Join(cfg.Workspace, "buibui.db"))
	}
	if err != nil {
		return nil, err
	}
	return db.NewData(storage), nil
}
