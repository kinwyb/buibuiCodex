package wiring

import (
	"testing"

	coreconfig "github.com/kinwyb/buibuiCodex/core/config"
)

func TestAgentConfigFromCoreMapsFields(t *testing.T) {
	cfg := &coreconfig.ManagerConfig{
		Workspace:   "/srv/ws",
		Provider:    "openai",
		Agent:       "main",
		DockerImage: "codex:test",
		Providers: map[string]*coreconfig.ProviderConfig{
			"openai": {Provider: "openai", APIKey: "key", APIBaseURL: "http://api", DefaultModel: "gpt-5"},
		},
		MCP: []*coreconfig.MCPConfig{{
			Name:    "global",
			Enabled: true,
			Command: "cmd",
			Args:    []string{"arg"},
			Env:     map[string]string{"E": "1"},
			Headers: map[string]string{"H": "2"},
			Auth:    "bearer",
			URL:     "http://mcp",
		}},
		Agents: []*coreconfig.AgentConfig{{
			Name:         "main",
			Description:  "主 Agent",
			ProviderName: "openai",
			Model:        "gpt-5-mini",
			Mcp:          []string{"global"},
			MCPProvider: map[string]*coreconfig.MCPConfig{
				"custom": {Name: "custom", Command: "custom-cmd"},
			},
			DockerImage:  "codex:agent",
			EnableMemory: true,
		}},
	}

	got := AgentConfigFromCore(cfg)
	if got == nil {
		t.Fatal("转换结果不应为 nil")
	}
	if got.Workspace != cfg.Workspace || got.Provider != cfg.Provider || got.Agent != cfg.Agent || got.DockerImage != cfg.DockerImage {
		t.Fatalf("顶层配置未转换: %+v", got)
	}
	provider := got.Providers["openai"]
	if provider == nil || provider.Provider != "openai" || provider.APIKey != "key" ||
		provider.APIBaseURL != "http://api" || provider.DefaultModel != "gpt-5" {
		t.Fatalf("provider 未转换: %+v", provider)
	}
	if len(got.MCP) != 1 || got.MCP[0].Name != "global" || !got.MCP[0].Enabled ||
		got.MCP[0].Command != "cmd" || len(got.MCP[0].Args) != 1 ||
		got.MCP[0].Env["E"] != "1" || got.MCP[0].Headers["H"] != "2" ||
		got.MCP[0].Auth != "bearer" || got.MCP[0].URL != "http://mcp" {
		t.Fatalf("MCP 未转换: %+v", got.MCP)
	}
	if len(got.Agents) != 1 {
		t.Fatalf("agents 未转换: %+v", got.Agents)
	}
	agent := got.Agents[0]
	if agent.Name != "main" || agent.Description != "主 Agent" || agent.ProviderName != "openai" ||
		agent.Model != "gpt-5-mini" || agent.DockerImage != "codex:agent" || !agent.EnableMemory ||
		len(agent.Mcp) != 1 || agent.Mcp[0] != "global" {
		t.Fatalf("agent 未转换: %+v", agent)
	}
	if custom := agent.MCPProvider["custom"]; custom == nil || custom.Command != "custom-cmd" {
		t.Fatalf("agent MCPProvider 未转换: %+v", agent.MCPProvider)
	}
	if AgentConfigFromCore(nil) != nil {
		t.Fatal("nil 配置应返回 nil")
	}
}
