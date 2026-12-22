package agents

import (
	"path/filepath"
	"testing"

	"github.com/kinwyb/buibuiCodex/internal/common"
)

func TestManagerConfigResolveAgentConfigAppliesDefaults(t *testing.T) {
	cfg := &ManagerConfig{
		Workspace:   "/ws",
		Provider:    "openai",
		DockerImage: "codex:latest",
		Providers: map[string]*common.ProviderConfig{
			"openai": {
				Provider:     "openai",
				APIKey:       "key",
				APIBaseURL:   "https://api.example.com",
				DefaultModel: "gpt-test",
			},
		},
		Agents: []*common.AgentConfig{{Name: "codex"}},
	}

	resolved, err := cfg.ResolveAgentConfig("codex")
	if err != nil {
		t.Fatalf("ResolveAgentConfig 失败: %v", err)
	}
	if resolved.WorkSpace != filepath.Join("/ws", "codex") {
		t.Fatalf("workspace 不符: %q", resolved.WorkSpace)
	}
	if resolved.ProviderName != "openai" || resolved.Provider != cfg.Providers["openai"] {
		t.Fatalf("provider 未继承: %+v", resolved)
	}
	if resolved.Model != "gpt-test" || resolved.DockerImage != "codex:latest" {
		t.Fatalf("model/docker image 未继承: %+v", resolved)
	}
	if resolved.SkillDir != filepath.Join("/ws", "skills") {
		t.Fatalf("skill dir 不符: %q", resolved.SkillDir)
	}
	if resolved.Description != "Agent codex for general tasks" {
		t.Fatalf("默认描述不符: %q", resolved.Description)
	}
}

func TestManagerConfigResolveAgentConfigMergesMCPOverrides(t *testing.T) {
	cfg := &ManagerConfig{
		Workspace: "/ws",
		Provider:  "p",
		Providers: map[string]*common.ProviderConfig{
			"p": {DefaultModel: "m"},
		},
		MCP: []*common.MCPConfig{
			{Name: "orders", Enabled: true, Command: "global-cmd"},
			{Name: "disabled", Enabled: false, Command: "disabled-cmd"},
			{Name: "filtered", Enabled: true, Command: "filtered-cmd"},
		},
		Agents: []*common.AgentConfig{{
			Name: "codex",
			Mcp:  []string{"orders"},
			MCPProvider: map[string]*common.MCPConfig{
				"orders": {Args: []string{"--from-agent"}, Headers: map[string]string{"X-Agent": "1"}},
			},
		}},
	}

	resolved, err := cfg.ResolveAgentConfig("codex")
	if err != nil {
		t.Fatalf("ResolveAgentConfig 失败: %v", err)
	}
	orders := resolved.MCPProvider["orders"]
	if orders == nil || orders.Command != "global-cmd" ||
		len(orders.Args) != 1 || orders.Args[0] != "--from-agent" ||
		orders.Headers["X-Agent"] != "1" {
		t.Fatalf("MCP 合并结果不符: %+v", orders)
	}
	if resolved.MCPProvider["disabled"] != nil || resolved.MCPProvider["filtered"] != nil {
		t.Fatalf("未启用的 MCP 不应进入最终配置: %+v", resolved.MCPProvider)
	}
}

func TestManagerConfigResolveAgentConfigRejectsMissingDefaults(t *testing.T) {
	if _, err := (&ManagerConfig{
		Workspace: "/ws",
		Provider:  "missing",
		Agents:    []*common.AgentConfig{{Name: "codex"}},
	}).ResolveAgentConfig("codex"); err == nil {
		t.Fatal("provider 不存在时应报错")
	}
	if _, err := (&ManagerConfig{
		Workspace: "/ws",
		Provider:  "p",
		Providers: map[string]*common.ProviderConfig{"p": {}},
		Agents:    []*common.AgentConfig{{Name: "codex"}},
	}).ResolveAgentConfig("codex"); err == nil {
		t.Fatal("缺少 model 且 provider 无默认模型时应报错")
	}
}
