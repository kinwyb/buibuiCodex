package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

const (
	encryptedConfigPrefix = "v1:"
	RedactedSecret        = "[REDACTED]"
)

var ErrConfigDecrypt = errors.New("config payload decrypt failed")

var sensitiveSecretPathPatterns = [][]string{
	{"providers", "*", "api_key"},
	{"mcp", "*", "auth"},
	{"mcp", "*", "env", "*"},
	{"mcp", "*", "http_headers", "*"},
	{"agents", "*", "mcp_provider", "*", "auth"},
	{"agents", "*", "mcp_provider", "*", "env", "*"},
	{"agents", "*", "mcp_provider", "*", "http_headers", "*"},
	{"channels", "wxcom", "accounts", "*", "secret"},
	{"channels", "telegram", "token"},
	{"channels", "telegram", "accounts", "*", "token"},
	{"channels", "whatsapp", "bridge_url"},
	{"channels", "whatsapp", "accounts", "*", "bridge_url"},
	{"channels", "whatsapp", "accounts", "*", "token"},
	{"channels", "feishu", "app_secret"},
	{"channels", "feishu", "encrypt_key"},
	{"channels", "feishu", "verification_token"},
	{"channels", "feishu", "accounts", "*", "token"},
	{"channels", "feishu", "accounts", "*", "app_secret"},
	{"channels", "feishu", "accounts", "*", "encrypt_key"},
	{"channels", "feishu", "accounts", "*", "verification_token"},
	{"websocket", "page_router", "api_key"},
	{"twin_runner", "secret"},
	{"mcp_server", "clientSecret"},
}

func EncryptPayload(key, plaintext []byte) (string, error) {
	if len(key) != 32 {
		return "", fmt.Errorf("%w: length is %d, expected 32", ErrConfigKeyInvalid, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("create AES cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("create AES-GCM: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate config nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, plaintext, nil)
	return encryptedConfigPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func DecryptPayload(key []byte, payload string) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("%w: length is %d, expected 32", ErrConfigKeyInvalid, len(key))
	}
	if !strings.HasPrefix(payload, encryptedConfigPrefix) {
		return nil, fmt.Errorf("%w: unsupported payload format", ErrConfigDecrypt)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(payload, encryptedConfigPrefix))
	if err != nil {
		return nil, fmt.Errorf("%w: decode payload: %v", ErrConfigDecrypt, err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("%w: create AES cipher: %v", ErrConfigDecrypt, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: create AES-GCM: %v", ErrConfigDecrypt, err)
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return nil, fmt.Errorf("%w: ciphertext is too short", ErrConfigDecrypt)
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: authentication failed", ErrConfigDecrypt)
	}
	return plaintext, nil
}

// RedactRuntime 清除导出配置中的 Secret 明文，保留其他配置用于审阅。
func RedactRuntime(cfg *RuntimeConfig) {
	if cfg == nil {
		return
	}
	for _, provider := range cfg.Providers {
		if provider != nil {
			redactString(&provider.APIKey)
		}
	}
	for _, server := range cfg.MCP {
		redactMCPConfig(server)
	}
	for _, agent := range cfg.Agents {
		if agent == nil {
			continue
		}
		for _, server := range agent.MCPProvider {
			redactMCPConfig(server)
		}
	}
	if cfg.Channels != nil {
		redactChannels(cfg.Channels)
	}
	if cfg.WebSocket != nil && cfg.WebSocket.PageRouter != nil {
		redactString(&cfg.WebSocket.PageRouter.APIKey)
	}
	if cfg.TwinRunner != nil {
		redactString(&cfg.TwinRunner.Secret)
	}
	if cfg.McpServer != nil {
		redactString(&cfg.McpServer.ClientSecret)
	}
}

func redactMCPConfig(server *MCPConfig) {
	if server == nil {
		return
	}
	redactString(&server.Auth)
	redactMap(server.Env)
	redactMap(server.Headers)
}

func redactChannels(channels *ChannelsConfig) {
	if channels.Telegram != nil {
		redactString(&channels.Telegram.Token)
		for key, account := range channels.Telegram.Accounts {
			redactAccount(&account)
			channels.Telegram.Accounts[key] = account
		}
	}
	if channels.WhatsApp != nil {
		redactString(&channels.WhatsApp.BridgeURL)
		for key, account := range channels.WhatsApp.Accounts {
			redactAccount(&account)
			channels.WhatsApp.Accounts[key] = account
		}
	}
	if channels.Feishu != nil {
		redactString(&channels.Feishu.AppSecret)
		redactString(&channels.Feishu.EncryptKey)
		redactString(&channels.Feishu.VerificationToken)
		for key, account := range channels.Feishu.Accounts {
			redactAccount(&account)
			channels.Feishu.Accounts[key] = account
		}
	}
	if channels.WxCom != nil {
		for key, account := range channels.WxCom.Accounts {
			redactString(&account.Secret)
			channels.WxCom.Accounts[key] = account
		}
	}
}

func redactAccount(account *AccountConfig) {
	if account == nil {
		return
	}
	redactString(&account.Token)
	redactString(&account.BridgeURL)
	redactString(&account.AppSecret)
	redactString(&account.EncryptKey)
	redactString(&account.VerificationToken)
}

func redactMap(values map[string]string) {
	for key, value := range values {
		if value != "" {
			values[key] = RedactedSecret
		}
	}
}

func redactString(value *string) {
	if value != nil && *value != "" {
		*value = RedactedSecret
	}
}

// ConfiguredSecretPaths 返回配置中已设置值的敏感字段路径，不返回任何 Secret 值。
func ConfiguredSecretPaths(cfg *RuntimeConfig) []string {
	values := configuredSecretValues(cfg)
	paths := make([]string, 0, len(values))
	for path := range values {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

func configuredSecretValues(cfg *RuntimeConfig) map[string]string {
	if cfg == nil {
		return nil
	}
	values := make(map[string]string)
	appendSecret := func(parts []string, value string) {
		if value != "" {
			values[joinSecretPath(parts...)] = value
		}
	}

	for _, name := range sortedMapKeys(cfg.Providers) {
		appendSecret([]string{"providers", name, "api_key"}, cfg.Providers[name].APIKey)
	}
	for _, server := range sortedMCPConfigs(cfg.MCP) {
		appendMCPSecretValues(values, []string{"mcp", server.Name}, server)
	}
	for _, agent := range sortedAgents(cfg.Agents) {
		for _, name := range sortedMapKeys(agent.MCPProvider) {
			appendMCPSecretValues(
				values,
				[]string{"agents", agent.Name, "mcp_provider", name},
				agent.MCPProvider[name],
			)
		}
	}

	channels := cfg.Channels
	if channels != nil {
		if channels.WxCom != nil {
			for _, accountID := range sortedMapKeys(channels.WxCom.Accounts) {
				appendSecret(
					[]string{"channels", "wxcom", "accounts", accountID, "secret"},
					channels.WxCom.Accounts[accountID].Secret,
				)
			}
		}
		if channels.Telegram != nil {
			appendSecret([]string{"channels", "telegram", "token"}, channels.Telegram.Token)
			for _, accountID := range sortedMapKeys(channels.Telegram.Accounts) {
				appendSecret(
					[]string{"channels", "telegram", "accounts", accountID, "token"},
					channels.Telegram.Accounts[accountID].Token,
				)
			}
		}
		if channels.WhatsApp != nil {
			appendSecret(
				[]string{"channels", "whatsapp", "bridge_url"},
				channels.WhatsApp.BridgeURL,
			)
			for _, accountID := range sortedMapKeys(channels.WhatsApp.Accounts) {
				appendSecret(
					[]string{"channels", "whatsapp", "accounts", accountID, "bridge_url"},
					channels.WhatsApp.Accounts[accountID].BridgeURL,
				)
				appendSecret(
					[]string{"channels", "whatsapp", "accounts", accountID, "token"},
					channels.WhatsApp.Accounts[accountID].Token,
				)
			}
		}
		if channels.Feishu != nil {
			appendSecret([]string{"channels", "feishu", "app_secret"}, channels.Feishu.AppSecret)
			appendSecret([]string{"channels", "feishu", "encrypt_key"}, channels.Feishu.EncryptKey)
			appendSecret(
				[]string{"channels", "feishu", "verification_token"},
				channels.Feishu.VerificationToken,
			)
			for _, accountID := range sortedMapKeys(channels.Feishu.Accounts) {
				account := channels.Feishu.Accounts[accountID]
				appendSecret(
					[]string{"channels", "feishu", "accounts", accountID, "token"},
					account.Token,
				)
				appendSecret(
					[]string{"channels", "feishu", "accounts", accountID, "app_secret"},
					account.AppSecret,
				)
				appendSecret(
					[]string{"channels", "feishu", "accounts", accountID, "encrypt_key"},
					account.EncryptKey,
				)
				appendSecret(
					[]string{"channels", "feishu", "accounts", accountID, "verification_token"},
					account.VerificationToken,
				)
			}
		}
	}
	if cfg.WebSocket != nil && cfg.WebSocket.PageRouter != nil {
		appendSecret(
			[]string{"websocket", "page_router", "api_key"},
			cfg.WebSocket.PageRouter.APIKey,
		)
	}
	if cfg.TwinRunner != nil {
		appendSecret([]string{"twin_runner", "secret"}, cfg.TwinRunner.Secret)
	}
	if cfg.McpServer != nil {
		appendSecret([]string{"mcp_server", "clientSecret"}, cfg.McpServer.ClientSecret)
	}
	return values
}

// ApplySecretPath 把显式敏感路径设置为新值，路径必须匹配预定义的敏感字段清单。
func ApplySecretPath(cfg *RuntimeConfig, path, value string) error {
	tokens, err := parseSecretPath(path)
	if err != nil {
		return err
	}
	return applySecretTokens(cfg, tokens, value, false, true)
}

// ClearSecretPath 清空显式敏感路径，路径必须匹配预定义的敏感字段清单。
func ClearSecretPath(cfg *RuntimeConfig, path string) error {
	tokens, err := parseSecretPath(path)
	if err != nil {
		return err
	}
	return applySecretTokens(cfg, tokens, "", true, false)
}

func inheritSecretPath(cfg *RuntimeConfig, path, value string) error {
	tokens, err := parseSecretPath(path)
	if err != nil {
		return err
	}
	return applySecretTokens(cfg, tokens, value, false, false)
}

func appendMCPSecretValues(values map[string]string, base []string, server *MCPConfig) {
	if server == nil {
		return
	}
	if server.Auth != "" {
		values[joinSecretPath(append(append([]string{}, base...), "auth")...)] = server.Auth
	}
	for _, key := range sortedMapKeys(server.Env) {
		if server.Env[key] != "" {
			values[joinSecretPath(append(append([]string{}, base...), "env", key)...)] = server.Env[key]
		}
	}
	for _, key := range sortedMapKeys(server.Headers) {
		if server.Headers[key] != "" {
			values[joinSecretPath(
				append(append([]string{}, base...), "http_headers", key)...,
			)] = server.Headers[key]
		}
	}
}

func parseSecretPath(path string) ([]string, error) {
	tokens, err := splitSecretPath(path)
	if err != nil {
		return nil, err
	}
	if !matchesSensitivePath(tokens) {
		return nil, newValidationError("secrets."+path, "path is not a supported sensitive field")
	}
	for _, token := range tokens {
		if token == "*" {
			return nil, newValidationError("secrets."+path, "wildcard paths cannot be written")
		}
	}
	return tokens, nil
}

func matchesSensitivePath(tokens []string) bool {
	for _, pattern := range sensitiveSecretPathPatterns {
		if len(pattern) != len(tokens) {
			continue
		}
		matched := true
		for i, expected := range pattern {
			if expected != "*" && expected != tokens[i] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func splitSecretPath(path string) ([]string, error) {
	var tokens []string
	var current strings.Builder
	escaped := false
	for _, r := range path {
		switch {
		case escaped:
			current.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == '.':
			if current.Len() == 0 {
				return nil, newValidationError("secrets."+path, "path contains an empty segment")
			}
			tokens = append(tokens, current.String())
			current.Reset()
		default:
			current.WriteRune(r)
		}
	}
	if escaped {
		return nil, newValidationError("secrets."+path, "path ends with an escape character")
	}
	if current.Len() == 0 {
		return nil, newValidationError("secrets."+path, "path contains an empty segment")
	}
	return append(tokens, current.String()), nil
}

func joinSecretPath(parts ...string) string {
	escaped := make([]string, len(parts))
	for i, part := range parts {
		part = strings.ReplaceAll(part, `\`, `\\`)
		part = strings.ReplaceAll(part, ".", `\.`)
		escaped[i] = part
	}
	return strings.Join(escaped, ".")
}

func applySecretTokens(
	cfg *RuntimeConfig,
	tokens []string,
	value string,
	clear bool,
	createMissing bool,
) error {
	if cfg == nil {
		return newValidationError("runtime", "runtime config is required")
	}
	writeString := func(target *string) {
		if clear {
			*target = ""
			return
		}
		*target = value
	}
	path := joinSecretPath(tokens...)
	parentMissing := func() error {
		return newValidationError("secrets."+path, "parent config does not exist")
	}

	switch tokens[0] {
	case "providers":
		provider := cfg.Providers[tokens[1]]
		if provider == nil {
			return parentMissing()
		}
		writeString(&provider.APIKey)
	case "mcp":
		server := findMCPConfig(cfg.MCP, tokens[1])
		if server == nil {
			return parentMissing()
		}
		if err := applyMCPSecret(server, tokens[2:], value, clear, createMissing); err != nil {
			return err
		}
	case "agents":
		agent := findAgentConfig(cfg.Agents, tokens[1])
		if agent == nil {
			return parentMissing()
		}
		if agent.MCPProvider == nil {
			if clear {
				return parentMissing()
			}
			agent.MCPProvider = make(map[string]*MCPConfig)
		}
		server := agent.MCPProvider[tokens[3]]
		if server == nil {
			if clear || !createMissing {
				return parentMissing()
			}
			server = &MCPConfig{Name: tokens[3]}
			agent.MCPProvider[tokens[3]] = server
		}
		if err := applyMCPSecret(server, tokens[4:], value, clear, createMissing); err != nil {
			return err
		}
	case "channels":
		return applyChannelSecret(cfg, tokens, value, clear)
	case "websocket":
		if cfg.WebSocket == nil || cfg.WebSocket.PageRouter == nil {
			return parentMissing()
		}
		writeString(&cfg.WebSocket.PageRouter.APIKey)
	case "twin_runner":
		if cfg.TwinRunner == nil {
			if clear {
				return parentMissing()
			}
			cfg.TwinRunner = &TwinRunnerConfig{}
		}
		writeString(&cfg.TwinRunner.Secret)
	case "mcp_server":
		if cfg.McpServer == nil {
			return parentMissing()
		}
		writeString(&cfg.McpServer.ClientSecret)
	default:
		return newValidationError("secrets."+path, "path is not a supported sensitive field")
	}
	return nil
}

func applyMCPSecret(server *MCPConfig, tokens []string, value string, clear bool, createMissing bool) error {
	switch tokens[0] {
	case "auth":
		if clear {
			server.Auth = ""
		} else {
			server.Auth = value
		}
	case "env":
		if !clear && !createMissing {
			if _, ok := server.Env[tokens[1]]; !ok {
				return newValidationError("secrets."+joinSecretPath(tokens...), "parent config does not exist")
			}
		}
		writeSecretMapValue(&server.Env, tokens[1], value, clear)
	case "http_headers":
		if !clear && !createMissing {
			if _, ok := server.Headers[tokens[1]]; !ok {
				return newValidationError("secrets."+joinSecretPath(tokens...), "parent config does not exist")
			}
		}
		writeSecretMapValue(&server.Headers, tokens[1], value, clear)
	default:
		return newValidationError("secrets."+joinSecretPath(tokens...), "path is not a supported sensitive field")
	}
	return nil
}

func applyChannelSecret(cfg *RuntimeConfig, tokens []string, value string, clear bool) error {
	if cfg.Channels == nil {
		return newValidationError("secrets."+joinSecretPath(tokens...), "parent config does not exist")
	}
	write := func(target *string) {
		if clear {
			*target = ""
		} else {
			*target = value
		}
	}
	writeAccount := func(account *AccountConfig) {
		switch tokens[4] {
		case "token":
			write(&account.Token)
		case "bridge_url":
			write(&account.BridgeURL)
		case "app_secret":
			write(&account.AppSecret)
		case "encrypt_key":
			write(&account.EncryptKey)
		case "verification_token":
			write(&account.VerificationToken)
		}
	}

	switch tokens[1] {
	case "wxcom":
		if cfg.Channels.WxCom == nil {
			return newValidationError("secrets."+joinSecretPath(tokens...), "parent config does not exist")
		}
		account, ok := cfg.Channels.WxCom.Accounts[tokens[3]]
		if !ok {
			return newValidationError("secrets."+joinSecretPath(tokens...), "parent config does not exist")
		}
		write(&account.Secret)
		cfg.Channels.WxCom.Accounts[tokens[3]] = account
	case "telegram":
		if cfg.Channels.Telegram == nil {
			return newValidationError("secrets."+joinSecretPath(tokens...), "parent config does not exist")
		}
		if len(tokens) == 3 {
			write(&cfg.Channels.Telegram.Token)
			return nil
		}
		account, ok := cfg.Channels.Telegram.Accounts[tokens[3]]
		if !ok {
			return newValidationError("secrets."+joinSecretPath(tokens...), "parent config does not exist")
		}
		writeAccount(&account)
		cfg.Channels.Telegram.Accounts[tokens[3]] = account
	case "whatsapp":
		if cfg.Channels.WhatsApp == nil {
			return newValidationError("secrets."+joinSecretPath(tokens...), "parent config does not exist")
		}
		if len(tokens) == 3 {
			write(&cfg.Channels.WhatsApp.BridgeURL)
			return nil
		}
		account, ok := cfg.Channels.WhatsApp.Accounts[tokens[3]]
		if !ok {
			return newValidationError("secrets."+joinSecretPath(tokens...), "parent config does not exist")
		}
		writeAccount(&account)
		cfg.Channels.WhatsApp.Accounts[tokens[3]] = account
	case "feishu":
		if cfg.Channels.Feishu == nil {
			return newValidationError("secrets."+joinSecretPath(tokens...), "parent config does not exist")
		}
		if len(tokens) == 3 {
			switch tokens[2] {
			case "app_secret":
				write(&cfg.Channels.Feishu.AppSecret)
			case "encrypt_key":
				write(&cfg.Channels.Feishu.EncryptKey)
			case "verification_token":
				write(&cfg.Channels.Feishu.VerificationToken)
			}
			return nil
		}
		account, ok := cfg.Channels.Feishu.Accounts[tokens[3]]
		if !ok {
			return newValidationError("secrets."+joinSecretPath(tokens...), "parent config does not exist")
		}
		writeAccount(&account)
		cfg.Channels.Feishu.Accounts[tokens[3]] = account
	default:
		return newValidationError("secrets."+joinSecretPath(tokens...), "path is not a supported sensitive field")
	}
	return nil
}

func writeSecretMapValue(values *map[string]string, key, value string, clear bool) {
	if clear {
		if *values != nil {
			delete(*values, key)
		}
		return
	}
	if *values == nil {
		*values = make(map[string]string)
	}
	(*values)[key] = value
}

func findMCPConfig(configs []*MCPConfig, token string) *MCPConfig {
	for _, server := range configs {
		if server != nil && server.Name == token {
			return server
		}
	}
	index, err := strconv.Atoi(token)
	if err != nil || index < 0 || index >= len(configs) {
		return nil
	}
	return configs[index]
}

func findAgentConfig(agents []*AgentConfig, token string) *AgentConfig {
	for _, agent := range agents {
		if agent != nil && agent.Name == token {
			return agent
		}
	}
	index, err := strconv.Atoi(token)
	if err != nil || index < 0 || index >= len(agents) {
		return nil
	}
	return agents[index]
}

func sortedMapKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedMCPConfigs(configs []*MCPConfig) []*MCPConfig {
	result := make([]*MCPConfig, 0, len(configs))
	for _, server := range configs {
		if server != nil {
			result = append(result, server)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return result
}

func sortedAgents(agents []*AgentConfig) []*AgentConfig {
	result := make([]*AgentConfig, 0, len(agents))
	for _, agent := range agents {
		if agent != nil {
			result = append(result, agent)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return result
}
