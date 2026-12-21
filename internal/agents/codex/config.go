package codex

// AgentConfig agent 配置
type AgentConfig struct {
	Name         string                `json:"name"`
	Description  string                `json:"description"` // Agent 描述
	ProviderName string                `json:"provider"`
	Model        string                `json:"model"`
	Mcp          []string              `json:"mcp,omitempty"` //mcp配置
	MCPProvider  map[string]*MCPConfig `json:"mcp_provider,omitempty"`
	DockerImage  string                `json:"docker_image"`
	EnableMemory bool                  `json:"enable_memory"`
	WorkSpace    string                `json:"-"` //agent工作区
	Provider     *ProviderConfig       `json:"-"` //供应商配置
	SkillDir     string                `json:"-"`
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
