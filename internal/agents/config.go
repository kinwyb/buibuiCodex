package agents

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/kinwyb/buibuiCodex/internal/common"
)

// ManagerConfig 是 agents.Manager 的多 agent 配置及默认值来源。
// Workspace 由上层注入，agent 的工作区为 <Workspace>/<agent name>。
type ManagerConfig struct {
	Providers   map[string]*common.ProviderConfig `json:"providers"`
	Provider    string                            `json:"provider"`
	Agent       string                            `json:"agent"`
	Workspace   string                            `json:"-"`
	Agents      []*common.AgentConfig             `json:"agents"`
	MCP         []*common.MCPConfig               `json:"mcp"`
	DockerImage string                            `json:"docker_image"`
}

// GetAgent 获取指定名称的 agent 配置。
func (cfg *ManagerConfig) GetAgent(name string) *common.AgentConfig {
	for _, agent := range cfg.Agents {
		if agent != nil && agent.Name == name {
			return agent
		}
	}
	return nil
}

// ResolveAgentConfig 解析 agent 的最终配置：处理 provider / model 默认值继承、
// workspace 与 MCP 配置合并。返回的 AgentConfig 可直接交给具体 agent 实现。
func (cfg *ManagerConfig) ResolveAgentConfig(name string) (*common.AgentConfig, error) {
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

	mcpProviders := make(map[string]*common.MCPConfig, len(agent.MCPProvider)+len(cfg.MCP))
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
			merged.Merge(override)
		}
		mcpProviders[server.Name] = &merged
	}

	dockerImage := agent.DockerImage
	if dockerImage == "" {
		dockerImage = cfg.DockerImage
	}

	return &common.AgentConfig{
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
