package config

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/db"
)

type testServiceBackend struct {
	service   *Service
	store     db.IConfig
	storage   db.IStorage
	workspace string
	key       []byte
}

func TestServiceImportEncryptsValidatedRuntime(t *testing.T) {
	backend := openTestService(t)
	runtime := validRuntimeConfig(backend.workspace)
	runtime.Providers["openai"].APIKey = "sk-database-secret"
	account := runtime.Channels.WxCom.Accounts["work"]
	account.Secret = "wxcom-database-secret"
	runtime.Channels.WxCom.Accounts["work"] = account

	revisionID, err := backend.service.Import(t.Context(), runtime, "initial import")
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	revision, err := backend.store.GetRevision(t.Context(), revisionID)
	if err != nil {
		t.Fatalf("GetRevision() error = %v", err)
	}
	if !strings.HasPrefix(revision.Payload, "v1:") {
		t.Fatalf("payload = %q", revision.Payload)
	}
	if strings.Contains(revision.Payload, "sk-database-secret") ||
		strings.Contains(revision.Payload, "wxcom-database-secret") {
		t.Fatal("encrypted database payload contains secret plaintext")
	}
	if len(revision.Checksum) != 64 {
		t.Fatalf("checksum length = %d", len(revision.Checksum))
	}
	if _, err := backend.store.GetActive(t.Context()); !errors.Is(err, db.ErrConfigActiveNotFound) {
		t.Fatalf("GetActive() error = %v, want ErrConfigActiveNotFound", err)
	}

	loaded, err := backend.service.Load(t.Context(), revisionID)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, runtime) {
		t.Fatalf("loaded runtime differs from input\nloaded=%#v\ninput=%#v", loaded, runtime)
	}
}

func TestServiceImportRejectsInvalidRuntimeWithoutRevision(t *testing.T) {
	backend := openTestService(t)
	runtime := validRuntimeConfig(backend.workspace)
	runtime.Agents[0].ProviderName = "missing"

	if _, err := backend.service.Import(t.Context(), runtime, "invalid"); err == nil {
		t.Fatal("Import() error = nil")
	}
	revisions, err := backend.service.ListRevisions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 0 {
		t.Fatalf("invalid runtime created revisions: %#v", revisions)
	}
}

func TestServiceRejectsCorruptPayloadChecksumAndSchema(t *testing.T) {
	backend := openTestService(t)
	gdb := backend.storage.GetDB()

	decryptRevision, err := backend.service.Import(t.Context(), validRuntimeConfig(backend.workspace), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gdb.Model(&db.ConfigRevision{}).
		Where("id = ?", decryptRevision).
		Update("payload", "v1:broken").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := backend.service.Load(t.Context(), decryptRevision); !errors.Is(err, ErrConfigDecrypt) {
		t.Fatalf("Load(corrupt) error = %v, want ErrConfigDecrypt", err)
	}

	checksumRevision, err := backend.service.Import(t.Context(), validRuntimeConfig(backend.workspace), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gdb.Model(&db.ConfigRevision{}).
		Where("id = ?", checksumRevision).
		Update("checksum", strings.Repeat("0", 64)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := backend.service.Load(t.Context(), checksumRevision); !errors.Is(err, ErrConfigChecksum) {
		t.Fatalf("Load(checksum) error = %v, want ErrConfigChecksum", err)
	}

	schemaRevision, err := backend.service.Import(t.Context(), validRuntimeConfig(backend.workspace), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gdb.Model(&db.ConfigRevision{}).
		Where("id = ?", schemaRevision).
		Update("schema_version", 99).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := backend.service.Load(t.Context(), schemaRevision); !errors.Is(err, ErrConfigSchemaVersion) {
		t.Fatalf("Load(schema) error = %v, want ErrConfigSchemaVersion", err)
	}
}

func TestServiceActivateValidatesAndLoadsActiveRevision(t *testing.T) {
	backend := openTestService(t)
	revisionID, err := backend.service.Import(t.Context(), validRuntimeConfig(backend.workspace), "activate")
	if err != nil {
		t.Fatal(err)
	}
	previous, err := backend.service.Activate(t.Context(), revisionID, "activate")
	if err != nil {
		t.Fatalf("Activate() error = %v", err)
	}
	if previous != 0 {
		t.Fatalf("previous revision = %d, want 0", previous)
	}
	activeID, runtime, err := backend.service.LoadActive(t.Context())
	if err != nil {
		t.Fatalf("LoadActive() error = %v", err)
	}
	if activeID != revisionID || runtime.Agents[0].Name != "main" {
		t.Fatalf("active revision = %d, runtime = %#v", activeID, runtime)
	}
}

func openTestService(t *testing.T) testServiceBackend {
	t.Helper()
	workspace := t.TempDir()
	storage, err := db.NewSQLiteStorage(filepath.Join(workspace, "config.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	t.Cleanup(data.Close)
	key := []byte("0123456789abcdef0123456789abcdef")
	service, err := NewService(data.Config(), key, workspace)
	if err != nil {
		t.Fatal(err)
	}
	return testServiceBackend{
		service:   service,
		store:     data.Config(),
		storage:   storage,
		workspace: workspace,
		key:       key,
	}
}
