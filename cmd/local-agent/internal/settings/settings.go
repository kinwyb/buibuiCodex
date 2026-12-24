// Package settings 保存本机 app 的 Agent 配置（profile、默认 profile、数字分身 profile）。
package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DriverCodex 本机 codex 执行后端
	DriverCodex      = "codex"
	defaultProfileID = "codex"
)

// Profile 一个本机 agent profile（当前 driver 仅 codex）。
type Profile struct {
	ID      string `json:"id"`      // 连接内唯一标识（字母/数字/下划线/短横线）
	Name    string `json:"name"`    // 展示名
	Driver  string `json:"driver"`  // 执行后端：codex（后续可扩展 claude 等）
	Enabled bool   `json:"enabled"` // 是否参与连接
	Model   string `json:"model,omitempty"`
	// CodexBin codex 可执行文件路径，为空时用 "codex"
	CodexBin string `json:"codexBin,omitempty"`
	// WorkDir 本机工作目录（agent 读写本地文件的根）；为空时用用户 home
	WorkDir string `json:"workDir,omitempty"`
	// SkillDir 可选：额外技能根目录（每个子目录一个技能，内含 SKILL.md）
	SkillDir string `json:"skillDir,omitempty"`
	// Description 传给执行后端的说明（codex 作为 baseInstructions）
	Description string `json:"description,omitempty"`
	// Env 追加给子进程的环境变量（如供应商 key 的环境变量）
	Env map[string]string `json:"env,omitempty"`
}

// Settings 本机 app 的 Agent 配置。
type Settings struct {
	DefaultProfile string `json:"defaultProfile"`
	TwinProfile    string `json:"twinProfile,omitempty"`
	// RunnerEnabled 连接级数字分身开关：开启后本机 runner 可在无 Web 执行器时拉起页面
	RunnerEnabled bool `json:"runnerEnabled"`
	// FrontendURL 数字分身前端（bodaWay）地址；启用数字分身时必填
	FrontendURL string `json:"frontendUrl,omitempty"`
	// ShowWindow runner 打开的页面是否显示浏览器窗口；默认无头
	ShowWindow bool `json:"showWindow,omitempty"`
	// BrowserPath 可选：Chrome/Chromium 可执行文件路径；为空自动查找
	BrowserPath string    `json:"browserPath,omitempty"`
	Profiles    []Profile `json:"profiles"`
}

// Store 配置读写接口。
type Store interface {
	Load() (Settings, error)
	Save(Settings) error
}

// Defaults 返回首次启动的默认配置：一个启用的本机 codex profile，工作目录为用户 home。
func Defaults() Settings {
	return Settings{
		DefaultProfile: defaultProfileID,
		Profiles: []Profile{{
			ID:       defaultProfileID,
			Name:     "本机 Codex",
			Driver:   DriverCodex,
			Enabled:  true,
			CodexBin: "codex",
			WorkDir:  homeDir(),
		}},
	}
}

// Normalize 补齐默认值并过滤无效项：保证至少有一个 profile，默认/数字分身 profile 指向存在的项。
func (s Settings) Normalize() Settings {
	out := Settings{
		DefaultProfile: strings.TrimSpace(s.DefaultProfile),
		TwinProfile:    strings.TrimSpace(s.TwinProfile),
		RunnerEnabled:  s.RunnerEnabled,
		FrontendURL:    strings.TrimSpace(s.FrontendURL),
		ShowWindow:     s.ShowWindow,
		BrowserPath:    strings.TrimSpace(s.BrowserPath),
	}
	seen := make(map[string]struct{}, len(s.Profiles))
	for _, p := range s.Profiles {
		p.ID = strings.TrimSpace(p.ID)
		if !validID(p.ID) {
			continue
		}
		if _, dup := seen[p.ID]; dup {
			continue
		}
		seen[p.ID] = struct{}{}
		if strings.TrimSpace(p.Driver) == "" {
			p.Driver = DriverCodex
		}
		if strings.TrimSpace(p.Name) == "" {
			p.Name = p.ID
		}
		if strings.TrimSpace(p.CodexBin) == "" {
			p.CodexBin = "codex"
		}
		if strings.TrimSpace(p.WorkDir) == "" {
			p.WorkDir = homeDir()
		}
		p.SkillDir = strings.TrimSpace(p.SkillDir)
		out.Profiles = append(out.Profiles, p)
	}
	if len(out.Profiles) == 0 {
		out.Profiles = Defaults().Profiles
	}
	if _, ok := seen[out.DefaultProfile]; !ok {
		out.DefaultProfile = out.Profiles[0].ID
	}
	if out.TwinProfile != "" {
		if _, ok := seen[out.TwinProfile]; !ok {
			out.TwinProfile = ""
		}
	}
	if !out.RunnerEnabled {
		out.TwinProfile = ""
	}
	return out
}

// ProfileByID 返回指定 profile；不存在返回 false。
func (s Settings) ProfileByID(id string) (Profile, bool) {
	for _, p := range s.Profiles {
		if p.ID == id {
			return p, true
		}
	}
	return Profile{}, false
}

func validID(id string) bool {
	if id == "" || len(id) > 32 {
		return false
	}
	for _, ch := range id {
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', ch == '_', ch == '-':
		default:
			return false
		}
	}
	return true
}

func homeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// FileStore 以 JSON 文件保存配置（用户配置目录，0600）。
type FileStore struct {
	path string
}

// NewFileStore 创建文件配置存储。
func NewFileStore(path string) *FileStore {
	return &FileStore{path: path}
}

// DefaultPath 默认配置路径：<用户配置目录>/buibui-local-agent/settings.json。
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "buibui-local-agent", "settings.json"), nil
}

// Load 读取配置；文件不存在时返回默认配置。
func (s *FileStore) Load() (Settings, error) {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Defaults(), nil
		}
		return Settings{}, err
	}
	var cfg Settings
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Settings{}, err
	}
	return cfg.Normalize(), nil
}

// Save 规范化后写入配置文件。
func (s *FileStore) Save(cfg Settings) error {
	cfg = cfg.Normalize()
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
