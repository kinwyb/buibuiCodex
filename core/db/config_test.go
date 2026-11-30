package db

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"
)

func TestConfigStorageCreatesImmutableRevisionsAndAudit(t *testing.T) {
	store, gdb := openTestConfigStore(t)
	ctx := t.Context()

	first := &ConfigRevision{
		SchemaVersion: 1,
		Payload:       "v1:first",
		Checksum:      strings.Repeat("a", 64),
		Note:          "initial import",
		CreatedBy:     "admin-key",
	}
	if err := store.CreateRevision(ctx, first, ConfigActionImport, "admin-key", first.Note); err != nil {
		t.Fatalf("CreateRevision() error = %v", err)
	}
	if first.ID == 0 {
		t.Fatal("CreateRevision() did not assign ID")
	}
	if _, err := store.GetActive(ctx); !errors.Is(err, ErrConfigActiveNotFound) {
		t.Fatalf("GetActive() error = %v, want ErrConfigActiveNotFound", err)
	}

	previous, err := store.Activate(ctx, first.ID, "admin-key", "activate initial")
	if err != nil {
		t.Fatalf("Activate() error = %v", err)
	}
	if previous != 0 {
		t.Fatalf("previous revision = %d, want 0", previous)
	}
	active, err := store.GetActive(ctx)
	if err != nil {
		t.Fatalf("GetActive() error = %v", err)
	}
	if active.RevisionID != first.ID || active.ActivatedBy != "admin-key" {
		t.Fatalf("active = %#v", active)
	}

	second := &ConfigRevision{
		SchemaVersion: 1,
		Payload:       "v1:second",
		Checksum:      strings.Repeat("b", 64),
		Note:          "second import",
		CreatedBy:     "admin-key",
	}
	if err := store.CreateRevision(ctx, second, ConfigActionImport, "admin-key", second.Note); err != nil {
		t.Fatalf("CreateRevision(second) error = %v", err)
	}
	previous, err = store.Activate(ctx, second.ID, "admin-key", "activate second")
	if err != nil {
		t.Fatalf("Activate(second) error = %v", err)
	}
	if previous != first.ID {
		t.Fatalf("previous revision = %d, want %d", previous, first.ID)
	}
	active, err = store.GetActive(ctx)
	if err != nil {
		t.Fatalf("GetActive(second) error = %v", err)
	}
	if active.RevisionID != second.ID {
		t.Fatalf("active revision = %d, want %d", active.RevisionID, second.ID)
	}

	revisions, err := store.ListRevisions(ctx)
	if err != nil {
		t.Fatalf("ListRevisions() error = %v", err)
	}
	if len(revisions) != 2 || revisions[0].ID != second.ID || revisions[1].ID != first.ID {
		t.Fatalf("revisions = %#v", revisions)
	}
	audits, err := store.ListAudit(ctx, 0)
	if err != nil {
		t.Fatalf("ListAudit() error = %v", err)
	}
	if len(audits) != 4 {
		t.Fatalf("audit count = %d, want 4", len(audits))
	}
	if audits[3].Action != ConfigActionActivate || audits[3].PreviousRevisionID == nil ||
		*audits[3].PreviousRevisionID != first.ID {
		t.Fatalf("activation audit = %#v", audits[3])
	}

	for _, table := range []string{"config_revision", "config_active", "config_audit"} {
		if !gdb.Migrator().HasTable(table) {
			t.Fatalf("table %s was not created", table)
		}
	}
}

func TestConfigStorageListRevisionsOmitsPayload(t *testing.T) {
	store, _ := openTestConfigStore(t)
	revision := createTestRevision(t, store, "summary only")

	revisions, err := store.ListRevisions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 1 ||
		revisions[0].ID != revision.ID ||
		revisions[0].Note != "summary only" ||
		revisions[0].Payload != "" {
		t.Fatalf("revisions = %#v", revisions)
	}
}

func TestConfigStorageRejectsMissingRevision(t *testing.T) {
	store, _ := openTestConfigStore(t)
	ctx := t.Context()

	if _, err := store.GetRevision(ctx, 999); !errors.Is(err, ErrConfigRevisionNotFound) {
		t.Fatalf("GetRevision() error = %v, want ErrConfigRevisionNotFound", err)
	}
	if _, err := store.Activate(ctx, 999, "admin-key", ""); !errors.Is(err, ErrConfigRevisionNotFound) {
		t.Fatalf("Activate() error = %v, want ErrConfigRevisionNotFound", err)
	}
}

func TestConfigStorageActivateIfActiveRejectsStaleRevision(t *testing.T) {
	store, _ := openTestConfigStore(t)
	ctx := t.Context()
	activator := store.(IConfigActivator)
	first := createTestRevision(t, store, "first")
	second := createTestRevision(t, store, "second")

	if _, err := activator.ActivateIfActive(ctx, first.ID, 0, "admin-key", "initial"); err != nil {
		t.Fatalf("ActivateIfActive(initial) error = %v", err)
	}
	previous, err := activator.ActivateIfActive(ctx, second.ID, first.ID, "admin-key", "second")
	if err != nil {
		t.Fatalf("ActivateIfActive(second) error = %v", err)
	}
	if previous != first.ID {
		t.Fatalf("previous revision = %d, want %d", previous, first.ID)
	}

	third := createTestRevision(t, store, "third")
	if _, err := activator.ActivateIfActive(ctx, third.ID, first.ID, "admin-key", "stale"); !errors.Is(
		err,
		ErrConfigVersionConflict,
	) {
		t.Fatalf("ActivateIfActive(stale) error = %v, want ErrConfigVersionConflict", err)
	}
	active, err := store.GetActive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if active.RevisionID != second.ID {
		t.Fatalf("active revision = %d, want %d", active.RevisionID, second.ID)
	}
}

func openTestConfigStore(t *testing.T) (IConfig, *gorm.DB) {
	t.Helper()
	storage, err := NewSQLiteStorage(filepath.Join(t.TempDir(), "config.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := NewData(storage)
	t.Cleanup(data.Close)
	return data.Config(), storage.GetDB()
}

func createTestRevision(t *testing.T, store IConfig, note string) *ConfigRevision {
	t.Helper()
	revision := &ConfigRevision{
		SchemaVersion: 1,
		Payload:       "v1:" + note,
		Checksum:      strings.Repeat("a", 64),
		Note:          note,
		CreatedBy:     "admin-key",
	}
	if err := store.CreateRevision(
		t.Context(),
		revision,
		ConfigActionUpdate,
		"admin-key",
		note,
	); err != nil {
		t.Fatal(err)
	}
	return revision
}
