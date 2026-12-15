package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/core/db"
)

func TestTwinRunnerConfigDefaultsAndDurations(t *testing.T) {
	var nilConfig *TwinRunnerConfig
	if nilConfig.IsEnabled() {
		t.Fatal("nil twin_runner should be disabled")
	}
	if nilConfig.ReadyTimeout() != 10*time.Second ||
		nilConfig.IdleClose() != 10*time.Minute ||
		nilConfig.RequestTimeout() != 15*time.Second {
		t.Fatalf("nil twin_runner durations = %s/%s/%s",
			nilConfig.ReadyTimeout(), nilConfig.IdleClose(), nilConfig.RequestTimeout())
	}

	cfg := &TwinRunnerConfig{}
	cfg.SetDefaults()
	if cfg.ReadyTimeoutSeconds != 10 || cfg.IdleCloseMinutes != 10 || cfg.RequestTimeoutSeconds != 15 {
		t.Fatalf("defaults = %+v", cfg)
	}
	if cfg.ReadyTimeout() != 10*time.Second ||
		cfg.IdleClose() != 10*time.Minute ||
		cfg.RequestTimeout() != 15*time.Second {
		t.Fatalf("default durations = %s/%s/%s",
			cfg.ReadyTimeout(), cfg.IdleClose(), cfg.RequestTimeout())
	}

	cfg = &TwinRunnerConfig{
		Enabled:               true,
		ReadyTimeoutSeconds:   12,
		IdleCloseMinutes:      13,
		RequestTimeoutSeconds: 14,
	}
	if !cfg.IsEnabled() ||
		cfg.ReadyTimeout() != 12*time.Second ||
		cfg.IdleClose() != 13*time.Minute ||
		cfg.RequestTimeout() != 14*time.Second {
		t.Fatalf("configured durations = %s/%s/%s",
			cfg.ReadyTimeout(), cfg.IdleClose(), cfg.RequestTimeout())
	}
}

func TestValidateRuntimeTwinRunner(t *testing.T) {
	t.Run("nil defaults to disabled", func(t *testing.T) {
		cfg := validRuntimeConfig(t.TempDir())
		cfg.TwinRunner = nil
		if err := cfg.ValidateRuntime(); err != nil {
			t.Fatal(err)
		}
		if cfg.TwinRunner == nil || cfg.TwinRunner.Enabled ||
			cfg.TwinRunner.ReadyTimeoutSeconds != 10 ||
			cfg.TwinRunner.IdleCloseMinutes != 10 ||
			cfg.TwinRunner.RequestTimeoutSeconds != 15 {
			t.Fatalf("twin_runner defaults = %+v", cfg.TwinRunner)
		}
	})

	t.Run("disabled allows empty fields", func(t *testing.T) {
		cfg := validRuntimeConfig(t.TempDir())
		cfg.TwinRunner = &TwinRunnerConfig{Enabled: false}
		if err := cfg.ValidateRuntime(); err != nil {
			t.Fatal(err)
		}
		if cfg.TwinRunner.ReadyTimeoutSeconds != 10 ||
			cfg.TwinRunner.IdleCloseMinutes != 10 ||
			cfg.TwinRunner.RequestTimeoutSeconds != 15 {
			t.Fatalf("disabled defaults = %+v", cfg.TwinRunner)
		}
	})

	t.Run("enabled valid", func(t *testing.T) {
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
			name: "missing base url",
			edit: func(c *TwinRunnerConfig) { c.BaseURL = "" },
			path: "twin_runner.base_url",
		},
		{
			name: "invalid base url scheme",
			edit: func(c *TwinRunnerConfig) { c.BaseURL = "ftp://runner.example" },
			path: "twin_runner.base_url",
		},
		{
			name: "missing secret",
			edit: func(c *TwinRunnerConfig) { c.Secret = "   " },
			path: "twin_runner.secret",
		},
		{
			name: "non-positive ready timeout",
			edit: func(c *TwinRunnerConfig) { c.ReadyTimeoutSeconds = 0 },
			path: "twin_runner.ready_timeout_seconds",
		},
		{
			name: "non-positive idle close",
			edit: func(c *TwinRunnerConfig) { c.IdleCloseMinutes = -1 },
			path: "twin_runner.idle_close_minutes",
		},
		{
			name: "non-positive request timeout",
			edit: func(c *TwinRunnerConfig) { c.RequestTimeoutSeconds = 0 },
			path: "twin_runner.request_timeout_seconds",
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

func TestTwinRunnerTablesRoundTripEncryptsSecret(t *testing.T) {
	workspace := t.TempDir()
	key := []byte("0123456789abcdef0123456789abcdef")
	runtime := validRuntimeConfig(workspace)
	runtime.TwinRunner = &TwinRunnerConfig{
		Enabled:               true,
		BaseURL:               "http://127.0.0.1:8770",
		Secret:                "runner-table-secret",
		ReadyTimeoutSeconds:   12,
		IdleCloseMinutes:      13,
		RequestTimeoutSeconds: 14,
	}

	tables, err := runtimeToTables(runtime, key)
	if err != nil {
		t.Fatal(err)
	}
	row := tables.Runtime
	if !row.TwinRunnerEnabled ||
		row.TwinRunnerBaseURL != runtime.TwinRunner.BaseURL ||
		row.TwinRunnerReadyTimeoutSeconds != 12 ||
		row.TwinRunnerIdleCloseMinutes != 13 ||
		row.TwinRunnerRequestTimeoutSeconds != 14 ||
		!strings.HasPrefix(row.TwinRunnerSecretCiphertext, encryptedConfigPrefix) ||
		strings.Contains(row.TwinRunnerSecretCiphertext, "runner-table-secret") {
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
		runtime.TwinRunner.Enabled ||
		runtime.TwinRunner.BaseURL != "" ||
		runtime.TwinRunner.Secret != "" ||
		runtime.TwinRunner.ReadyTimeoutSeconds != 10 ||
		runtime.TwinRunner.IdleCloseMinutes != 10 ||
		runtime.TwinRunner.RequestTimeoutSeconds != 15 {
		t.Fatalf("old data twin runner = %+v", runtime.TwinRunner)
	}
}

func TestServiceLoadOldRevisionWithoutTwinRunnerDefaultsDisabled(t *testing.T) {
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
		loaded.TwinRunner.Enabled ||
		loaded.TwinRunner.BaseURL != "" ||
		loaded.TwinRunner.Secret != "" ||
		loaded.TwinRunner.ReadyTimeoutSeconds != 10 ||
		loaded.TwinRunner.IdleCloseMinutes != 10 ||
		loaded.TwinRunner.RequestTimeoutSeconds != 15 {
		t.Fatalf("old revision twin runner = %+v", loaded.TwinRunner)
	}
}

func validTwinRunnerConfig() *TwinRunnerConfig {
	return &TwinRunnerConfig{
		Enabled:               true,
		BaseURL:               "http://127.0.0.1:8770",
		Secret:                "runner-secret",
		ReadyTimeoutSeconds:   10,
		IdleCloseMinutes:      10,
		RequestTimeoutSeconds: 15,
	}
}
