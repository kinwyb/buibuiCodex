package config

import (
	"fmt"
	"net/url"
	"strings"
)

// ValidationError 指向配置中的具体字段，错误文本不包含字段值。
type ValidationError struct {
	Path    string
	Problem string
}

func (e *ValidationError) Error() string {
	return e.Path + ": " + e.Problem
}

func newValidationError(path, format string, args ...any) error {
	return &ValidationError{
		Path:    path,
		Problem: fmt.Sprintf(format, args...),
	}
}

// ValidateRuntime 在创建 Agent、Channel 和 WebSocket 之前校验完整运行配置。
func (cfg *RuntimeConfig) ValidateRuntime() error {
	if cfg == nil {
		return newValidationError("runtime", "runtime config is required")
	}
	if cfg.Workspace == "" {
		return newValidationError("workspace", "workspace is required")
	}

	providers := make(map[string]*ProviderConfig, len(cfg.Providers))
	for name, provider := range cfg.Providers {
		path := "providers." + name
		if strings.TrimSpace(name) == "" {
			return newValidationError("providers", "provider name is required")
		}
		if provider == nil {
			return newValidationError(path, "provider config is required")
		}
		providers[name] = provider
	}
	if cfg.Provider != "" {
		if _, ok := providers[cfg.Provider]; !ok {
			return newValidationError("provider", "provider %q is not defined", cfg.Provider)
		}
	}

	mcpByName := make(map[string]*MCPConfig, len(cfg.MCP))
	for i, server := range cfg.MCP {
		path := fmt.Sprintf("mcp[%d]", i)
		if server == nil {
			return newValidationError(path, "MCP config is required")
		}
		if strings.TrimSpace(server.Name) == "" {
			return newValidationError(path+".name", "MCP name is required")
		}
		if _, exists := mcpByName[server.Name]; exists {
			return newValidationError(path+".name", "MCP name %q is duplicated", server.Name)
		}
		mcpByName[server.Name] = server
	}

	if len(cfg.Agents) == 0 {
		return newValidationError("agents", "at least one agent is required")
	}
	agentNames := make(map[string]struct{}, len(cfg.Agents))
	for i, agent := range cfg.Agents {
		path := fmt.Sprintf("agents[%d]", i)
		if agent == nil {
			return newValidationError(path, "agent config is required")
		}
		if strings.TrimSpace(agent.Name) == "" {
			return newValidationError(path+".name", "agent name is required")
		}
		if _, exists := agentNames[agent.Name]; exists {
			return newValidationError(path+".name", "agent name %q is duplicated", agent.Name)
		}
		agentNames[agent.Name] = struct{}{}
	}
	if cfg.Agent != "" {
		if _, ok := agentNames[cfg.Agent]; !ok {
			return newValidationError("agent", "agent %q is not defined", cfg.Agent)
		}
	}

	for i, agent := range cfg.Agents {
		agentPath := fmt.Sprintf("agents[%d]", i)
		providerName := agent.ProviderName
		if providerName == "" {
			providerName = cfg.Provider
		}
		if providerName == "" {
			return newValidationError(agentPath+".provider", "provider is required")
		}
		provider, ok := providers[providerName]
		if !ok {
			return newValidationError(
				agentPath+".provider",
				"provider %q is not defined",
				providerName,
			)
		}
		if agent.Model == "" && provider.DefaultModel == "" {
			return newValidationError(agentPath+".model", "model is required")
		}
		for j, mcpName := range agent.Mcp {
			mcpPath := fmt.Sprintf("%s.mcp[%d]", agentPath, j)
			mcp, ok := mcpByName[mcpName]
			if !ok {
				return newValidationError(mcpPath, "MCP %q is not defined", mcpName)
			}
			if !mcp.Enabled {
				return newValidationError(mcpPath, "MCP %q is disabled", mcpName)
			}
		}
	}

	if err := cfg.normalizeUserMappings(); err != nil {
		return err
	}
	if err := cfg.validateChannels(agentNames); err != nil {
		return err
	}
	return cfg.validateTwinRunner()
}

func (cfg *RuntimeConfig) validateTwinRunner() error {
	if cfg.TwinRunner == nil {
		cfg.TwinRunner = &TwinRunnerConfig{}
	}
	runner := cfg.TwinRunner
	if runner.ReadyTimeoutSeconds < 0 {
		return newValidationError("twin_runner.ready_timeout_seconds", "must be greater than 0")
	}
	if runner.RequestTimeoutSeconds < 0 {
		return newValidationError("twin_runner.request_timeout_seconds", "must be greater than 0")
	}
	if runner.IdleCloseSeconds < 0 {
		return newValidationError("twin_runner.idle_close_seconds", "must be greater than 0")
	}
	if runner.Enabled {
		baseURL := strings.TrimSpace(runner.BaseURL)
		if baseURL == "" {
			return newValidationError("twin_runner.base_url", "base_url is required")
		}
		parsed, err := url.Parse(baseURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return newValidationError("twin_runner.base_url", "base_url must be an http(s) URL")
		}
		if strings.TrimSpace(runner.Secret) == "" {
			return newValidationError("twin_runner.secret", "secret is required")
		}
	}
	runner.SetDefaults()
	return nil
}

func (cfg *RuntimeConfig) validateChannels(agentNames map[string]struct{}) error {
	channelNames := make(map[string]struct{})
	if cfg.WebSocket != nil && cfg.WebSocket.Enabled {
		name := cfg.WebSocket.Channel
		if name == "" {
			name = "ws"
		}
		channelNames[name] = struct{}{}
		if err := validateAgentReference(
			agentNames,
			cfg.WebSocket.DefaultAgent,
			"websocket.default_agent",
		); err != nil {
			return err
		}
	}

	if cfg.Channels == nil {
		return nil
	}

	channels := cfg.Channels
	if channels.Telegram != nil && channels.Telegram.Enabled {
		channelNames["telegram"] = struct{}{}
		if err := validateAccountAgents(
			agentNames,
			"telegram",
			"channels.telegram.accounts",
			channels.Telegram.Accounts,
			channelNames,
		); err != nil {
			return err
		}
	}
	if channels.WhatsApp != nil && channels.WhatsApp.Enabled {
		channelNames["whatsapp"] = struct{}{}
		if err := validateAccountAgents(
			agentNames,
			"whatsapp",
			"channels.whatsapp.accounts",
			channels.WhatsApp.Accounts,
			channelNames,
		); err != nil {
			return err
		}
	}
	if channels.Feishu != nil && channels.Feishu.Enabled {
		channelNames["feishu"] = struct{}{}
		if err := validateAccountAgents(
			agentNames,
			"feishu",
			"channels.feishu.accounts",
			channels.Feishu.Accounts,
			channelNames,
		); err != nil {
			return err
		}
	}
	if channels.CLI != nil && channels.CLI.Enabled {
		channelNames["cli"] = struct{}{}
		if err := validateAgentReference(
			agentNames,
			channels.CLI.DefaultAgent,
			"channels.cli.default_agent",
		); err != nil {
			return err
		}
	}
	if channels.WxCom != nil && channels.WxCom.Enabled {
		channelNames["wxcom"] = struct{}{}
		for accountID, account := range channels.WxCom.Accounts {
			if account.DigitalTwin != nil && !account.DigitalTwin.ValidMode() {
				return newValidationError(
					"channels.wxcom.accounts."+accountID+".digital_twin.mode",
					"mode must be read or action",
				)
			}
			if account.DigitalTwin != nil && !account.DigitalTwin.ValidOfflineFallback() {
				return newValidationError(
					"channels.wxcom.accounts."+accountID+".digital_twin.offline_fallback",
					"offline_fallback must be agent or fail",
				)
			}
			if !account.Enabled {
				continue
			}
			path := "channels.wxcom.accounts." + accountID + ".default_agent"
			if err := validateAgentReference(agentNames, account.DefaultAgent, path); err != nil {
				return err
			}
			channelNames["wxcom:"+accountID] = struct{}{}
		}
	}

	for i, binding := range channels.ThreadBindings {
		path := fmt.Sprintf("channels.thread_bindings[%d]", i)
		if binding.TargetChannel == "" {
			return newValidationError(path+".target_channel", "target channel is required")
		}
		if _, ok := channelNames[binding.TargetChannel]; !ok {
			return newValidationError(
				path+".target_channel",
				"channel %q is not enabled or defined",
				binding.TargetChannel,
			)
		}
		if err := validateAgentReference(
			agentNames,
			binding.TargetAgent,
			path+".target_agent",
		); err != nil {
			return err
		}
	}

	return nil
}

func validateAccountAgents(
	agentNames map[string]struct{},
	channelType string,
	path string,
	accounts map[string]AccountConfig,
	channelNames map[string]struct{},
) error {
	for accountID, account := range accounts {
		if !account.Enabled {
			continue
		}
		channelNames[channelType+":"+accountID] = struct{}{}
		if err := validateAgentReference(
			agentNames,
			account.DefaultAgent,
			path+"."+accountID+".default_agent",
		); err != nil {
			return err
		}
	}
	return nil
}

func validateAgentReference(agentNames map[string]struct{}, agentName, path string) error {
	if agentName == "" {
		return nil
	}
	if _, ok := agentNames[agentName]; !ok {
		return newValidationError(path, "agent %q is not defined", agentName)
	}
	return nil
}
