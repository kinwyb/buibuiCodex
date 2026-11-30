package config

import (
	"fmt"
	"sort"
	"strings"
)

const (
	UserMappingTypeMCP         = "mcp"
	UserMappingTypeDigitalTwin = "digital_twin"
	UserMappingScopeMCPServer  = "mcp_server"
)

// UserMappingConfig 是一条统一用户映射，type 区分映射用途，scope 标识具体账号范围。
type UserMappingConfig struct {
	Type   string `json:"type"`
	Scope  string `json:"scope,omitempty"`
	Source string `json:"source"`
	Target string `json:"target"`
}

func (cfg *RuntimeConfig) normalizeUserMappings() error {
	if len(cfg.UserMappings) == 0 {
		cfg.UserMappings = cfg.legacyUserMappings()
	}

	mcpUsers := make(map[string]string)
	twinUsers := make(map[string]map[string]string)
	seen := make(map[string]struct{}, len(cfg.UserMappings))
	for i := range cfg.UserMappings {
		mapping := &cfg.UserMappings[i]
		mapping.Type = strings.TrimSpace(mapping.Type)
		mapping.Scope = strings.TrimSpace(mapping.Scope)
		mapping.Source = strings.TrimSpace(mapping.Source)
		mapping.Target = strings.TrimSpace(mapping.Target)
		path := fmt.Sprintf("user_mappings[%d]", i)
		if mapping.Source == "" {
			return newValidationError(path+".source", "source is required")
		}
		if mapping.Target == "" {
			return newValidationError(path+".target", "target is required")
		}
		key := mapping.Type + "\x00" + mapping.Scope + "\x00" + mapping.Source
		if _, exists := seen[key]; exists {
			return newValidationError(path+".source", "duplicate user mapping")
		}
		seen[key] = struct{}{}

		switch mapping.Type {
		case UserMappingTypeMCP:
			if mapping.Scope != "" && mapping.Scope != UserMappingScopeMCPServer {
				return newValidationError(path+".scope", "unsupported MCP mapping scope")
			}
			if cfg.McpServer == nil {
				return newValidationError(path+".type", "MCP server config is required")
			}
			mapping.Scope = UserMappingScopeMCPServer
			mcpUsers[mapping.Source] = mapping.Target
		case UserMappingTypeDigitalTwin:
			if mapping.Scope == "" {
				return newValidationError(path+".scope", "digital twin account is required")
			}
			if cfg.Channels == nil || cfg.Channels.WxCom == nil {
				return newValidationError(path+".scope", "wxcom channel config is required")
			}
			if _, ok := cfg.Channels.WxCom.Accounts[mapping.Scope]; !ok {
				return newValidationError(path+".scope", "wxcom account %q is not defined", mapping.Scope)
			}
			if twinUsers[mapping.Scope] == nil {
				twinUsers[mapping.Scope] = make(map[string]string)
			}
			twinUsers[mapping.Scope][mapping.Source] = mapping.Target
		default:
			return newValidationError(path+".type", "unsupported mapping type %q", mapping.Type)
		}
	}

	if cfg.McpServer != nil {
		cfg.McpServer.UserMap = mcpUsers
	}
	if cfg.Channels != nil && cfg.Channels.WxCom != nil {
		for id, account := range cfg.Channels.WxCom.Accounts {
			users := twinUsers[id]
			if account.DigitalTwin == nil && len(users) == 0 {
				continue
			}
			if account.DigitalTwin == nil {
				account.DigitalTwin = &WxComDigitalTwinConfig{}
			}
			account.DigitalTwin.UserMap = users
			cfg.Channels.WxCom.Accounts[id] = account
		}
	}
	return nil
}

func (cfg *RuntimeConfig) applyUserMappings() {
	mcpUsers := make(map[string]string)
	twinUsers := make(map[string]map[string]string)
	for _, mapping := range cfg.UserMappings {
		switch mapping.Type {
		case UserMappingTypeMCP:
			mcpUsers[mapping.Source] = mapping.Target
		case UserMappingTypeDigitalTwin:
			if twinUsers[mapping.Scope] == nil {
				twinUsers[mapping.Scope] = make(map[string]string)
			}
			twinUsers[mapping.Scope][mapping.Source] = mapping.Target
		}
	}
	if cfg.McpServer != nil {
		cfg.McpServer.UserMap = mcpUsers
	}
	if cfg.Channels == nil || cfg.Channels.WxCom == nil {
		return
	}
	for id, account := range cfg.Channels.WxCom.Accounts {
		users := twinUsers[id]
		if account.DigitalTwin == nil && len(users) == 0 {
			continue
		}
		if account.DigitalTwin == nil {
			account.DigitalTwin = &WxComDigitalTwinConfig{}
		}
		account.DigitalTwin.UserMap = users
		cfg.Channels.WxCom.Accounts[id] = account
	}
}

func (cfg *RuntimeConfig) legacyUserMappings() []UserMappingConfig {
	var result []UserMappingConfig
	if cfg.McpServer != nil {
		for _, source := range sortedMapKeys(cfg.McpServer.UserMap) {
			result = append(result, UserMappingConfig{
				Type:   UserMappingTypeMCP,
				Scope:  UserMappingScopeMCPServer,
				Source: source,
				Target: cfg.McpServer.UserMap[source],
			})
		}
	}
	if cfg.Channels == nil || cfg.Channels.WxCom == nil {
		return result
	}
	accounts := make([]string, 0, len(cfg.Channels.WxCom.Accounts))
	for id := range cfg.Channels.WxCom.Accounts {
		accounts = append(accounts, id)
	}
	sort.Strings(accounts)
	for _, id := range accounts {
		account := cfg.Channels.WxCom.Accounts[id]
		if account.DigitalTwin == nil {
			continue
		}
		for _, source := range sortedMapKeys(account.DigitalTwin.UserMap) {
			result = append(result, UserMappingConfig{
				Type:   UserMappingTypeDigitalTwin,
				Scope:  id,
				Source: source,
				Target: account.DigitalTwin.UserMap[source],
			})
		}
	}
	return result
}
