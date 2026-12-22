package agents

import (
	"fmt"
	"path/filepath"
	"slices"
)

// ManagerConfig 是 agents.Manager 的多 agent 配置及默认值来源。
// Workspace 由上层注入，agent 的工作区为 <Workspace>/<agent name>。
type ManagerConfig struct {
	Providers   map[string]*ProviderConfig `json:"providers"`
	Provider    string                     `json:"provider"`
	Agent       string                     `json:"agent"`
	Workspace   string                     `json:"-"`
	Agents      []*AgentConfig             `json:"agents"`
	MCP         []*MCPConfig               `json:"mcp"`
	DockerImage string                     `json:"docker_image"`
}

// GetAgent 获取指定名称的 agent 配置。
func (cfg *ManagerConfig) GetAgent(name string) *AgentConfig {
	for _, agent := range cfg.Agents {
		if agent != nil && agent.Name == name {
			return agent
		}
	}
	return nil
}

// ResolveAgentConfig 解析 agent 的最终配置：处理 provider / model 默认值继承、
// workspace 与 MCP 配置合并。返回的 AgentConfig 可直接交给具体 agent 实现。
func (cfg *ManagerConfig) ResolveAgentConfig(name string) (*AgentConfig, error) {
	agent := cfg.GetAgent(name)
	if agent == nil {
		return nil, fmt.Errorf("agent '%s' not found in config", name)
	}
	if cfg.Workspace == "" {
		return nil, fmt.Errorf("agent '%s': 未配置顶层 workspace", name)
	}
	workspace := filepath.Join(cfg.Workspace, agent.Name)

	providerName := agent.ProviderName
	if providerName == "" {
		providerName = cfg.Provider
	}
	if providerName == "" {
		return nil, fmt.Errorf("agent '%s': 未指定 provider，且没有默认 provider", name)
	}
	provider := cfg.Providers[providerName]
	if provider == nil {
		return nil, fmt.Errorf("agent '%s': provider '%s' 不存在", name, providerName)
	}

	model := agent.Model
	if model == "" {
		model = provider.DefaultModel
	}
	if model == "" {
		return nil, fmt.Errorf("agent '%s': 未指定 model，且 provider '%s' 没有 default_model", name, providerName)
	}

	description := agent.Description
	if description == "" {
		description = fmt.Sprintf("Agent %s for general tasks", name)
	}

	mcpProviders := make(map[string]*MCPConfig, len(agent.MCPProvider)+len(cfg.MCP))
	for mcpName, server := range agent.MCPProvider {
		if server == nil {
			continue
		}
		cp := *server
		mcpProviders[mcpName] = &cp
	}
	for _, server := range cfg.MCP {
		if server == nil || !server.Enabled {
			continue
		}
		if len(agent.Mcp) > 0 && !slices.Contains(agent.Mcp, server.Name) {
			continue
		}
		merged := *server
		if override := mcpProviders[merged.Name]; override != nil {
			merged.merger(override)
		}
		mcpProviders[server.Name] = &merged
	}

	dockerImage := agent.DockerImage
	if dockerImage == "" {
		dockerImage = cfg.DockerImage
	}

	return &AgentConfig{
		Name:         agent.Name,
		Description:  description,
		WorkSpace:    workspace,
		ProviderName: providerName,
		Provider:     provider,
		Model:        model,
		MCPProvider:  mcpProviders,
		SkillDir:     filepath.Join(cfg.Workspace, "skills"),
		DockerImage:  dockerImage,
		EnableMemory: agent.EnableMemory,
	}, nil
}

// AgentConfig 单个 agent 的最终配置，由 ManagerConfig.ResolveAgentConfig 产出。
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
	if s.Headers != nil {
		m.Headers = s.Headers
	}
}
