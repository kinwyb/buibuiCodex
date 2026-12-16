package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

//go:embed twin-runner.default.json
var defaultConfigJSON []byte

// Config 是 twin-runner 的独立启动配置。
type Config struct {
	Listen                 string   `json:"listen"`
	Secret                 string   `json:"secret"`
	FrontendBaseURL        string   `json:"frontend_base_url"`
	APIBaseURL             string   `json:"api_base_url"`
	AgentWSURL             string   `json:"agent_ws_url"`
	BrowserPath            string   `json:"browser_path"`
	MaxPages               int      `json:"max_pages"`
	MaxPageLifetimeMinutes int      `json:"max_page_lifetime_minutes"`
	IdleCloseMinutes       int      `json:"idle_close_minutes"`
	Viewport               string   `json:"viewport"`
	Locale                 string   `json:"locale"`
	Timezone               string   `json:"timezone"`
	ChromiumFlags          []string `json:"chromium_flags"`
}

// DefaultConfig 返回内嵌 twin-runner.default.json 定义的服务默认配置。
func DefaultConfig() Config {
	var cfg Config
	if err := json.Unmarshal(defaultConfigJSON, &cfg); err != nil {
		panic(fmt.Sprintf("解析内嵌 twin-runner.default.json 失败: %v", err))
	}
	return cfg
}

// LoadConfig 按默认值、JSON 文件、环境变量的顺序加载并校验配置。
func LoadConfig(path string, lookupEnv func(string) (string, bool)) (Config, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	cfg := DefaultConfig()
	if path != "" {
		data, err := os.ReadFile(path)
		switch {
		case err == nil:
			defaultFlags := append([]string(nil), cfg.ChromiumFlags...)
			if err := json.Unmarshal(data, &cfg); err != nil {
				return Config{}, fmt.Errorf("解析配置文件 %s: %w", path, err)
			}
			if cfg.ChromiumFlags == nil {
				cfg.ChromiumFlags = defaultFlags
			}
		case errors.Is(err, os.ErrNotExist):
		default:
			return Config{}, fmt.Errorf("读取配置文件 %s: %w", path, err)
		}
	}

	overrides := []struct {
		name string
		dst  *string
	}{
		{"TWIN_RUNNER_LISTEN", &cfg.Listen},
		{"TWIN_RUNNER_SECRET", &cfg.Secret},
		{"TWIN_RUNNER_FRONTEND_BASE_URL", &cfg.FrontendBaseURL},
		{"TWIN_RUNNER_API_BASE_URL", &cfg.APIBaseURL},
		{"TWIN_RUNNER_AGENT_WS_URL", &cfg.AgentWSURL},
	}
	for _, item := range overrides {
		if value, ok := lookupEnv(item.name); ok {
			*item.dst = value
		}
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate 校验启动必需的配置项并补齐空字符串默认值。
func (c *Config) Validate() error {
	defaults := DefaultConfig()
	if strings.TrimSpace(c.Listen) == "" {
		c.Listen = defaults.Listen
	}
	if strings.TrimSpace(c.Secret) == "" {
		return errors.New("secret is required")
	}

	baseURL := strings.TrimSpace(c.FrontendBaseURL)
	if baseURL == "" {
		return errors.New("frontend_base_url is required")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return errors.New("frontend_base_url must be an absolute http(s) URL")
	}
	c.FrontendBaseURL = baseURL

	if c.MaxPages <= 0 {
		return errors.New("max_pages must be greater than 0")
	}
	if strings.TrimSpace(c.Viewport) == "" {
		c.Viewport = defaults.Viewport
	}
	if _, _, err := parseViewport(c.Viewport); err != nil {
		return err
	}
	if strings.TrimSpace(c.Locale) == "" {
		c.Locale = defaults.Locale
	}
	if strings.TrimSpace(c.Timezone) == "" {
		c.Timezone = defaults.Timezone
	}
	return nil
}

func parseViewport(viewport string) (int, int, error) {
	parts := strings.SplitN(strings.ToLower(strings.TrimSpace(viewport)), "x", 2)
	if len(parts) != 2 {
		return 0, 0, errors.New("viewport must be WIDTHxHEIGHT")
	}
	width, widthErr := strconv.Atoi(parts[0])
	height, heightErr := strconv.Atoi(parts[1])
	if widthErr != nil || heightErr != nil || width <= 0 || height <= 0 {
		return 0, 0, errors.New("viewport must be WIDTHxHEIGHT")
	}
	return width, height, nil
}

func (c Config) frontendURL() string {
	return strings.TrimRight(strings.TrimSpace(c.FrontendBaseURL), "/") + "/"
}
