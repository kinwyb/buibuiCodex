package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileStoreDefaultsAndRoundTrip(t *testing.T) {
	store := NewFileStore(filepath.Join(t.TempDir(), "buibui-local-agent", "settings.json"))

	cfg, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultProfile != "codex" || len(cfg.Profiles) != 1 ||
		cfg.Profiles[0].ID != "codex" || cfg.Profiles[0].Driver != "codex" ||
		!cfg.Profiles[0].Enabled || cfg.Profiles[0].CodexBin != "codex" {
		t.Fatalf("默认配置 = %+v", cfg)
	}

	want := Settings{
		DefaultProfile: "work",
		RunnerEnabled:  true,
		TwinProfile:    "work",
		Profiles: []Profile{
			{ID: "codex", Name: "本机 Codex", Driver: "codex", Enabled: true, CodexBin: "codex", WorkDir: "/tmp"},
			{ID: "work", Name: "工作 Codex", Driver: "codex", Enabled: true, Model: "gpt-5", CodexBin: "/usr/local/bin/codex", WorkDir: "/Users/me/work", SkillDir: "/Users/me/skills"},
		},
	}
	if err := store.Save(want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(store.path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("配置文件权限 = %o", info.Mode().Perm())
	}
	got, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.DefaultProfile != "work" || got.TwinProfile != "work" || !got.RunnerEnabled ||
		len(got.Profiles) != 2 || got.Profiles[1].Model != "gpt-5" || got.Profiles[1].SkillDir != "/Users/me/skills" {
		t.Fatalf("读取配置 = %+v", got)
	}
}

func TestSettingsNormalize(t *testing.T) {
	cfg := Settings{
		DefaultProfile: "missing",
		TwinProfile:    "missing",
		RunnerEnabled:  false,
		Profiles: []Profile{
			{ID: "bad id"},
			{ID: "codex", Driver: ""},
			{ID: "codex"},
			{ID: "claude", Name: "Claude", Driver: "claude", Enabled: true, SkillDir: "  /Users/me/skills  "},
		},
	}
	got := cfg.Normalize()
	if len(got.Profiles) != 2 || got.Profiles[0].Name != "codex" || got.Profiles[0].Driver != "codex" ||
		got.Profiles[1].SkillDir != "/Users/me/skills" {
		t.Fatalf("规范化 profiles = %+v", got.Profiles)
	}
	if got.DefaultProfile != "codex" || got.TwinProfile != "" || got.RunnerEnabled {
		t.Fatalf("规范化默认项 = %+v", got)
	}

	empty := Settings{}.Normalize()
	if len(empty.Profiles) != 1 || empty.DefaultProfile != "codex" {
		t.Fatalf("空配置应回填默认 profile: %+v", empty)
	}
}
