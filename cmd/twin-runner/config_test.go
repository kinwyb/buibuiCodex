package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Listen != "0.0.0.0:8770" {
		t.Fatalf("Listen = %q, want %q", cfg.Listen, "0.0.0.0:8770")
	}
	if cfg.MaxPages != 8 || cfg.MaxPageLifetimeMinutes != 240 {
		t.Fatalf("capacity defaults = %d/%d", cfg.MaxPages, cfg.MaxPageLifetimeMinutes)
	}
	if cfg.IdleCloseMinutes != 10 {
		t.Fatalf("IdleCloseMinutes = %d, want 10", cfg.IdleCloseMinutes)
	}
	if cfg.Viewport != "1440x900" || cfg.Locale != "zh-CN" || cfg.Timezone != "Asia/Shanghai" {
		t.Fatalf("page defaults = %q/%q/%q", cfg.Viewport, cfg.Locale, cfg.Timezone)
	}
	if len(cfg.ChromiumFlags) != 5 {
		t.Fatalf("ChromiumFlags len = %d, want 5", len(cfg.ChromiumFlags))
	}
	// 默认配置不能内置 secret / 前端地址，必须由本地配置或环境变量提供。
	if cfg.Secret != "" || cfg.FrontendBaseURL != "" {
		t.Fatalf("默认配置不应包含 secret/frontend_base_url: %+v", cfg)
	}
}

func TestLoadConfigFileAndEnvOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "twin-runner.json")
	content := `{
  "listen": "127.0.0.1:9999",
  "secret": "file-secret",
  "frontend_base_url": "http://file.example/",
  "max_pages": 3,
  "chromium_flags": ["--no-sandbox"]
}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	env := mapLookup(map[string]string{
		"TWIN_RUNNER_LISTEN":            "127.0.0.1:8771",
		"TWIN_RUNNER_SECRET":            "env-secret",
		"TWIN_RUNNER_FRONTEND_BASE_URL": "https://frontend.example/base",
		"TWIN_RUNNER_API_BASE_URL":      "https://api.example",
		"TWIN_RUNNER_AGENT_WS_URL":      "wss://agent.example/ws",
	})
	cfg, err := LoadConfig(path, env)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:8771" || cfg.Secret != "env-secret" {
		t.Fatalf("env listen/secret not applied: %+v", cfg)
	}
	if cfg.FrontendBaseURL != "https://frontend.example/base" {
		t.Fatalf("FrontendBaseURL = %q", cfg.FrontendBaseURL)
	}
	if cfg.APIBaseURL != "https://api.example" || cfg.AgentWSURL != "wss://agent.example/ws" {
		t.Fatalf("settings urls = %q / %q", cfg.APIBaseURL, cfg.AgentWSURL)
	}
	if cfg.MaxPages != 3 {
		t.Fatalf("MaxPages = %d, want 3 from file", cfg.MaxPages)
	}
	if len(cfg.ChromiumFlags) != 1 || cfg.ChromiumFlags[0] != "--no-sandbox" {
		t.Fatalf("ChromiumFlags = %#v", cfg.ChromiumFlags)
	}
	if cfg.Viewport != "1440x900" {
		t.Fatalf("Viewport = %q, want default retained", cfg.Viewport)
	}
}

func TestLoadConfigAllowsMissingFileWithEnvOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	cfg, err := LoadConfig(path, mapLookup(map[string]string{
		"TWIN_RUNNER_SECRET":            "env-secret",
		"TWIN_RUNNER_FRONTEND_BASE_URL": "http://frontend.example",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Secret != "env-secret" || cfg.MaxPages != 8 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestConfigRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name    string
		content string
		env     map[string]string
		want    string
	}{
		{
			name: "missing secret",
			env:  map[string]string{"TWIN_RUNNER_FRONTEND_BASE_URL": "http://frontend.example"},
			want: "secret is required",
		},
		{
			name: "missing frontend",
			env:  map[string]string{"TWIN_RUNNER_SECRET": "secret"},
			want: "frontend_base_url is required",
		},
		{
			name: "invalid frontend",
			env: map[string]string{
				"TWIN_RUNNER_SECRET":            "secret",
				"TWIN_RUNNER_FRONTEND_BASE_URL": "not-a-url",
			},
			want: "frontend_base_url",
		},
		{
			name:    "invalid max pages",
			content: `{"secret":"secret","frontend_base_url":"http://frontend.example","max_pages":0}`,
			want:    "max_pages",
		},
		{
			name:    "invalid viewport",
			content: `{"secret":"secret","frontend_base_url":"http://frontend.example","max_pages":1,"viewport":"wide"}`,
			want:    "viewport",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := ""
			if tt.content != "" {
				path = filepath.Join(t.TempDir(), "config.json")
				if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := LoadConfig(path, mapLookup(tt.env))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("LoadConfig error = %v, want contains %q", err, tt.want)
			}
		})
	}
}

func TestLoadConfigRejectsMalformedJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"secret":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path, mapLookup(nil)); err == nil {
		t.Fatal("expected malformed JSON error")
	}
}

func TestRunFailsFastWhenRequiredConfigMissing(t *testing.T) {
	missingPath := filepath.Join(t.TempDir(), "missing.json")
	if err := run([]string{"-config", missingPath}, mapLookup(nil), discardLogger()); err == nil ||
		!strings.Contains(err.Error(), "secret is required") {
		t.Fatalf("run error = %v, want missing secret", err)
	}
	if err := run([]string{"-config", missingPath}, mapLookup(map[string]string{
		"TWIN_RUNNER_SECRET": "secret",
	}), discardLogger()); err == nil || !strings.Contains(err.Error(), "frontend_base_url is required") {
		t.Fatalf("run error = %v, want missing frontend_base_url", err)
	}
}
