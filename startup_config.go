package main

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/core/db"
)

type loadedRuntimeConfig struct {
	Data            *db.Data
	Config          *config.RuntimeConfig
	Source          string
	SchemaVersion   int
	RunningRevision uint64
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
		}, nil

	case config.RuntimeConfigSourceDB:
		key, err := config.LoadConfigKey(getenv)
		if err != nil {
			return fail(err)
		}
		service, err := config.NewService(data.Config(), key, bootstrap.Workspace)
		if err != nil {
			return fail(err)
		}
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
		}, nil

	default:
		return fail(fmt.Errorf("unsupported runtime config source %q", source))
	}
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
