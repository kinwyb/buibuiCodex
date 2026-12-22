package files

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPathMapperNoop(t *testing.T) {
	pm := NewPathMapper(nil)
	if !pm.IsNoop() {
		t.Fatal("expected noop")
	}
	if got := pm.ToContainer("/any/path"); got != "/any/path" {
		t.Errorf("ToContainer noop: got %q", got)
	}
	if got := pm.ToHost("/any/path"); got != "/any/path" {
		t.Errorf("ToHost noop: got %q", got)
	}
}

func TestPathMapperEmptyConfig(t *testing.T) {
	pm := NewPathMapper(&PathMapConfig{})
	if !pm.IsNoop() {
		t.Fatal("expected noop for empty config")
	}
}

func TestPathMapperRoundTrip(t *testing.T) {
	pm := NewPathMapper(&PathMapConfig{
		Mappings: []PathMapping{
			{Host: "/srv/shared", Container: "/data"},
		},
	})

	original := "/srv/shared/20260901/abc123/report.xlsx"
	container := pm.ToContainer(original)
	back := pm.ToHost(container)
	if back != original {
		t.Errorf("round trip failed: %q -> %q -> %q", original, container, back)
	}
}

func TestPathMapperBasicMapping(t *testing.T) {
	pm := NewPathMapper(&PathMapConfig{
		Mappings: []PathMapping{
			{Host: "/home/user/data", Container: "/app/data"},
			{Host: "/home/user/workspace", Container: "/app/workspace"},
		},
	})
	if pm.IsNoop() {
		t.Fatal("should not be noop")
	}

	toContainer := map[string]string{
		"/home/user/data/file.txt":                "/app/data/file.txt",
		"/home/user/data/sub/dir/file.txt":        "/app/data/sub/dir/file.txt",
		"/home/user/workspace/agent/tmp/test.pdf": "/app/workspace/agent/tmp/test.pdf",
		"/unrelated/path/file.txt":                "/unrelated/path/file.txt",
	}
	for input, want := range toContainer {
		if got := pm.ToContainer(input); got != want {
			t.Errorf("ToContainer(%q) = %q, want %q", input, got, want)
		}
	}

	toHost := map[string]string{
		"/app/data/file.txt":                "/home/user/data/file.txt",
		"/app/data/sub/dir/file.txt":        "/home/user/data/sub/dir/file.txt",
		"/app/workspace/agent/tmp/test.pdf": "/home/user/workspace/agent/tmp/test.pdf",
		"/unrelated/path/file.txt":          "/unrelated/path/file.txt",
	}
	for input, want := range toHost {
		if got := pm.ToHost(input); got != want {
			t.Errorf("ToHost(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestPathMapperMoveFileToContainer(t *testing.T) {
	root := t.TempDir()
	hostTmp := filepath.Join(root, "tmp")
	srcDir := filepath.Join(root, "uploads")
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(srcDir, "a.png")
	if err := os.WriteFile(src, []byte("img"), 0644); err != nil {
		t.Fatal(err)
	}
	pm := NewPathMapper(&PathMapConfig{Mappings: []PathMapping{
		{Host: filepath.Join(root, "workspace"), Container: "/workspace"},
		{Host: hostTmp, Container: "/tmp"},
	}})

	got := pm.MoveFileToContainer(src, "/tmp")
	if got != "/tmp/a.png" {
		t.Fatalf("MoveFileToContainer = %q", got)
	}
	if _, err := os.Stat(filepath.Join(hostTmp, "a.png")); err != nil {
		t.Fatalf("目标文件不存在: %v", err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("源文件应被移走: %v", err)
	}
}

func TestPathMapperSkipInvalidMappings(t *testing.T) {
	pm := NewPathMapper(&PathMapConfig{Mappings: []PathMapping{
		{Host: "", Container: "/app/data"},
		{Host: "/home/user/data", Container: ""},
		{Host: "/home/user/valid", Container: "/ok"},
	}})
	if len(pm.mappings) != 1 {
		t.Errorf("expected 1 valid mapping, got %d", len(pm.mappings))
	}
}
