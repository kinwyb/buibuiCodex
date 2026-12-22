package config

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"github.com/kinwyb/buibuiCodex/internal/db"
)

const (
	ModuleAgents    = "agents"
	ModuleProviders = "providers"
	ModuleMCP       = "mcp"
	ModuleChannels  = "channels"
	ModuleRuntime   = "runtime"
	ModuleMappings  = "mappings"
)

type ModuleUpdate struct {
	Value        json.RawMessage   `json:"value"`
	Secrets      map[string]string `json:"secrets"`
	ClearSecrets []string          `json:"clear_secrets"`
	Note         string            `json:"note"`
}

type ModuleSnapshot struct {
	Module            string   `json:"module"`
	Value             any      `json:"value"`
	ConfiguredSecrets []string `json:"configuredSecrets"`
}

type AgentsModule struct {
	Agent  string         `json:"agent"`
	Agents []*AgentConfig `json:"agents"`
}

type ProvidersModule struct {
	Provider  string                     `json:"provider"`
	Providers map[string]*ProviderConfig `json:"providers"`
}

type MCPModule struct {
	MCP []*MCPConfig `json:"mcp"`
}

type ChannelsModule struct {
	Channels *ChannelsConfig `json:"channels"`
}

type RuntimeModule struct {
	WebSocket   *WebSocketConfig  `json:"websocket"`
	Delegation  *DelegationConfig `json:"delegation"`
	TwinRunner  *TwinRunnerConfig `json:"twin_runner"`
	MCPServer   *MCPServerConfig  `json:"mcp_server"`
	DockerImage string            `json:"docker_image"`
}

type UserMappingsModule struct {
	Mappings []UserMappingConfig `json:"mappings"`
}

func IsConfigModule(name string) bool {
	switch name {
	case ModuleAgents, ModuleProviders, ModuleMCP, ModuleChannels, ModuleRuntime, ModuleMappings:
		return true
	default:
		return false
	}
}

// Module 返回 working revision 中指定模块的脱敏内容。
func (s *Service) Module(
	ctx context.Context,
	name string,
) (activeRevision, workRevision uint64, snapshot *ModuleSnapshot, err error) {
	if !IsConfigModule(name) {
		return 0, 0, nil, newValidationError("module", "unsupported config module %q", name)
	}
	activeRevision, err = s.ActiveRevision(ctx)
	if err != nil {
		return 0, 0, nil, err
	}
	workRevision, runtime, err := s.loadWorkingRuntime(ctx)
	if err != nil {
		return 0, 0, nil, err
	}
	secretPaths := ConfiguredSecretPaths(runtime)
	RedactRuntime(runtime)
	value, err := moduleValue(name, runtime)
	if err != nil {
		return 0, 0, nil, err
	}
	return activeRevision, workRevision, &ModuleSnapshot{
		Module:            name,
		Value:             value,
		ConfiguredSecrets: secretPaths,
	}, nil
}

// UpdateModule 基于指定 working revision 替换目标模块并创建候选 revision，不激活。
func (s *Service) UpdateModule(
	ctx context.Context,
	name string,
	expectedRevision uint64,
	update ModuleUpdate,
) (candidateRevision, activeRevision uint64, err error) {
	if !IsConfigModule(name) {
		return 0, 0, newValidationError("module", "unsupported config module %q", name)
	}
	activeRevision, err = s.ActiveRevision(ctx)
	if err != nil {
		return 0, 0, err
	}
	workRevision, runtime, err := s.loadWorkingRuntime(ctx)
	if err != nil {
		return 0, activeRevision, err
	}
	if workRevision != expectedRevision {
		return 0, activeRevision, ErrConfigVersionConflict
	}

	inheritedSecrets := configuredSecretValues(runtime)
	if err := replaceModule(runtime, name, update.Value); err != nil {
		return 0, activeRevision, err
	}
	for _, path := range sortedSecretPathMapKeys(inheritedSecrets) {
		// 被删除的实体不再继承 Secret；其余未提交的敏感路径从 If-Match 版本恢复。
		_ = inheritSecretPath(runtime, path, inheritedSecrets[path])
	}
	for _, path := range sortedSecretPathMapKeys(update.Secrets) {
		if err := ApplySecretPath(runtime, path, update.Secrets[path]); err != nil {
			return 0, activeRevision, err
		}
	}
	for _, path := range update.ClearSecrets {
		if err := ClearSecretPath(runtime, path); err != nil {
			return 0, activeRevision, err
		}
	}

	candidateRevision, err = s.createRevision(
		ctx,
		runtime,
		db.ConfigActionUpdate,
		update.Note,
		workRevision,
	)
	if err != nil {
		return 0, activeRevision, err
	}
	return candidateRevision, activeRevision, nil
}

// loadWorkingRuntime 从字段级配置表组装当前工作配置；旧库首次读取时从 active 回填。
func (s *Service) loadWorkingRuntime(ctx context.Context) (uint64, *RuntimeConfig, error) {
	tables, err := s.tables.LoadConfigTables(ctx)
	if err != nil {
		return 0, nil, err
	}
	if len(tables.Agents) == 0 {
		activeRevision, runtime, err := s.LoadActive(ctx)
		if err != nil {
			return 0, nil, err
		}
		tables, err := runtimeToTables(runtime, s.key)
		if err != nil {
			return 0, nil, err
		}
		if err := s.tables.ReplaceConfigTables(ctx, tables, activeRevision); err != nil {
			return 0, nil, err
		}
		return activeRevision, runtime, nil
	}
	workRevision, err := s.tables.WorkRevision(ctx)
	if err != nil {
		return 0, nil, err
	}
	if workRevision == 0 {
		activeRevision, err := s.ActiveRevision(ctx)
		if err != nil {
			return 0, nil, err
		}
		if err := s.tables.ReplaceConfigTables(ctx, tables, activeRevision); err != nil {
			return 0, nil, err
		}
		workRevision = activeRevision
	}
	runtime, err := tablesToRuntime(tables, s.key, s.workspace)
	if err != nil {
		return 0, nil, err
	}
	return workRevision, runtime, nil
}

func moduleValue(name string, runtime *RuntimeConfig) (any, error) {
	switch name {
	case ModuleAgents:
		return AgentsModule{
			Agent:  runtime.Agent,
			Agents: runtime.Agents,
		}, nil
	case ModuleProviders:
		return ProvidersModule{
			Provider:  runtime.Provider,
			Providers: runtime.Providers,
		}, nil
	case ModuleMCP:
		return MCPModule{MCP: runtime.MCP}, nil
	case ModuleChannels:
		return ChannelsModule{Channels: runtime.Channels}, nil
	case ModuleRuntime:
		return RuntimeModule{
			WebSocket:   runtime.WebSocket,
			Delegation:  runtime.Delegation,
			TwinRunner:  runtime.TwinRunner,
			MCPServer:   runtime.McpServer,
			DockerImage: runtime.DockerImage,
		}, nil
	case ModuleMappings:
		return UserMappingsModule{
			Mappings: append([]UserMappingConfig(nil), runtime.UserMappings...),
		}, nil
	default:
		return nil, newValidationError("module", "unsupported config module %q", name)
	}
}

func replaceModule(runtime *RuntimeConfig, name string, raw json.RawMessage) error {
	switch name {
	case ModuleAgents:
		var value AgentsModule
		if err := decodeModuleValue(raw, &value); err != nil {
			return err
		}
		runtime.Agent = value.Agent
		runtime.Agents = value.Agents
	case ModuleProviders:
		var value ProvidersModule
		if err := decodeModuleValue(raw, &value); err != nil {
			return err
		}
		runtime.Provider = value.Provider
		runtime.Providers = value.Providers
	case ModuleMCP:
		var value MCPModule
		if err := decodeModuleValue(raw, &value); err != nil {
			return err
		}
		runtime.MCP = value.MCP
	case ModuleChannels:
		var value ChannelsModule
		if err := decodeModuleValue(raw, &value); err != nil {
			return err
		}
		runtime.Channels = value.Channels
	case ModuleRuntime:
		var value RuntimeModule
		if err := decodeModuleValue(raw, &value); err != nil {
			return err
		}
		runtime.WebSocket = value.WebSocket
		runtime.Delegation = value.Delegation
		runtime.TwinRunner = value.TwinRunner
		if runtime.TwinRunner == nil {
			runtime.TwinRunner = &TwinRunnerConfig{}
		}
		runtime.McpServer = value.MCPServer
		runtime.DockerImage = value.DockerImage
	case ModuleMappings:
		var value UserMappingsModule
		if err := decodeModuleValue(raw, &value); err != nil {
			return err
		}
		runtime.UserMappings = append([]UserMappingConfig(nil), value.Mappings...)
		runtime.applyUserMappings()
	default:
		return newValidationError("module", "unsupported config module %q", name)
	}
	return nil
}

func decodeModuleValue(raw json.RawMessage, target any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return newValidationError("value", "module value is required")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return newValidationError("value", "invalid module value: %v", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return newValidationError("value", "module value contains multiple JSON values")
		}
		return newValidationError("value", "invalid module value: %v", err)
	}
	return nil
}

func sortedSecretPathMapKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (s *Service) ActivateIfMatch(
	ctx context.Context,
	revisionID uint64,
	expectedRevision uint64,
	note string,
) (previousRevisionID uint64, runtime *RuntimeConfig, err error) {
	runtime, err = s.Load(ctx, revisionID)
	if err != nil {
		return 0, nil, err
	}
	tables, err := runtimeToTables(runtime, s.key)
	if err != nil {
		return 0, nil, err
	}
	previousRevisionID, err = s.tables.ActivateIfActiveWithTables(
		ctx,
		revisionID,
		expectedRevision,
		AdminActor,
		note,
		tables,
	)
	if err != nil {
		return 0, nil, fmt.Errorf("activate config revision %d: %w", revisionID, err)
	}
	return previousRevisionID, runtime, nil
}
