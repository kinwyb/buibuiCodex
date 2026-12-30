package config

import (
	"fmt"
	"strings"

	"github.com/kinwyb/buibuiCodex/internal/db"
)

func runtimeToTables(runtime *RuntimeConfig, key []byte) (*db.ConfigTables, error) {
	if runtime == nil {
		return nil, newValidationError("runtime", "runtime config is required")
	}
	if err := runtime.normalizeUserMappings(); err != nil {
		return nil, err
	}
	tables := &db.ConfigTables{
		Runtime: &db.ConfigRuntime{DockerImage: runtime.DockerImage},
	}

	if runtime.WebSocket != nil {
		ws := runtime.WebSocket
		tables.Runtime.WebSocketEnabled = ws.Enabled
		tables.Runtime.WebSocketPort = ws.Port
		tables.Runtime.WebSocketHost = ws.Host
		tables.Runtime.WebSocketPath = ws.Path
		tables.Runtime.WebSocketReadTimeout = ws.ReadTimeout
		tables.Runtime.WebSocketWriteTimeout = ws.WriteTimeout
		tables.Runtime.WebSocketMaxClients = ws.MaxClients
		tables.Runtime.WebSocketSendBuffer = ws.SendBuffer
		tables.Runtime.WebSocketStreamCoalesce = ws.StreamCoalesce
		tables.Runtime.WebSocketStreamCoalesceMs = ws.StreamCoalesceMs
		tables.Runtime.WebSocketStreamCoalesceMaxBytes = ws.StreamCoalesceMaxBytes
		tables.Runtime.WebSocketHeartbeatInterval = ws.HeartbeatInterval
		tables.Runtime.WebSocketForwardAllChannels = ws.ForwardAllChannels
		tables.Runtime.WebSocketDefaultAgent = ws.DefaultAgent
		tables.Runtime.WebSocketChannel = ws.Channel
		tables.Runtime.WebSocketFileDir = ws.FileDir
		tables.Runtime.WebSocketMaxUploadSize = ws.MaxUploadSize
		tables.Runtime.WebSocketFileTTL = ws.FileTTL
		tables.Runtime.WebSocketAgentFiles = ws.AgentFiles
		for i, origin := range ws.AllowOrigins {
			tables.RuntimeAllowedOrigins = append(tables.RuntimeAllowedOrigins, db.ConfigRuntimeAllowedOrigin{
				Position: i,
				Value:    origin,
			})
		}
		if ws.PageRouter != nil {
			apiKey, err := encryptOptionalSecret(key, ws.PageRouter.APIKey)
			if err != nil {
				return nil, fmt.Errorf("encrypt websocket.page_router.api_key: %w", err)
			}
			tables.Runtime.PageRouterEnabled = ws.PageRouter.Enabled
			tables.Runtime.PageRouterAPIKeyCiphertext = apiKey
			tables.Runtime.PageRouterBaseURL = ws.PageRouter.BaseURL
			tables.Runtime.PageRouterModel = ws.PageRouter.Model
			tables.Runtime.PageRouterDeepAction = ws.PageRouter.DeepAction
			tables.Runtime.PageRouterAnnotate = ws.PageRouter.Annotate
			tables.Runtime.PageRouterTimeout = ws.PageRouter.Timeout
			tables.Runtime.PageRouterMaxPages = ws.PageRouter.MaxPages
			tables.Runtime.PageRouterMaxActions = ws.PageRouter.MaxActions
		}
	}

	if runtime.Delegation != nil {
		tables.Runtime.DelegationEnabled = runtime.Delegation.Enabled
	}

	twinRunner := runtime.TwinRunner
	if twinRunner == nil {
		twinRunner = &TwinRunnerConfig{}
	}
	twinRunner.SetDefaults()
	twinRunnerSecret, err := encryptOptionalSecret(key, twinRunner.Secret)
	if err != nil {
		return nil, fmt.Errorf("encrypt twin_runner.secret: %w", err)
	}
	tables.Runtime.TwinRunnerEnabled = twinRunner.Enabled
	tables.Runtime.TwinRunnerBaseURL = twinRunner.BaseURL
	tables.Runtime.TwinRunnerSecretCiphertext = twinRunnerSecret
	tables.Runtime.TwinRunnerReadyTimeoutSeconds = twinRunner.ReadyTimeoutSeconds
	tables.Runtime.TwinRunnerRequestTimeoutSeconds = twinRunner.RequestTimeoutSeconds
	tables.Runtime.TwinRunnerIdleCloseSeconds = twinRunner.IdleCloseSeconds

	if runtime.McpServer != nil {
		secret, err := encryptOptionalSecret(key, runtime.McpServer.ClientSecret)
		if err != nil {
			return nil, fmt.Errorf("encrypt mcp_server.clientSecret: %w", err)
		}
		tables.Runtime.MCPServerName = runtime.McpServer.Name
		tables.Runtime.MCPServerPort = runtime.McpServer.Port
		tables.Runtime.MCPServerVersion = runtime.McpServer.Version
		tables.Runtime.MCPServerBaseURL = runtime.McpServer.BaseURL
		tables.Runtime.MCPServerHost = runtime.McpServer.Host
		tables.Runtime.MCPServerIssuer = runtime.McpServer.Issuer
		tables.Runtime.MCPServerAudience = runtime.McpServer.Audience
		tables.Runtime.MCPServerJWKSURL = runtime.McpServer.JWKSURL
		tables.Runtime.MCPServerClientID = runtime.McpServer.ClientID
		tables.Runtime.MCPServerClientSecretCiphertext = secret
	}
	for i, mapping := range runtime.UserMappings {
		tables.UserMappings = append(tables.UserMappings, db.ConfigUserMapping{
			Type:     mapping.Type,
			Scope:    mapping.Scope,
			Source:   mapping.Source,
			Target:   mapping.Target,
			Position: i,
		})
	}

	for _, name := range sortedMapKeys(runtime.Providers) {
		provider := runtime.Providers[name]
		if provider == nil {
			continue
		}
		apiKey, err := encryptOptionalSecret(key, provider.APIKey)
		if err != nil {
			return nil, fmt.Errorf("encrypt providers.%s.api_key: %w", name, err)
		}
		tables.Providers = append(tables.Providers, db.ConfigProvider{
			Name:             name,
			ProviderType:     provider.Provider,
			APIBaseURL:       provider.APIBaseURL,
			DefaultModel:     provider.DefaultModel,
			APIKeyCiphertext: apiKey,
			IsDefault:        runtime.Provider == name,
		})
	}

	for i, server := range runtime.MCP {
		if server == nil {
			continue
		}
		auth, err := encryptOptionalSecret(key, server.Auth)
		if err != nil {
			return nil, fmt.Errorf("encrypt mcp.%s.auth: %w", server.Name, err)
		}
		row := db.ConfigMCP{
			Name:           server.Name,
			Enabled:        server.Enabled,
			Command:        server.Command,
			URL:            server.URL,
			AuthCiphertext: auth,
			Position:       i,
		}
		tables.MCPs = append(tables.MCPs, row)
		for j, arg := range server.Args {
			tables.MCPArgs = append(tables.MCPArgs, db.ConfigMCPArg{
				MCPName:  server.Name,
				Position: j,
				Value:    arg,
			})
		}
		for _, name := range sortedMapKeys(server.Env) {
			value, err := encryptOptionalSecret(key, server.Env[name])
			if err != nil {
				return nil, fmt.Errorf("encrypt mcp.%s.env.%s: %w", server.Name, name, err)
			}
			tables.MCPEnvs = append(tables.MCPEnvs, db.ConfigMCPEnv{
				MCPName:         server.Name,
				Key:             name,
				ValueCiphertext: value,
			})
		}
		for _, name := range sortedMapKeys(server.Headers) {
			value, err := encryptOptionalSecret(key, server.Headers[name])
			if err != nil {
				return nil, fmt.Errorf("encrypt mcp.%s.http_headers.%s: %w", server.Name, name, err)
			}
			tables.MCPHeaders = append(tables.MCPHeaders, db.ConfigMCPHeader{
				MCPName:         server.Name,
				Key:             name,
				ValueCiphertext: value,
			})
		}
	}

	for i, agent := range runtime.Agents {
		if agent == nil {
			continue
		}
		tables.Agents = append(tables.Agents, db.ConfigAgent{
			Name:         agent.Name,
			Description:  agent.Description,
			Provider:     agent.ProviderName,
			Model:        agent.Model,
			DockerImage:  agent.DockerImage,
			EnableMemory: agent.EnableMemory,
			IsDefault:    runtime.Agent == agent.Name,
			Position:     i,
		})
		for j, name := range agent.Mcp {
			tables.AgentMCPs = append(tables.AgentMCPs, db.ConfigAgentMCP{
				AgentName: agent.Name,
				MCPName:   name,
				Position:  j,
			})
		}
		for j, name := range sortedMapKeys(agent.MCPProvider) {
			server := agent.MCPProvider[name]
			if server == nil {
				continue
			}
			auth, err := encryptOptionalSecret(key, server.Auth)
			if err != nil {
				return nil, fmt.Errorf("encrypt agents.%s.mcp_provider.%s.auth: %w", agent.Name, name, err)
			}
			tables.AgentOverrides = append(tables.AgentOverrides, db.ConfigAgentMCPOverride{
				AgentName:      agent.Name,
				MCPName:        name,
				Enabled:        server.Enabled,
				Command:        server.Command,
				URL:            server.URL,
				AuthCiphertext: auth,
				Position:       j,
			})
			for k, arg := range server.Args {
				tables.AgentOverrideArgs = append(tables.AgentOverrideArgs, db.ConfigAgentMCPOverrideArg{
					AgentName: agent.Name,
					MCPName:   name,
					Position:  k,
					Value:     arg,
				})
			}
			for _, keyName := range sortedMapKeys(server.Env) {
				value, err := encryptOptionalSecret(key, server.Env[keyName])
				if err != nil {
					return nil, fmt.Errorf(
						"encrypt agents.%s.mcp_provider.%s.env.%s: %w",
						agent.Name,
						name,
						keyName,
						err,
					)
				}
				tables.AgentOverrideEnvs = append(tables.AgentOverrideEnvs, db.ConfigAgentMCPOverrideEnv{
					AgentName:       agent.Name,
					MCPName:         name,
					Key:             keyName,
					ValueCiphertext: value,
				})
			}
			for _, keyName := range sortedMapKeys(server.Headers) {
				value, err := encryptOptionalSecret(key, server.Headers[keyName])
				if err != nil {
					return nil, fmt.Errorf(
						"encrypt agents.%s.mcp_provider.%s.http_headers.%s: %w",
						agent.Name,
						name,
						keyName,
						err,
					)
				}
				tables.AgentOverrideHeads = append(tables.AgentOverrideHeads, db.ConfigAgentMCPOverrideHeader{
					AgentName:       agent.Name,
					MCPName:         name,
					Key:             keyName,
					ValueCiphertext: value,
				})
			}
		}
	}

	if err := appendRuntimeTables(tables, runtime, key); err != nil {
		return nil, err
	}
	return tables, nil
}

func appendRuntimeTables(tables *db.ConfigTables, runtime *RuntimeConfig, key []byte) error {
	channels := runtime.Channels
	if channels == nil {
		return nil
	}
	if channels.Telegram != nil {
		token, err := encryptOptionalSecret(key, channels.Telegram.Token)
		if err != nil {
			return fmt.Errorf("encrypt channels.telegram.token: %w", err)
		}
		tables.Channels = append(tables.Channels, db.ConfigChannel{
			Channel:         "telegram",
			Enabled:         channels.Telegram.Enabled,
			TokenCiphertext: token,
			AllowedIDs:      joinCSV(channels.Telegram.AllowedIDs),
		})
		if err := appendChannelAccounts(tables, "telegram", channels.Telegram.Accounts, key); err != nil {
			return err
		}
	}
	if channels.WhatsApp != nil {
		bridgeURL, err := encryptOptionalSecret(key, channels.WhatsApp.BridgeURL)
		if err != nil {
			return fmt.Errorf("encrypt channels.whatsapp.bridge_url: %w", err)
		}
		tables.Channels = append(tables.Channels, db.ConfigChannel{
			Channel:             "whatsapp",
			Enabled:             channels.WhatsApp.Enabled,
			BridgeURLCiphertext: bridgeURL,
			AllowedIDs:          joinCSV(channels.WhatsApp.AllowedIDs),
		})
		if err := appendChannelAccounts(tables, "whatsapp", channels.WhatsApp.Accounts, key); err != nil {
			return err
		}
	}
	if channels.Feishu != nil {
		appSecret, err := encryptOptionalSecret(key, channels.Feishu.AppSecret)
		if err != nil {
			return fmt.Errorf("encrypt channels.feishu.app_secret: %w", err)
		}
		encryptKey, err := encryptOptionalSecret(key, channels.Feishu.EncryptKey)
		if err != nil {
			return fmt.Errorf("encrypt channels.feishu.encrypt_key: %w", err)
		}
		verificationToken, err := encryptOptionalSecret(key, channels.Feishu.VerificationToken)
		if err != nil {
			return fmt.Errorf("encrypt channels.feishu.verification_token: %w", err)
		}
		tables.Channels = append(tables.Channels, db.ConfigChannel{
			Channel:                     "feishu",
			Enabled:                     channels.Feishu.Enabled,
			AppID:                       channels.Feishu.AppID,
			AppSecretCiphertext:         appSecret,
			EncryptKeyCiphertext:        encryptKey,
			VerificationTokenCiphertext: verificationToken,
			WebhookPort:                 channels.Feishu.WebhookPort,
			AllowedIDs:                  joinCSV(channels.Feishu.AllowedIDs),
		})
		if err := appendChannelAccounts(tables, "feishu", channels.Feishu.Accounts, key); err != nil {
			return err
		}
	}
	if channels.CLI != nil {
		tables.Channels = append(tables.Channels, db.ConfigChannel{
			Channel:      "cli",
			Enabled:      channels.CLI.Enabled,
			DefaultAgent: channels.CLI.DefaultAgent,
			AllowedIDs:   joinCSV(channels.CLI.AllowedIDs),
		})
	}
	if channels.WxCom != nil {
		tables.Channels = append(tables.Channels, db.ConfigChannel{
			Channel: "wxcom",
			Enabled: channels.WxCom.Enabled,
		})
		for i, accountID := range sortedMapKeys(channels.WxCom.Accounts) {
			account := channels.WxCom.Accounts[accountID]
			secret, err := encryptOptionalSecret(key, account.Secret)
			if err != nil {
				return fmt.Errorf("encrypt channels.wxcom.accounts.%s.secret: %w", accountID, err)
			}
			tables.ChannelAccounts = append(tables.ChannelAccounts, db.ConfigChannelAccount{
				Channel:           "wxcom",
				AccountID:         accountID,
				Enabled:           account.Enabled,
				BotID:             account.BotID,
				SecretCiphertext:  secret,
				WSURL:             account.WSURL,
				HeartbeatInterval: account.HeartbeatInterval,
				ReconnectInterval: account.ReconnectInterval,
				MaxReconnect:      account.MaxReconnect,
				RequestTimeout:    account.RequestTimeout,
				DefaultAgent:      account.DefaultAgent,
				AllowedIDs:        joinCSV(account.AllowedIDs),
				Position:          i,
			})
			if account.DigitalTwin != nil {
				tables.ChannelDigitalTwins = append(tables.ChannelDigitalTwins, db.ConfigChannelDigitalTwin{
					Channel:         "wxcom",
					AccountID:       accountID,
					Enabled:         account.DigitalTwin.Enabled,
					Mode:            account.DigitalTwin.ModeOrDefault(),
					OfflineFallback: account.DigitalTwin.OfflineFallbackOrDefault(),
					PrivateChatOnly: account.DigitalTwin.PrivateChatOnly,
					AllowedSenders:  joinCSV(account.DigitalTwin.AllowedSenders),
					FixedUser:       account.DigitalTwin.FixedUser,
				})
			}
		}
	}
	for i, binding := range channels.ThreadBindings {
		tables.ThreadBindings = append(tables.ThreadBindings, db.ConfigThreadBinding{
			SessionKey:    binding.SessionKey,
			TargetChannel: binding.TargetChannel,
			TargetAgent:   binding.TargetAgent,
			Priority:      binding.Priority,
			Position:      i,
		})
	}
	return nil
}

func appendChannelAccounts(
	tables *db.ConfigTables,
	channel string,
	accounts map[string]AccountConfig,
	key []byte,
) error {
	for i, accountID := range sortedMapKeys(accounts) {
		account := accounts[accountID]
		token, err := encryptOptionalSecret(key, account.Token)
		if err != nil {
			return fmt.Errorf("encrypt channels.%s.accounts.%s.token: %w", channel, accountID, err)
		}
		bridgeURL, err := encryptOptionalSecret(key, account.BridgeURL)
		if err != nil {
			return fmt.Errorf("encrypt channels.%s.accounts.%s.bridge_url: %w", channel, accountID, err)
		}
		appSecret, err := encryptOptionalSecret(key, account.AppSecret)
		if err != nil {
			return fmt.Errorf("encrypt channels.%s.accounts.%s.app_secret: %w", channel, accountID, err)
		}
		encryptKey, err := encryptOptionalSecret(key, account.EncryptKey)
		if err != nil {
			return fmt.Errorf("encrypt channels.%s.accounts.%s.encrypt_key: %w", channel, accountID, err)
		}
		verificationToken, err := encryptOptionalSecret(key, account.VerificationToken)
		if err != nil {
			return fmt.Errorf(
				"encrypt channels.%s.accounts.%s.verification_token: %w",
				channel,
				accountID,
				err,
			)
		}
		tables.ChannelAccounts = append(tables.ChannelAccounts, db.ConfigChannelAccount{
			Channel:                     channel,
			AccountID:                   accountID,
			Name:                        account.Name,
			Enabled:                     account.Enabled,
			TokenCiphertext:             token,
			BridgeURLCiphertext:         bridgeURL,
			AppID:                       account.AppID,
			AppSecretCiphertext:         appSecret,
			EncryptKeyCiphertext:        encryptKey,
			VerificationTokenCiphertext: verificationToken,
			WebhookPort:                 account.WebhookPort,
			DefaultAgent:                account.DefaultAgent,
			AllowedIDs:                  joinCSV(account.AllowedIDs),
			Position:                    i,
		})
	}
	return nil
}

func tablesToRuntime(tables *db.ConfigTables, key []byte, workspace string) (*RuntimeConfig, error) {
	if tables == nil {
		return nil, newValidationError("runtime", "config tables are required")
	}
	runtime := &RuntimeConfig{
		ManagerConfig: ManagerConfig{
			Providers: make(map[string]*ProviderConfig),
			Workspace: workspace,
		},
	}
	if table := tables.Runtime; table != nil {
		runtime.DockerImage = table.DockerImage
		ws := &WebSocketConfig{
			Enabled:                table.WebSocketEnabled,
			Port:                   table.WebSocketPort,
			Host:                   table.WebSocketHost,
			Path:                   table.WebSocketPath,
			ReadTimeout:            table.WebSocketReadTimeout,
			WriteTimeout:           table.WebSocketWriteTimeout,
			MaxClients:             table.WebSocketMaxClients,
			SendBuffer:             table.WebSocketSendBuffer,
			StreamCoalesce:         table.WebSocketStreamCoalesce,
			StreamCoalesceMs:       table.WebSocketStreamCoalesceMs,
			StreamCoalesceMaxBytes: table.WebSocketStreamCoalesceMaxBytes,
			HeartbeatInterval:      table.WebSocketHeartbeatInterval,
			ForwardAllChannels:     table.WebSocketForwardAllChannels,
			DefaultAgent:           table.WebSocketDefaultAgent,
			Channel:                table.WebSocketChannel,
			FileDir:                table.WebSocketFileDir,
			MaxUploadSize:          table.WebSocketMaxUploadSize,
			FileTTL:                table.WebSocketFileTTL,
			AgentFiles:             table.WebSocketAgentFiles,
		}
		for _, origin := range tables.RuntimeAllowedOrigins {
			ws.AllowOrigins = append(ws.AllowOrigins, origin.Value)
		}
		apiKey, err := decryptOptionalSecret(key, table.PageRouterAPIKeyCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt websocket.page_router.api_key: %w", err)
		}
		ws.PageRouter = &PageRouterConfig{
			Enabled:    table.PageRouterEnabled,
			APIKey:     apiKey,
			BaseURL:    table.PageRouterBaseURL,
			Model:      table.PageRouterModel,
			DeepAction: table.PageRouterDeepAction,
			Annotate:   table.PageRouterAnnotate,
			Timeout:    table.PageRouterTimeout,
			MaxPages:   table.PageRouterMaxPages,
			MaxActions: table.PageRouterMaxActions,
		}
		runtime.WebSocket = ws
		runtime.Delegation = &DelegationConfig{Enabled: table.DelegationEnabled}
		secret, err := decryptOptionalSecret(key, table.MCPServerClientSecretCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt mcp_server.clientSecret: %w", err)
		}
		runtime.McpServer = &MCPServerConfig{
			Name:         table.MCPServerName,
			Port:         table.MCPServerPort,
			Version:      table.MCPServerVersion,
			BaseURL:      table.MCPServerBaseURL,
			Host:         table.MCPServerHost,
			Issuer:       table.MCPServerIssuer,
			Audience:     table.MCPServerAudience,
			JWKSURL:      table.MCPServerJWKSURL,
			ClientID:     table.MCPServerClientID,
			ClientSecret: secret,
		}
		twinRunnerSecret, err := decryptOptionalSecret(key, table.TwinRunnerSecretCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt twin_runner.secret: %w", err)
		}
		runtime.TwinRunner = &TwinRunnerConfig{
			Enabled:               table.TwinRunnerEnabled,
			BaseURL:               table.TwinRunnerBaseURL,
			Secret:                twinRunnerSecret,
			ReadyTimeoutSeconds:   table.TwinRunnerReadyTimeoutSeconds,
			RequestTimeoutSeconds: table.TwinRunnerRequestTimeoutSeconds,
			IdleCloseSeconds:      table.TwinRunnerIdleCloseSeconds,
		}
	}
	if runtime.TwinRunner == nil {
		runtime.TwinRunner = &TwinRunnerConfig{}
	}
	runtime.TwinRunner.SetDefaults()

	for _, row := range tables.Providers {
		apiKey, err := decryptOptionalSecret(key, row.APIKeyCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt providers.%s.api_key: %w", row.Name, err)
		}
		runtime.Providers[row.Name] = &ProviderConfig{
			Provider:     row.ProviderType,
			APIKey:       apiKey,
			APIBaseURL:   row.APIBaseURL,
			DefaultModel: row.DefaultModel,
		}
		if row.IsDefault {
			runtime.Provider = row.Name
		}
	}

	mcpByID := make(map[uint64]*MCPConfig, len(tables.MCPs))
	for _, row := range tables.MCPs {
		auth, err := decryptOptionalSecret(key, row.AuthCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt mcp.%s.auth: %w", row.Name, err)
		}
		server := &MCPConfig{
			Name:    row.Name,
			Enabled: row.Enabled,
			Command: row.Command,
			URL:     row.URL,
			Auth:    auth,
		}
		runtime.MCP = append(runtime.MCP, server)
		mcpByID[row.ID] = server
	}
	for _, row := range tables.MCPArgs {
		if server := mcpByID[row.MCPID]; server != nil {
			server.Args = append(server.Args, row.Value)
		}
	}
	for _, row := range tables.MCPEnvs {
		server := mcpByID[row.MCPID]
		if server == nil {
			continue
		}
		value, err := decryptOptionalSecret(key, row.ValueCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt mcp.%s.env.%s: %w", server.Name, row.Key, err)
		}
		if server.Env == nil {
			server.Env = make(map[string]string)
		}
		server.Env[row.Key] = value
	}
	for _, row := range tables.MCPHeaders {
		server := mcpByID[row.MCPID]
		if server == nil {
			continue
		}
		value, err := decryptOptionalSecret(key, row.ValueCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt mcp.%s.http_headers.%s: %w", server.Name, row.Key, err)
		}
		if server.Headers == nil {
			server.Headers = make(map[string]string)
		}
		server.Headers[row.Key] = value
	}

	agentByID := make(map[uint64]*AgentConfig, len(tables.Agents))
	for _, row := range tables.Agents {
		agent := &AgentConfig{
			Name:         row.Name,
			Description:  row.Description,
			ProviderName: row.Provider,
			Model:        row.Model,
			DockerImage:  row.DockerImage,
			EnableMemory: row.EnableMemory,
		}
		runtime.Agents = append(runtime.Agents, agent)
		agentByID[row.ID] = agent
		if row.IsDefault {
			runtime.Agent = row.Name
		}
	}
	for _, row := range tables.AgentMCPs {
		if agent := agentByID[row.AgentID]; agent != nil {
			agent.Mcp = append(agent.Mcp, row.MCPName)
		}
	}
	overrideByID := make(map[uint64]*MCPConfig, len(tables.AgentOverrides))
	for _, row := range tables.AgentOverrides {
		agent := agentByID[row.AgentID]
		if agent == nil {
			continue
		}
		auth, err := decryptOptionalSecret(key, row.AuthCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt agents.%s.mcp_provider.%s.auth: %w", agent.Name, row.MCPName, err)
		}
		server := &MCPConfig{
			Name:    row.MCPName,
			Enabled: row.Enabled,
			Command: row.Command,
			URL:     row.URL,
			Auth:    auth,
		}
		if agent.MCPProvider == nil {
			agent.MCPProvider = make(map[string]*MCPConfig)
		}
		agent.MCPProvider[row.MCPName] = server
		overrideByID[row.ID] = server
	}
	for _, row := range tables.AgentOverrideArgs {
		if server := overrideByID[row.OverrideID]; server != nil {
			server.Args = append(server.Args, row.Value)
		}
	}
	for _, row := range tables.AgentOverrideEnvs {
		server := overrideByID[row.OverrideID]
		if server == nil {
			continue
		}
		value, err := decryptOptionalSecret(key, row.ValueCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt agent mcp env %s: %w", row.Key, err)
		}
		if server.Env == nil {
			server.Env = make(map[string]string)
		}
		server.Env[row.Key] = value
	}
	for _, row := range tables.AgentOverrideHeads {
		server := overrideByID[row.OverrideID]
		if server == nil {
			continue
		}
		value, err := decryptOptionalSecret(key, row.ValueCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt agent mcp header %s: %w", row.Key, err)
		}
		if server.Headers == nil {
			server.Headers = make(map[string]string)
		}
		server.Headers[row.Key] = value
	}

	channels, err := channelsFromTables(tables, key)
	if err != nil {
		return nil, err
	}
	runtime.Channels = channels
	for _, row := range tables.UserMappings {
		runtime.UserMappings = append(runtime.UserMappings, UserMappingConfig{
			Type:   row.Type,
			Scope:  row.Scope,
			Source: row.Source,
			Target: row.Target,
		})
	}
	if len(runtime.UserMappings) == 0 {
		runtime.UserMappings = runtime.legacyUserMappings()
	}
	runtime.applyUserMappings()
	return runtime, nil
}

func channelsFromTables(tables *db.ConfigTables, key []byte) (*ChannelsConfig, error) {
	if len(tables.Channels) == 0 && len(tables.ChannelAccounts) == 0 &&
		len(tables.ThreadBindings) == 0 {
		return nil, nil
	}
	channels := &ChannelsConfig{}
	for _, row := range tables.Channels {
		switch row.Channel {
		case "telegram":
			token, err := decryptOptionalSecret(key, row.TokenCiphertext)
			if err != nil {
				return nil, fmt.Errorf("decrypt channels.telegram.token: %w", err)
			}
			channels.Telegram = &TelegramChannelConfig{
				Enabled:    row.Enabled,
				Token:      token,
				AllowedIDs: splitCSV(row.AllowedIDs),
				Accounts:   make(map[string]AccountConfig),
			}
		case "whatsapp":
			bridgeURL, err := decryptOptionalSecret(key, row.BridgeURLCiphertext)
			if err != nil {
				return nil, fmt.Errorf("decrypt channels.whatsapp.bridge_url: %w", err)
			}
			channels.WhatsApp = &WhatsAppChannelConfig{
				Enabled:    row.Enabled,
				BridgeURL:  bridgeURL,
				AllowedIDs: splitCSV(row.AllowedIDs),
				Accounts:   make(map[string]AccountConfig),
			}
		case "feishu":
			appSecret, err := decryptOptionalSecret(key, row.AppSecretCiphertext)
			if err != nil {
				return nil, fmt.Errorf("decrypt channels.feishu.app_secret: %w", err)
			}
			encryptKey, err := decryptOptionalSecret(key, row.EncryptKeyCiphertext)
			if err != nil {
				return nil, fmt.Errorf("decrypt channels.feishu.encrypt_key: %w", err)
			}
			verificationToken, err := decryptOptionalSecret(key, row.VerificationTokenCiphertext)
			if err != nil {
				return nil, fmt.Errorf("decrypt channels.feishu.verification_token: %w", err)
			}
			channels.Feishu = &FeishuChannelConfig{
				Enabled:           row.Enabled,
				AppID:             row.AppID,
				AppSecret:         appSecret,
				EncryptKey:        encryptKey,
				VerificationToken: verificationToken,
				WebhookPort:       row.WebhookPort,
				AllowedIDs:        splitCSV(row.AllowedIDs),
				Accounts:          make(map[string]AccountConfig),
			}
		case "cli":
			channels.CLI = &CLIChannelConfig{
				Enabled:      row.Enabled,
				AllowedIDs:   splitCSV(row.AllowedIDs),
				DefaultAgent: row.DefaultAgent,
			}
		case "wxcom":
			channels.WxCom = &WxComChannelConfig{
				Enabled:  row.Enabled,
				Accounts: make(map[string]WxComAccountConfig),
			}
		}
	}

	twins := make(map[string]*DigitalTwinConfig)
	for _, row := range tables.ChannelDigitalTwins {
		if row.Channel != "wxcom" {
			continue
		}
		twins[row.AccountID] = &DigitalTwinConfig{
			Enabled:         row.Enabled,
			Mode:            row.Mode,
			OfflineFallback: row.OfflineFallback,
			PrivateChatOnly: row.PrivateChatOnly,
			AllowedSenders:  splitCSV(row.AllowedSenders),
			FixedUser:       row.FixedUser,
		}
	}

	for _, row := range tables.ChannelAccounts {
		switch row.Channel {
		case "telegram", "whatsapp", "feishu":
			account := AccountConfig{
				Enabled:      row.Enabled,
				Name:         row.Name,
				AllowedIDs:   splitCSV(row.AllowedIDs),
				AppID:        row.AppID,
				WebhookPort:  row.WebhookPort,
				DefaultAgent: row.DefaultAgent,
			}
			var err error
			if account.Token, err = decryptOptionalSecret(key, row.TokenCiphertext); err != nil {
				return nil, fmt.Errorf("decrypt channels.%s.accounts.%s.token: %w", row.Channel, row.AccountID, err)
			}
			if account.BridgeURL, err = decryptOptionalSecret(key, row.BridgeURLCiphertext); err != nil {
				return nil, fmt.Errorf(
					"decrypt channels.%s.accounts.%s.bridge_url: %w",
					row.Channel,
					row.AccountID,
					err,
				)
			}
			if account.AppSecret, err = decryptOptionalSecret(key, row.AppSecretCiphertext); err != nil {
				return nil, fmt.Errorf(
					"decrypt channels.%s.accounts.%s.app_secret: %w",
					row.Channel,
					row.AccountID,
					err,
				)
			}
			if account.EncryptKey, err = decryptOptionalSecret(key, row.EncryptKeyCiphertext); err != nil {
				return nil, fmt.Errorf(
					"decrypt channels.%s.accounts.%s.encrypt_key: %w",
					row.Channel,
					row.AccountID,
					err,
				)
			}
			if account.VerificationToken, err = decryptOptionalSecret(key, row.VerificationTokenCiphertext); err != nil {
				return nil, fmt.Errorf(
					"decrypt channels.%s.accounts.%s.verification_token: %w",
					row.Channel,
					row.AccountID,
					err,
				)
			}
			switch row.Channel {
			case "telegram":
				if channels.Telegram != nil {
					channels.Telegram.Accounts[row.AccountID] = account
				}
			case "whatsapp":
				if channels.WhatsApp != nil {
					channels.WhatsApp.Accounts[row.AccountID] = account
				}
			case "feishu":
				if channels.Feishu != nil {
					channels.Feishu.Accounts[row.AccountID] = account
				}
			}
		case "wxcom":
			if channels.WxCom == nil {
				continue
			}
			secret, err := decryptOptionalSecret(key, row.SecretCiphertext)
			if err != nil {
				return nil, fmt.Errorf("decrypt channels.wxcom.accounts.%s.secret: %w", row.AccountID, err)
			}
			account := WxComAccountConfig{
				Enabled:           row.Enabled,
				BotID:             row.BotID,
				Secret:            secret,
				WSURL:             row.WSURL,
				HeartbeatInterval: row.HeartbeatInterval,
				ReconnectInterval: row.ReconnectInterval,
				MaxReconnect:      row.MaxReconnect,
				RequestTimeout:    row.RequestTimeout,
				AllowedIDs:        splitCSV(row.AllowedIDs),
				DefaultAgent:      row.DefaultAgent,
			}
			if twin := twins[row.AccountID]; twin != nil {
				account.DigitalTwin = twin
			}
			channels.WxCom.Accounts[row.AccountID] = account
		}
	}

	for _, row := range tables.ThreadBindings {
		channels.ThreadBindings = append(channels.ThreadBindings, ThreadBindingConfig{
			SessionKey:    row.SessionKey,
			TargetChannel: row.TargetChannel,
			TargetAgent:   row.TargetAgent,
			Priority:      row.Priority,
		})
	}
	return channels, nil
}

func encryptOptionalSecret(key []byte, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	return EncryptPayload(key, []byte(value))
}

func decryptOptionalSecret(key []byte, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	plaintext, err := DecryptPayload(key, value)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

func joinCSV(values []string) string {
	return strings.Join(values, ",")
}

func splitCSV(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			result = append(result, part)
		}
	}
	return result
}
