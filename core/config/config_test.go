package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSplitsBootstrapAndRuntimeConfig(t *testing.T) {
	path := writeConfigFile(t, `{
		"database": {
			"username": "buibui",
			"password": "db-secret",
			"server": "127.0.0.1:3306",
			"database": "buibui"
		},
		"workspace": "/srv/buibui",
		"log": {
			"level": "debug"
		},
		"admin_api": {
			"enabled": true,
			"host": "127.0.0.1",
			"port": 9091
		},
		"providers": {
			"openai": {
				"provider": "openai",
				"default_model": "gpt-5"
			}
		},
		"agents": [{
			"name": "main",
			"provider": "openai"
		}]
	}`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.DataBase == nil || cfg.DataBase.Database != "buibui" {
		t.Fatalf("database bootstrap not parsed: %#v", cfg.DataBase)
	}
	if cfg.Workspace != "/srv/buibui" {
		t.Fatalf("workspace = %q", cfg.Workspace)
	}
	if cfg.Log == nil || cfg.Log.Level != "debug" {
		t.Fatalf("log bootstrap not parsed: %#v", cfg.Log)
	}
	if cfg.AdminAPI == nil || !cfg.AdminAPI.Enabled || cfg.AdminAPI.Port != 9091 {
		t.Fatalf("admin API bootstrap not parsed: %#v", cfg.AdminAPI)
	}
	if cfg.RuntimeConfigSource != RuntimeConfigSourceFile {
		t.Fatalf("runtime config source = %q", cfg.RuntimeConfigSource)
	}
	if cfg.ManagerConfig.Workspace != cfg.Workspace {
		t.Fatalf("runtime workspace = %q, bootstrap workspace = %q", cfg.ManagerConfig.Workspace, cfg.Workspace)
	}
	if len(cfg.Agents) != 1 || cfg.Agents[0].Name != "main" {
		t.Fatalf("runtime agents not parsed: %#v", cfg.Agents)
	}
}

func TestBootstrapRejectsInvalidRuntimeConfigSource(t *testing.T) {
	cfg := &BootstrapConfig{
		Workspace:           "/srv/buibui",
		RuntimeConfigSource: "yaml",
	}
	assertValidationPath(t, cfg.Validate(), "runtime_config_source")
}

func TestBootstrapRequiresWorkspace(t *testing.T) {
	cfg := &BootstrapConfig{RuntimeConfigSource: RuntimeConfigSourceFile}
	assertValidationPath(t, cfg.Validate(), "workspace")
}

func TestLoadParsesExplicitRuntimeConfigSource(t *testing.T) {
	path := writeConfigFile(t, `{
		"workspace": "/srv/buibui",
		"runtime_config_source": "db",
		"agents": [{
			"name": "main"
		}]
	}`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.RuntimeConfigSource != RuntimeConfigSourceDB {
		t.Fatalf("runtime config source = %q", cfg.RuntimeConfigSource)
	}
}

func TestValidateRuntimeReferences(t *testing.T) {
	tests := []struct {
		name string
		edit func(*RuntimeConfig)
		path string
	}{
		{
			name: "missing provider",
			edit: func(cfg *RuntimeConfig) {
				cfg.Agents[0].ProviderName = "missing"
			},
			path: "agents[0].provider",
		},
		{
			name: "missing model",
			edit: func(cfg *RuntimeConfig) {
				cfg.Providers["openai"].DefaultModel = ""
			},
			path: "agents[0].model",
		},
		{
			name: "missing MCP",
			edit: func(cfg *RuntimeConfig) {
				cfg.Agents[0].Mcp = []string{"missing"}
			},
			path: "agents[0].mcp[0]",
		},
		{
			name: "disabled MCP",
			edit: func(cfg *RuntimeConfig) {
				cfg.MCP[0].Enabled = false
			},
			path: "agents[0].mcp[0]",
		},
		{
			name: "duplicate agent",
			edit: func(cfg *RuntimeConfig) {
				cfg.Agents = append(cfg.Agents, &AgentConfig{
					Name:         "main",
					ProviderName: "openai",
				})
			},
			path: "agents[1].name",
		},
		{
			name: "missing default agent",
			edit: func(cfg *RuntimeConfig) {
				cfg.Agent = "missing"
			},
			path: "agent",
		},
		{
			name: "channel default agent",
			edit: func(cfg *RuntimeConfig) {
				account := cfg.Channels.WxCom.Accounts["work"]
				account.DefaultAgent = "missing"
				cfg.Channels.WxCom.Accounts["work"] = account
			},
			path: "channels.wxcom.accounts.work.default_agent",
		},
		{
			name: "thread target channel",
			edit: func(cfg *RuntimeConfig) {
				cfg.Channels.ThreadBindings[0].TargetChannel = "missing"
			},
			path: "channels.thread_bindings[0].target_channel",
		},
		{
			name: "thread target agent",
			edit: func(cfg *RuntimeConfig) {
				cfg.Channels.ThreadBindings[0].TargetAgent = "missing"
			},
			path: "channels.thread_bindings[0].target_agent",
		},
		{
			name: "websocket default agent",
			edit: func(cfg *RuntimeConfig) {
				cfg.WebSocket.DefaultAgent = "missing"
			},
			path: "websocket.default_agent",
		},
		{
			name: "delegation channel",
			edit: func(cfg *RuntimeConfig) {
				cfg.Delegation.AllowedChannels = []string{"missing"}
			},
			path: "delegation.allowed_channels[0]",
		},
		{
			name: "websocket default agent without channels",
			edit: func(cfg *RuntimeConfig) {
				cfg.Channels = nil
				cfg.WebSocket.DefaultAgent = "missing"
			},
			path: "websocket.default_agent",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validRuntimeConfig(t.TempDir())
			tt.edit(cfg)
			assertValidationPath(t, cfg.ValidateRuntime(), tt.path)
		})
	}
}

func TestValidateRuntimeNormalizesDelegationChannels(t *testing.T) {
	cfg := validRuntimeConfig(t.TempDir())
	cfg.Delegation.AllowedChannels = []string{" wxcom:work ", ""}

	if err := cfg.ValidateRuntime(); err != nil {
		t.Fatalf("ValidateRuntime() error = %v", err)
	}
}

func TestValidateRuntimeAllowsWebSocketWithoutChannelsConfig(t *testing.T) {
	cfg := validRuntimeConfig(t.TempDir())
	cfg.Channels = nil
	cfg.Delegation.AllowedChannels = []string{"ws"}

	if err := cfg.ValidateRuntime(); err != nil {
		t.Fatalf("ValidateRuntime() error = %v", err)
	}
}

func TestValidateRuntimeIgnoresDisabledAccountReference(t *testing.T) {
	cfg := validRuntimeConfig(t.TempDir())
	account := cfg.Channels.WxCom.Accounts["work"]
	account.Enabled = false
	account.DefaultAgent = "missing"
	cfg.Channels.WxCom.Accounts["work"] = account
	cfg.Channels.ThreadBindings = nil
	cfg.Delegation.AllowedChannels = nil

	if err := cfg.ValidateRuntime(); err != nil {
		t.Fatalf("disabled account should not be validated: %v", err)
	}
}

func TestValidateRuntimeErrorDoesNotExposeSecrets(t *testing.T) {
	const apiKey = "sk-private-value"
	cfg := validRuntimeConfig(t.TempDir())
	cfg.Providers["openai"].APIKey = apiKey
	cfg.Agents[0].ProviderName = "missing"

	err := cfg.ValidateRuntime()
	if err == nil {
		t.Fatal("Validate() error = nil")
	}
	if strings.Contains(err.Error(), apiKey) {
		t.Fatalf("validation error exposes secret: %v", err)
	}
}

func writeConfigFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "buibui.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func validRuntimeConfig(workspace string) *RuntimeConfig {
	return &RuntimeConfig{
		ManagerConfig: ManagerConfig{
			Workspace: workspace,
			Provider:  "openai",
			Providers: map[string]*ProviderConfig{
				"openai": {
					Provider:     "openai",
					DefaultModel: "gpt-5",
				},
			},
			Agents: []*AgentConfig{{
				Name:         "main",
				ProviderName: "openai",
				Mcp:          []string{"tools"},
			}},
			MCP: []*MCPConfig{{
				Name:    "tools",
				Enabled: true,
				Command: "tools-server",
			}},
		},
		Channels: &ChannelsConfig{
			WxCom: &WxComChannelConfig{
				Enabled: true,
				Accounts: map[string]WxComAccountConfig{
					"work": {
						Enabled:      true,
						DefaultAgent: "main",
					},
				},
			},
			ThreadBindings: []ThreadBindingConfig{{
				SessionKey:    "wxcom:chat",
				TargetChannel: "wxcom:work",
				TargetAgent:   "main",
			}},
		},
		WebSocket: &WebSocketConfig{
			Enabled:      true,
			Channel:      "ws",
			DefaultAgent: "main",
		},
		Delegation: &DelegationConfig{
			Enabled:         true,
			AllowedChannels: []string{"wxcom:work"},
		},
	}
}

func assertValidationPath(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("validation error = nil, want path %q", want)
	}
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error type = %T, want *ValidationError: %v", err, err)
	}
	if validationErr.Path != want {
		t.Fatalf("validation path = %q, want %q (%v)", validationErr.Path, want, err)
	}
}
