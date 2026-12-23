package credentials

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFileStoreSaveLoadClear(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "buibui-local-agent", "credentials.json"))

	if _, err := store.Load(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("空存储 Load error = %v, want ErrNotFound", err)
	}

	want := Credential{BaseURL: "http://127.0.0.1:8765", UserID: "E001", Token: "tk-1", ExpiresAt: 123}
	if err := store.Save(want); err != nil {
		t.Fatalf("Save error = %v", err)
	}
	info, err := os.Stat(store.path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("凭证文件权限 = %o, want 600", info.Mode().Perm())
	}
	got, err := store.Load()
	if err != nil || got != want {
		t.Fatalf("Load = %+v err=%v, want %+v", got, err, want)
	}

	if err := store.Clear(); err != nil {
		t.Fatalf("Clear error = %v", err)
	}
	if _, err := store.Load(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Clear 后 Load error = %v, want ErrNotFound", err)
	}
	if err := store.Clear(); err != nil {
		t.Fatalf("重复 Clear error = %v", err)
	}
}
