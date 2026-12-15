package config

import (
	"encoding/json"
	"fmt"
	"os"
)

type Config struct {
	RuntimeConfig
	BootstrapConfig
}

// RuntimeConfig 包含业务对象初始化所需的运行配置。
type RuntimeConfig struct {
	ManagerConfig
	Channels     *ChannelsConfig     `json:"channels"`
	WebSocket    *WebSocketConfig    `json:"websocket"`  // WebSocket 服务配置
	Delegation   *DelegationConfig   `json:"delegation"` // 数字分身总开关
	TwinRunner   *TwinRunnerConfig   `json:"twin_runner"`
	McpServer    *MCPServerConfig    `json:"mcp_server"`
	UserMappings []UserMappingConfig `json:"user_mappings,omitempty"`
}

type DBConfig struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Server   string `json:"server"`
	Database string `json:"database"`
}

// ProviderConfig 供应商配置
type ProviderConfig struct {
	Provider     string `json:"provider"` // 可选：openai,anthropic
	APIKey       string `json:"api_key"`
	APIBaseURL   string `json:"api_base_url"`
	DefaultModel string `json:"default_model"`
}

type MCPConfig struct {
	Name string `json:"name"`
	// Stdio 模式字段
	Enabled bool              `json:"enabled,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Auth    string            `json:"auth,omitempty"`
	// HTTP/SSE 模式字段
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"http_headers,omitempty"`
}

func (m *MCPConfig) merger(s *MCPConfig) {
	if s.Command != "" {
		m.Command = s.Command
	}
	if len(s.Args) > 0 {
		m.Args = s.Args
	}
	if s.Env != nil {
		m.Env = s.Env
	}
	if s.Auth != "" {
		m.Auth = s.Auth
	}
	if s.URL != "" {
		m.URL = s.URL
	}
	if s.Headers == nil {
		m.Headers = s.Headers
	}
}

// LogConfig 日志配置
type LogConfig struct {
	Level      string `json:"level"`       // 日志级别: debug, info, warn, error
	File       string `json:"file"`        // 日志文件路径（可选），为空则输出到 stdout
	MaxSize    int    `json:"max_size"`    // 单个日志文件最大大小（MB），默认 100
	MaxBackups int    `json:"max_backups"` // 保留的旧日志文件数量，默认 3
	Compress   bool   `json:"compress"`    // 是否压缩旧日志文件，默认 false
}

// Load 从指定路径加载配置文件
func Load(path string) (*Config, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var cfg Config
	if err := json.Unmarshal(content, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}
	cfg.BootstrapConfig.setDefaults()
	cfg.ManagerConfig.Workspace = cfg.BootstrapConfig.Workspace

	return &cfg, nil
}

// GetAgentName 获取默认agent名称
func (cfg *Config) GetAgentName() string {
	if cfg.Agent != "" {
		return cfg.Agent
	}
	if len(cfg.Agents) == 0 {
		return ""
	}
	return cfg.Agents[0].Name
}
