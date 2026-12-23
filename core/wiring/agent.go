package wiring

import (
	coreconfig "github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// UIAwareApprover 先认领界面动作审批，未命中再交给 agents.Manager（codex 自带审批）。
type UIAwareApprover struct {
	agents *agents.Manager
	gate   *tools.UIActionApprovalGate
}

// NewUIAwareApprover 构造界面动作审批适配器。
func NewUIAwareApprover(manager *agents.Manager, gate *tools.UIActionApprovalGate) *UIAwareApprover {
	return &UIAwareApprover{agents: manager, gate: gate}
}

// Approve 先尝试界面动作审批，未命中交给 agents.Manager。
func (a *UIAwareApprover) Approve(sessionID string, approvalID any, decision string) error {
	if handled, err := a.gate.Resolve(sessionID, approvalID, decision); handled {
		return err
	}
	return a.agents.Approve(sessionID, approvalID, messages.ApprovalDecision(decision))
}

// AnswerUserInput 转发结构化提问作答。
func (a *UIAwareApprover) AnswerUserInput(sessionID string, requestID any, answers map[string][]string) error {
	return a.agents.AnswerUserInput(sessionID, requestID, answers)
}

// AgentConfigFromCore 把 core/config 的 agent 配置转换为 internal/agents 配置。
func AgentConfigFromCore(cfg *coreconfig.ManagerConfig) *agents.ManagerConfig {
	if cfg == nil {
		return nil
	}
	out := &agents.ManagerConfig{
		Providers:   make(map[string]*common.ProviderConfig, len(cfg.Providers)),
		Provider:    cfg.Provider,
		Agent:       cfg.Agent,
		Workspace:   cfg.Workspace,
		Agents:      make([]*common.AgentConfig, 0, len(cfg.Agents)),
		MCP:         make([]*common.MCPConfig, 0, len(cfg.MCP)),
		DockerImage: cfg.DockerImage,
	}
	for name, provider := range cfg.Providers {
		if provider == nil {
			continue
		}
		out.Providers[name] = &common.ProviderConfig{
			Provider:     provider.Provider,
			APIKey:       provider.APIKey,
			APIBaseURL:   provider.APIBaseURL,
			DefaultModel: provider.DefaultModel,
		}
	}
	for _, agent := range cfg.Agents {
		if agent == nil {
			continue
		}
		mcpProvider := make(map[string]*common.MCPConfig, len(agent.MCPProvider))
		for name, mcp := range agent.MCPProvider {
			if mcp == nil {
				continue
			}
			mcpProvider[name] = mcpConfigFromCore(mcp)
		}
		out.Agents = append(out.Agents, &common.AgentConfig{
			Name:         agent.Name,
			Description:  agent.Description,
			ProviderName: agent.ProviderName,
			Model:        agent.Model,
			Mcp:          append([]string(nil), agent.Mcp...),
			MCPProvider:  mcpProvider,
			DockerImage:  agent.DockerImage,
			EnableMemory: agent.EnableMemory,
		})
	}
	for _, mcp := range cfg.MCP {
		if mcp == nil {
			continue
		}
		out.MCP = append(out.MCP, mcpConfigFromCore(mcp))
	}
	return out
}

func mcpConfigFromCore(mcp *coreconfig.MCPConfig) *common.MCPConfig {
	if mcp == nil {
		return nil
	}
	out := &common.MCPConfig{
		Name:    mcp.Name,
		Enabled: mcp.Enabled,
		Command: mcp.Command,
		Args:    append([]string(nil), mcp.Args...),
		Auth:    mcp.Auth,
		URL:     mcp.URL,
	}
	if mcp.Env != nil {
		out.Env = make(map[string]string, len(mcp.Env))
		for k, v := range mcp.Env {
			out.Env[k] = v
		}
	}
	if mcp.Headers != nil {
		out.Headers = make(map[string]string, len(mcp.Headers))
		for k, v := range mcp.Headers {
			out.Headers[k] = v
		}
	}
	return out
}
