package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/db"
)

func TestTwinRunnerConfigDefaultsAndDurations(t *testing.T) {
	var nilConfig *TwinRunnerConfig
	if nilConfig.IsEnabled() {
		t.Fatal("nil twin_runner 不应启用服务端兜底")
	}
	if nilConfig.ReadyTimeout() != 10*time.Second ||
		nilConfig.RequestTimeout() != 15*time.Second ||
		nilConfig.IdleClose() != 600*time.Second {
		t.Fatalf("nil twin_runner durations = %s/%s/%s",
			nilConfig.ReadyTimeout(), nilConfig.RequestTimeout(), nilConfig.IdleClose())
	}

	cfg := &TwinRunnerConfig{}
	cfg.SetDefaults()
	if cfg.ReadyTimeoutSeconds != 10 || cfg.RequestTimeoutSeconds != 15 || cfg.IdleCloseSeconds != 600 {
		t.Fatalf("defaults = %+v", cfg)
	}
	if cfg.ReadyTimeout() != 10*time.Second ||
		cfg.RequestTimeout() != 15*time.Second ||
		cfg.IdleClose() != 600*time.Second {
		t.Fatalf("default durations = %s/%s/%s",
			cfg.ReadyTimeout(), cfg.RequestTimeout(), cfg.IdleClose())
	}

	cfg = &TwinRunnerConfig{
		Enabled:               true,
		ReadyTimeoutSeconds:   12,
		RequestTimeoutSeconds: 14,
		IdleCloseSeconds:      720,
	}
	if !cfg.IsEnabled() {
		t.Fatal("Enabled=true 时 IsEnabled 应返回 true")
	}
	if cfg.ReadyTimeout() != 12*time.Second ||
		cfg.RequestTimeout() != 14*time.Second ||
		cfg.IdleClose() != 720*time.Second {
		t.Fatalf("configured durations = %s/%s/%s",
			cfg.ReadyTimeout(), cfg.RequestTimeout(), cfg.IdleClose())
	}
}

func TestValidateRuntimeTwinRunner(t *testing.T) {
	t.Run("nil uses defaults", func(t *testing.T) {
		cfg := validRuntimeConfig(t.TempDir())
		cfg.TwinRunner = nil
		if err := cfg.ValidateRuntime(); err != nil {
			t.Fatal(err)
		}
		if cfg.TwinRunner == nil ||
			cfg.TwinRunner.ReadyTimeoutSeconds != 10 ||
			cfg.TwinRunner.RequestTimeoutSeconds != 15 ||
			cfg.TwinRunner.IdleCloseSeconds != 600 {
			t.Fatalf("twin_runner defaults = %+v", cfg.TwinRunner)
		}
	})

	t.Run("valid", func(t *testing.T) {
		cfg := validRuntimeConfig(t.TempDir())
		cfg.TwinRunner = validTwinRunnerConfig()
		if err := cfg.ValidateRuntime(); err != nil {
			t.Fatalf("ValidateRuntime() error = %v", err)
		}
	})

	tests := []struct {
		name string
		edit func(*TwinRunnerConfig)
		path string
	}{
		{
			name: "non-positive ready timeout",
			edit: func(c *TwinRunnerConfig) { c.ReadyTimeoutSeconds = -1 },
			path: "twin_runner.ready_timeout_seconds",
		},
		{
			name: "non-positive request timeout",
			edit: func(c *TwinRunnerConfig) { c.RequestTimeoutSeconds = -1 },
			path: "twin_runner.request_timeout_seconds",
		},
		{
			name: "non-positive idle close",
			edit: func(c *TwinRunnerConfig) { c.IdleCloseSeconds = -1 },
			path: "twin_runner.idle_close_seconds",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validRuntimeConfig(t.TempDir())
			cfg.TwinRunner = validTwinRunnerConfig()
			tt.edit(cfg.TwinRunner)
			assertValidationPath(t, cfg.ValidateRuntime(), tt.path)
		})
	}
}

func TestValidateRuntimeTwinRunnerServerFallback(t *testing.T) {
	valid := func() *TwinRunnerConfig {
		return &TwinRunnerConfig{
			Enabled:               true,
			BaseURL:               "http://127.0.0.1:8770",
			Secret:                "runner-secret",
			ReadyTimeoutSeconds:   10,
			RequestTimeoutSeconds: 15,
			IdleCloseSeconds:      600,
		}
	}
	t.Run("enabled valid", func(t *testing.T) {
		cfg := validRuntimeConfig(t.TempDir())
		cfg.TwinRunner = valid()
		if err := cfg.ValidateRuntime(); err != nil {
			t.Fatalf("ValidateRuntime() error = %v", err)
		}
	})

	tests := []struct {
		name string
		edit func(*TwinRunnerConfig)
		path string
	}{
		{
			name: "missing base url",
			edit: func(c *TwinRunnerConfig) { c.BaseURL = "  " },
			path: "twin_runner.base_url",
		},
		{
			name: "invalid base url scheme",
			edit: func(c *TwinRunnerConfig) { c.BaseURL = "ftp://runner.example" },
			path: "twin_runner.base_url",
		},
		{
			name: "missing secret",
			edit: func(c *TwinRunnerConfig) { c.Secret = " " },
			path: "twin_runner.secret",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validRuntimeConfig(t.TempDir())
			cfg.TwinRunner = valid()
			tt.edit(cfg.TwinRunner)
			assertValidationPath(t, cfg.ValidateRuntime(), tt.path)
		})
	}
}

func TestTwinRunnerTablesRoundTrip(t *testing.T) {
	workspace := t.TempDir()
	key := []byte("0123456789abcdef0123456789abcdef")
	runtime := validRuntimeConfig(workspace)
	runtime.TwinRunner = &TwinRunnerConfig{
		Enabled:               true,
		BaseURL:               "http://127.0.0.1:8770",
		Secret:                "runner-secret",
		ReadyTimeoutSeconds:   12,
		RequestTimeoutSeconds: 14,
		IdleCloseSeconds:      900,
	}

	tables, err := runtimeToTables(runtime, key)
	if err != nil {
		t.Fatal(err)
	}
	row := tables.Runtime
	if !row.TwinRunnerEnabled ||
		row.TwinRunnerBaseURL != "http://127.0.0.1:8770" ||
		row.TwinRunnerSecretCiphertext == "" ||
		row.TwinRunnerSecretCiphertext == "runner-secret" ||
		row.TwinRunnerReadyTimeoutSeconds != 12 ||
		row.TwinRunnerRequestTimeoutSeconds != 14 ||
		row.TwinRunnerIdleCloseSeconds != 900 {
		t.Fatalf("twin runner row = %+v", row)
	}

	got, err := tablesToRuntime(tables, key, workspace)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.TwinRunner, runtime.TwinRunner) {
		t.Fatalf("twin runner roundtrip = %+v, want %+v", got.TwinRunner, runtime.TwinRunner)
	}
}

func TestTablesToRuntimeDefaultsTwinRunnerForOldData(t *testing.T) {
	runtime, err := tablesToRuntime(&db.ConfigTables{Runtime: &db.ConfigRuntime{}}, nil, "/tmp/workspace")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.TwinRunner == nil ||
		runtime.TwinRunner.ReadyTimeoutSeconds != 10 ||
		runtime.TwinRunner.RequestTimeoutSeconds != 15 ||
		runtime.TwinRunner.IdleCloseSeconds != 600 {
		t.Fatalf("old data twin runner = %+v", runtime.TwinRunner)
	}
}

func TestServiceLoadOldRevisionWithoutTwinRunnerUsesDefaults(t *testing.T) {
	backend := openTestService(t)
	runtime := validRuntimeConfig(backend.workspace)
	data, err := json.Marshal(runtime)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	delete(raw, "twin_runner")
	oldPlaintext, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := EncryptPayload(backend.key, oldPlaintext)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(oldPlaintext)
	revision := &db.ConfigRevision{
		SchemaVersion: ConfigSchemaVersion,
		Payload:       payload,
		Checksum:      hex.EncodeToString(sum[:]),
		CreatedBy:     AdminActor,
	}
	if err := backend.store.CreateRevision(
		t.Context(),
		revision,
		db.ConfigActionImport,
		AdminActor,
		"old revision",
	); err != nil {
		t.Fatal(err)
	}

	loaded, err := backend.service.Load(t.Context(), revision.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.TwinRunner == nil ||
		loaded.TwinRunner.ReadyTimeoutSeconds != 10 ||
		loaded.TwinRunner.RequestTimeoutSeconds != 15 ||
		loaded.TwinRunner.IdleCloseSeconds != 600 {
		t.Fatalf("old revision twin runner = %+v", loaded.TwinRunner)
	}
}

func validTwinRunnerConfig() *TwinRunnerConfig {
	return &TwinRunnerConfig{
		ReadyTimeoutSeconds:   10,
		RequestTimeoutSeconds: 15,
		IdleCloseSeconds:      600,
	}
}
