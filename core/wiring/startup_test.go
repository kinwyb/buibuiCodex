package wiring

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

func TestLoadRuntimeConfigFileModeDoesNotRequireConfigKey(t *testing.T) {
	workspace := t.TempDir()
	path := writeFileRuntimeConfig(t, workspace, "file-agent")
	bootstrap, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadRuntimeConfig(t.Context(), bootstrap, func(name string) string {
		t.Fatalf("file mode unexpectedly read %s", name)
		return ""
	})
	if err != nil {
		t.Fatalf("LoadRuntimeConfig() error = %v", err)
	}
	defer loaded.Data.Close()

	if loaded.Source != config.RuntimeConfigSourceFile {
		t.Fatalf("source = %q", loaded.Source)
	}
	if loaded.SchemaVersion != config.ConfigSchemaVersion {
		t.Fatalf("schema version = %d", loaded.SchemaVersion)
	}
	if loaded.RunningRevision != 0 {
		t.Fatalf("running revision = %d", loaded.RunningRevision)
	}
	if loaded.Config.Agents[0].Name != "file-agent" {
		t.Fatalf("file runtime agent = %q", loaded.Config.Agents[0].Name)
	}
}

func TestLoadRuntimeConfigFileModeAdminRequiresKey(t *testing.T) {
	workspace := t.TempDir()
	path := writeFileRuntimeConfigWithAdmin(t, workspace)
	bootstrap, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRuntimeConfig(t.Context(), bootstrap, func(string) string { return "" }); !errors.Is(err, config.ErrConfigKeyMissing) {
		t.Fatalf("missing admin key error = %v, want ErrConfigKeyMissing", err)
	}

	key := configTestKey()
	loaded, err := LoadRuntimeConfig(t.Context(), bootstrap, configKeyEnv(key))
	if err != nil {
		t.Fatalf("LoadRuntimeConfig() error = %v", err)
	}
	defer loaded.Data.Close()
	if loaded.AdminService == nil {
		t.Fatal("admin config service is nil")
	}
	expectedAuthKey, err := config.DeriveAdminAuthKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(loaded.AdminAuthKey, expectedAuthKey) {
		t.Fatal("admin auth key was not derived from BUIBUI_CONFIG_KEY")
	}
}

func TestLoadRuntimeConfigDBModeUsesActiveRevision(t *testing.T) {
	workspace := t.TempDir()
	key := configTestKey()
	revisionID := importActiveRuntime(t, workspace, key, testRuntimeConfig(workspace, "db-agent"))
	path := writeBootstrapDBConfig(t, workspace)
	bootstrap, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadRuntimeConfig(t.Context(), bootstrap, configKeyEnv(key))
	if err != nil {
		t.Fatalf("LoadRuntimeConfig() error = %v", err)
	}
	defer loaded.Data.Close()

	if loaded.Source != config.RuntimeConfigSourceDB {
		t.Fatalf("source = %q", loaded.Source)
	}
	if loaded.RunningRevision != revisionID {
		t.Fatalf("running revision = %d, want %d", loaded.RunningRevision, revisionID)
	}
	if loaded.SchemaVersion != config.ConfigSchemaVersion {
		t.Fatalf("schema version = %d", loaded.SchemaVersion)
	}
	if len(loaded.Config.Agents) != 1 || loaded.Config.Agents[0].Name != "db-agent" {
		t.Fatalf("runtime agents = %#v", loaded.Config.Agents)
	}
}

func TestLoadRuntimeConfigDBModeRequiresActiveRevisionAndKey(t *testing.T) {
	workspace := t.TempDir()
	path := writeBootstrapDBConfig(t, workspace)
	bootstrap, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := LoadRuntimeConfig(t.Context(), bootstrap, configKeyEnv(configTestKey())); !errors.Is(err, db.ErrConfigActiveNotFound) {
		t.Fatalf("missing active error = %v, want ErrConfigActiveNotFound", err)
	}

	key := configTestKey()
	importActiveRuntime(t, workspace, key, testRuntimeConfig(workspace, "db-agent"))
	if _, err := LoadRuntimeConfig(t.Context(), bootstrap, func(string) string { return "" }); !errors.Is(err, config.ErrConfigKeyMissing) {
		t.Fatalf("missing key error = %v, want ErrConfigKeyMissing", err)
	}
}

func TestLoadRuntimeConfigDBModeRejectsCorruptPayload(t *testing.T) {
	workspace := t.TempDir()
	key := configTestKey()
	revisionID := importActiveRuntime(t, workspace, key, testRuntimeConfig(workspace, "db-agent"))
	storage, err := db.NewSQLiteStorage(filepath.Join(workspace, "buibui.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	if err := storage.GetDB().Model(&db.ConfigRevision{}).
		Where("id = ?", revisionID).
		Update("payload", "v1:corrupt").Error; err != nil {
		data.Close()
		t.Fatal(err)
	}
	data.Close()

	bootstrap, err := config.Load(writeBootstrapDBConfig(t, workspace))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRuntimeConfig(t.Context(), bootstrap, configKeyEnv(key)); !errors.Is(err, config.ErrConfigDecrypt) {
		t.Fatalf("corrupt payload error = %v, want ErrConfigDecrypt", err)
	}
}

func TestLoadRuntimeConfigDBModeRejectsInvalidRuntime(t *testing.T) {
	workspace := t.TempDir()
	key := configTestKey()
	plaintext := []byte(`{
		"providers": {
			"openai": {"provider": "openai", "default_model": "gpt-5"}
		},
		"agents": [{
			"name": "main",
			"provider": "missing"
		}]
	}`)
	payload, err := config.EncryptPayload(key, plaintext)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(plaintext)
	storage, err := db.NewSQLiteStorage(filepath.Join(workspace, "buibui.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	revision := &db.ConfigRevision{
		SchemaVersion: config.ConfigSchemaVersion,
		Payload:       payload,
		Checksum:      hex.EncodeToString(sum[:]),
		CreatedBy:     config.AdminActor,
	}
	if err := data.Config().CreateRevision(t.Context(), revision, db.ConfigActionImport, config.AdminActor, ""); err != nil {
		data.Close()
		t.Fatal(err)
	}
	if _, err := data.Config().Activate(t.Context(), revision.ID, config.AdminActor, ""); err != nil {
		data.Close()
		t.Fatal(err)
	}
	data.Close()

	bootstrap, err := config.Load(writeBootstrapDBConfig(t, workspace))
	if err != nil {
		t.Fatal(err)
	}
	_, err = LoadRuntimeConfig(t.Context(), bootstrap, configKeyEnv(key))
	var validationErr *config.ValidationError
	if !errors.As(err, &validationErr) || validationErr.Path != "agents[0].provider" {
		t.Fatalf("invalid runtime error = %v, want agents[0].provider", err)
	}
}

func TestLogLoadedRuntimeConfigIncludesVersionState(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	t.Cleanup(func() {
		slog.SetDefault(previous)
	})

	LogLoadedRuntimeConfig(&LoadedRuntimeConfig{
		Source:          config.RuntimeConfigSourceDB,
		SchemaVersion:   1,
		RunningRevision: 42,
	})
	logged := output.String()
	for _, expected := range []string{"source=db", "schema_version=1", "running_revision=42"} {
		if !strings.Contains(logged, expected) {
			t.Fatalf("startup log %q does not contain %q", logged, expected)
		}
	}
}

func importActiveRuntime(t *testing.T, workspace string, key []byte, runtime *config.RuntimeConfig) uint64 {
	t.Helper()
	storage, err := db.NewSQLiteStorage(filepath.Join(workspace, "buibui.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	defer data.Close()
	service, err := config.NewService(data.Config(), key, workspace)
	if err != nil {
		t.Fatal(err)
	}
	revisionID, err := service.Import(t.Context(), runtime, "startup test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Activate(t.Context(), revisionID, "startup test"); err != nil {
		t.Fatal(err)
	}
	return revisionID
}

func testRuntimeConfig(workspace, agentName string) *config.RuntimeConfig {
	return &config.RuntimeConfig{
		ManagerConfig: config.ManagerConfig{
			Workspace: workspace,
			Provider:  "openai",
			Providers: map[string]*config.ProviderConfig{
				"openai": {
					Provider:     "openai",
					DefaultModel: "gpt-5",
				},
			},
			Agents: []*config.AgentConfig{{
				Name:         agentName,
				ProviderName: "openai",
			}},
		},
	}
}

func writeFileRuntimeConfig(t *testing.T, workspace, agentName string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "buibui.json")
	content := fmt.Sprintf(`{
		"workspace": %q,
		"providers": {
			"openai": {"provider": "openai", "default_model": "gpt-5"}
		},
		"agents": [{
			"name": %q,
			"provider": "openai"
		}]
	}`, workspace, agentName)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFileRuntimeConfigWithAdmin(t *testing.T, workspace string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "admin.json")
	content := fmt.Sprintf(`{
		"workspace": %q,
		"admin_api": {
			"enabled": true,
			"host": "127.0.0.1",
			"port": 19091
		},
		"providers": {
			"openai": {"provider": "openai", "default_model": "gpt-5"}
		},
		"agents": [{
			"name": "file-agent",
			"provider": "openai"
		}]
	}`, workspace)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeBootstrapDBConfig(t *testing.T, workspace string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bootstrap.json")
	content := fmt.Sprintf(`{
		"workspace": %q,
		"runtime_config_source": "db",
		"agents": [{
			"name": "invalid-file-agent"
		}]
	}`, workspace)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func configTestKey() []byte {
	return []byte("0123456789abcdef0123456789abcdef")
}

func configKeyEnv(key []byte) func(string) string {
	encoded := base64.StdEncoding.EncodeToString(key)
	return func(name string) string {
		if name == config.ConfigKeyEnv {
			return encoded
		}
		return ""
	}
}
