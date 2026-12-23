package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureWritesDigitalTwinSkill(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	root, err := Ensure(dir)
	if err != nil {
		t.Fatalf("Ensure error = %v", err)
	}
	if root != dir {
		t.Fatalf("root = %q, want %q", root, dir)
	}
	data, err := os.ReadFile(filepath.Join(dir, DigitalTwinResponseName, "SKILL.md"))
	if err != nil {
		t.Fatalf("读取内置技能失败: %v", err)
	}
	if !strings.Contains(string(data), "name: digital-twin-response") {
		t.Fatalf("内置技能内容不符:\n%s", data)
	}
}

// TestBundledSkillMatchesRepo 防止内置技能与仓库 skills/ 下的源文件漂移。
func TestBundledSkillMatchesRepo(t *testing.T) {
	bundled, err := os.ReadFile(filepath.Join(DigitalTwinResponseName, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "skills", DigitalTwinResponseName, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(bundled) != string(source) {
		t.Fatal("cmd/local-agent 内置 digital-twin-response/SKILL.md 与仓库 skills/ 下源文件不一致")
	}
}
