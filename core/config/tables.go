package config

import (
	"fmt"

	"github.com/kinwyb/buibuiCodex/core/db"
)

func runtimeToTables(runtime *RuntimeConfig, key []byte) (*db.ConfigTables, error) {
	if runtime == nil {
		return nil, newValidationError("runtime", "runtime config is required")
	}
	tables := &db.ConfigTables{
		Runtime: &db.ConfigRuntime{DockerImage: runtime.DockerImage},
	}

	if runtime.WebSocket != nil {
		ws := runtime.WebSocket
		tables.WebSocket = &db.ConfigWebSocket{
			Enabled:                ws.Enabled,
			Port:                   ws.Port,
			Host:                   ws.Host,
			Path:                   ws.Path,
			ReadTimeout:            ws.ReadTimeout,
			WriteTimeout:           ws.WriteTimeout,
			MaxClients:             ws.MaxClients,
			SendBuffer:             ws.SendBuffer,
			StreamCoalesce:         ws.StreamCoalesce,
			StreamCoalesceMs:       ws.StreamCoalesceMs,
			StreamCoalesceMaxBytes: ws.StreamCoalesceMaxBytes,
			HeartbeatInterval:      ws.HeartbeatInterval,
			ForwardAllChannels:     ws.ForwardAllChannels,
			DefaultAgent:           ws.DefaultAgent,
			Channel:                ws.Channel,
			FileDir:                ws.FileDir,
			MaxUploadSize:          ws.MaxUploadSize,
			FileTTL:                ws.FileTTL,
			AgentFiles:             ws.AgentFiles,
		}
		for i, origin := range ws.AllowOrigins {
			tables.WebSocketAllowedOrigins = append(tables.WebSocketAllowedOrigins, db.ConfigWebSocketAllowedOrigin{
				Position: i,
				Value:    origin,
			})
		}
		if ws.PageRouter != nil {
			apiKey, err := encryptOptionalSecret(key, ws.PageRouter.APIKey)
			if err != nil {
				return nil, fmt.Errorf("encrypt websocket.page_router.api_key: %w", err)
			}
			tables.PageRouter = &db.ConfigPageRouter{
				Enabled:          ws.PageRouter.Enabled,
				APIKeyCiphertext: apiKey,
				BaseURL:          ws.PageRouter.BaseURL,
				Model:            ws.PageRouter.Model,
				DeepAction:       ws.PageRouter.DeepAction,
				Annotate:         ws.PageRouter.Annotate,
				Timeout:          ws.PageRouter.Timeout,
				MaxPages:         ws.PageRouter.MaxPages,
				MaxActions:       ws.PageRouter.MaxActions,
			}
		}
	}

	if runtime.Delegation != nil {
		tables.Delegation = &db.ConfigDelegation{Enabled: runtime.Delegation.Enabled}
		for i, channel := range runtime.Delegation.AllowedChannels {
			tables.DelegationChannels = append(tables.DelegationChannels, db.ConfigDelegationChannel{
				Position: i,
				Value:    channel,
			})
		}
	}

	if runtime.McpServer != nil {
		secret, err := encryptOptionalSecret(key, runtime.McpServer.ClientSecret)
		if err != nil {
			return nil, fmt.Errorf("encrypt mcp_server.clientSecret: %w", err)
		}
		tables.MCPServer = &db.ConfigMCPServer{
			Name:                   runtime.McpServer.Name,
			Port:                   runtime.McpServer.Port,
			Version:                runtime.McpServer.Version,
			BaseURL:                runtime.McpServer.BaseURL,
			Host:                   runtime.McpServer.Host,
			Issuer:                 runtime.McpServer.Issuer,
			Audience:               runtime.McpServer.Audience,
			JWKSURL:                runtime.McpServer.JWKSURL,
			ClientID:               runtime.McpServer.ClientID,
			ClientSecretCiphertext: secret,
		}
		for _, name := range sortedMapKeys(runtime.McpServer.UserMap) {
			tables.MCPServerUserMap = append(tables.MCPServerUserMap, db.ConfigMCPServerUserMap{
				Key:   name,
				Value: runtime.McpServer.UserMap[name],
			})
		}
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
		tables.Telegram = &db.ConfigTelegramChannel{
			Enabled:         channels.Telegram.Enabled,
			TokenCiphertext: token,
		}
		for i, value := range channels.Telegram.AllowedIDs {
			tables.ChannelAllowedIDs = append(tables.ChannelAllowedIDs, db.ConfigChannelAllowedID{
				Channel:  "telegram",
				Position: i,
				Value:    value,
			})
		}
		if err := appendChannelAccounts(tables, "telegram", channels.Telegram.Accounts, key); err != nil {
			return err
		}
	}
	if channels.WhatsApp != nil {
		bridgeURL, err := encryptOptionalSecret(key, channels.WhatsApp.BridgeURL)
		if err != nil {
			return fmt.Errorf("encrypt channels.whatsapp.bridge_url: %w", err)
		}
		tables.WhatsApp = &db.ConfigWhatsAppChannel{
			Enabled:             channels.WhatsApp.Enabled,
			BridgeURLCiphertext: bridgeURL,
		}
		for i, value := range channels.WhatsApp.AllowedIDs {
			tables.ChannelAllowedIDs = append(tables.ChannelAllowedIDs, db.ConfigChannelAllowedID{
				Channel:  "whatsapp",
				Position: i,
				Value:    value,
			})
		}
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
		tables.Feishu = &db.ConfigFeishuChannel{
			Enabled:                     channels.Feishu.Enabled,
			AppID:                       channels.Feishu.AppID,
			AppSecretCiphertext:         appSecret,
			EncryptKeyCiphertext:        encryptKey,
			VerificationTokenCiphertext: verificationToken,
			WebhookPort:                 channels.Feishu.WebhookPort,
		}
		for i, value := range channels.Feishu.AllowedIDs {
			tables.ChannelAllowedIDs = append(tables.ChannelAllowedIDs, db.ConfigChannelAllowedID{
				Channel:  "feishu",
				Position: i,
				Value:    value,
			})
		}
		if err := appendChannelAccounts(tables, "feishu", channels.Feishu.Accounts, key); err != nil {
			return err
		}
	}
	if channels.CLI != nil {
		tables.CLI = &db.ConfigCLIChannel{
			Enabled:      channels.CLI.Enabled,
			DefaultAgent: channels.CLI.DefaultAgent,
		}
		for i, value := range channels.CLI.AllowedIDs {
			tables.ChannelAllowedIDs = append(tables.ChannelAllowedIDs, db.ConfigChannelAllowedID{
				Channel:  "cli",
				Position: i,
				Value:    value,
			})
		}
	}
	if channels.WxCom != nil {
		tables.WxCom = &db.ConfigWxComChannel{Enabled: channels.WxCom.Enabled}
		for i, accountID := range sortedMapKeys(channels.WxCom.Accounts) {
			account := channels.WxCom.Accounts[accountID]
			secret, err := encryptOptionalSecret(key, account.Secret)
			if err != nil {
				return fmt.Errorf("encrypt channels.wxcom.accounts.%s.secret: %w", accountID, err)
			}
			tables.WxComAccounts = append(tables.WxComAccounts, db.ConfigWxComAccount{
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
				Position:          i,
			})
			for j, value := range account.AllowedIDs {
				tables.WxComAllowedIDs = append(tables.WxComAllowedIDs, db.ConfigWxComAllowedID{
					AccountID: accountID,
					Position:  j,
					Value:     value,
				})
			}
			if account.DigitalTwin != nil {
				tables.WxComDigitalTwins = append(tables.WxComDigitalTwins, db.ConfigWxComDigitalTwin{
					AccountID:       accountID,
					Enabled:         account.DigitalTwin.Enabled,
					PrivateChatOnly: account.DigitalTwin.PrivateChatOnly,
				})
				for j, value := range account.DigitalTwin.AllowedSenders {
					tables.WxComDigitalSenders = append(
						tables.WxComDigitalSenders,
						db.ConfigWxComDigitalTwinAllowedSender{
							AccountID: accountID,
							Position:  j,
							Value:     value,
						},
					)
				}
				for _, name := range sortedMapKeys(account.DigitalTwin.UserMap) {
					tables.WxComDigitalUserMap = append(
						tables.WxComDigitalUserMap,
						db.ConfigWxComDigitalTwinUserMap{
							AccountID: accountID,
							Key:       name,
							Value:     account.DigitalTwin.UserMap[name],
						},
					)
				}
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
			Position:                    i,
		})
		for j, value := range account.AllowedIDs {
			tables.ChannelAllowedIDs = append(tables.ChannelAllowedIDs, db.ConfigChannelAllowedID{
				Channel:   channel,
				AccountID: accountID,
				Position:  j,
				Value:     value,
			})
		}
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
	if tables.Runtime != nil {
		runtime.DockerImage = tables.Runtime.DockerImage
	}
	if tables.WebSocket != nil {
		ws := &WebSocketConfig{
			Enabled:                tables.WebSocket.Enabled,
			Port:                   tables.WebSocket.Port,
			Host:                   tables.WebSocket.Host,
			Path:                   tables.WebSocket.Path,
			ReadTimeout:            tables.WebSocket.ReadTimeout,
			WriteTimeout:           tables.WebSocket.WriteTimeout,
			MaxClients:             tables.WebSocket.MaxClients,
			SendBuffer:             tables.WebSocket.SendBuffer,
			StreamCoalesce:         tables.WebSocket.StreamCoalesce,
			StreamCoalesceMs:       tables.WebSocket.StreamCoalesceMs,
			StreamCoalesceMaxBytes: tables.WebSocket.StreamCoalesceMaxBytes,
			HeartbeatInterval:      tables.WebSocket.HeartbeatInterval,
			ForwardAllChannels:     tables.WebSocket.ForwardAllChannels,
			DefaultAgent:           tables.WebSocket.DefaultAgent,
			Channel:                tables.WebSocket.Channel,
			FileDir:                tables.WebSocket.FileDir,
			MaxUploadSize:          tables.WebSocket.MaxUploadSize,
			FileTTL:                tables.WebSocket.FileTTL,
			AgentFiles:             tables.WebSocket.AgentFiles,
		}
		for _, origin := range tables.WebSocketAllowedOrigins {
			ws.AllowOrigins = append(ws.AllowOrigins, origin.Value)
		}
		if tables.PageRouter != nil {
			apiKey, err := decryptOptionalSecret(key, tables.PageRouter.APIKeyCiphertext)
			if err != nil {
				return nil, fmt.Errorf("decrypt websocket.page_router.api_key: %w", err)
			}
			ws.PageRouter = &PageRouterConfig{
				Enabled:    tables.PageRouter.Enabled,
				APIKey:     apiKey,
				BaseURL:    tables.PageRouter.BaseURL,
				Model:      tables.PageRouter.Model,
				DeepAction: tables.PageRouter.DeepAction,
				Annotate:   tables.PageRouter.Annotate,
				Timeout:    tables.PageRouter.Timeout,
				MaxPages:   tables.PageRouter.MaxPages,
				MaxActions: tables.PageRouter.MaxActions,
			}
		}
		runtime.WebSocket = ws
	}
	if tables.Delegation != nil {
		runtime.Delegation = &DelegationConfig{Enabled: tables.Delegation.Enabled}
		for _, channel := range tables.DelegationChannels {
			runtime.Delegation.AllowedChannels = append(runtime.Delegation.AllowedChannels, channel.Value)
		}
	}
	if tables.MCPServer != nil {
		secret, err := decryptOptionalSecret(key, tables.MCPServer.ClientSecretCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt mcp_server.clientSecret: %w", err)
		}
		runtime.McpServer = &MCPServerConfig{
			Name:         tables.MCPServer.Name,
			Port:         tables.MCPServer.Port,
			Version:      tables.MCPServer.Version,
			BaseURL:      tables.MCPServer.BaseURL,
			Host:         tables.MCPServer.Host,
			Issuer:       tables.MCPServer.Issuer,
			Audience:     tables.MCPServer.Audience,
			JWKSURL:      tables.MCPServer.JWKSURL,
			ClientID:     tables.MCPServer.ClientID,
			ClientSecret: secret,
		}
		if len(tables.MCPServerUserMap) > 0 {
			runtime.McpServer.UserMap = make(map[string]string, len(tables.MCPServerUserMap))
			for _, item := range tables.MCPServerUserMap {
				runtime.McpServer.UserMap[item.Key] = item.Value
			}
		}
	}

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
	return runtime, nil
}

func channelsFromTables(tables *db.ConfigTables, key []byte) (*ChannelsConfig, error) {
	if tables.Telegram == nil && tables.WhatsApp == nil && tables.Feishu == nil &&
		tables.CLI == nil && tables.WxCom == nil && len(tables.ThreadBindings) == 0 {
		return nil, nil
	}
	channels := &ChannelsConfig{}
	allowed := make(map[string][]string)
	for _, row := range tables.ChannelAllowedIDs {
		allowed[row.Channel+"\x00"+row.AccountID] = append(
			allowed[row.Channel+"\x00"+row.AccountID],
			row.Value,
		)
	}
	if tables.Telegram != nil {
		token, err := decryptOptionalSecret(key, tables.Telegram.TokenCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt channels.telegram.token: %w", err)
		}
		channels.Telegram = &TelegramChannelConfig{
			Enabled:    tables.Telegram.Enabled,
			Token:      token,
			AllowedIDs: allowed["telegram\x00"],
			Accounts:   make(map[string]AccountConfig),
		}
	}
	if tables.WhatsApp != nil {
		bridgeURL, err := decryptOptionalSecret(key, tables.WhatsApp.BridgeURLCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt channels.whatsapp.bridge_url: %w", err)
		}
		channels.WhatsApp = &WhatsAppChannelConfig{
			Enabled:    tables.WhatsApp.Enabled,
			BridgeURL:  bridgeURL,
			AllowedIDs: allowed["whatsapp\x00"],
			Accounts:   make(map[string]AccountConfig),
		}
	}
	if tables.Feishu != nil {
		appSecret, err := decryptOptionalSecret(key, tables.Feishu.AppSecretCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt channels.feishu.app_secret: %w", err)
		}
		encryptKey, err := decryptOptionalSecret(key, tables.Feishu.EncryptKeyCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt channels.feishu.encrypt_key: %w", err)
		}
		verificationToken, err := decryptOptionalSecret(key, tables.Feishu.VerificationTokenCiphertext)
		if err != nil {
			return nil, fmt.Errorf("decrypt channels.feishu.verification_token: %w", err)
		}
		channels.Feishu = &FeishuChannelConfig{
			Enabled:           tables.Feishu.Enabled,
			AppID:             tables.Feishu.AppID,
			AppSecret:         appSecret,
			EncryptKey:        encryptKey,
			VerificationToken: verificationToken,
			WebhookPort:       tables.Feishu.WebhookPort,
			AllowedIDs:        allowed["feishu\x00"],
			Accounts:          make(map[string]AccountConfig),
		}
	}
	if tables.CLI != nil {
		channels.CLI = &CLIChannelConfig{
			Enabled:      tables.CLI.Enabled,
			AllowedIDs:   allowed["cli\x00"],
			DefaultAgent: tables.CLI.DefaultAgent,
		}
	}

	for _, row := range tables.ChannelAccounts {
		account := AccountConfig{
			Enabled:      row.Enabled,
			Name:         row.Name,
			AllowedIDs:   allowed[row.Channel+"\x00"+row.AccountID],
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
	}

	if tables.WxCom != nil {
		channels.WxCom = &WxComChannelConfig{
			Enabled:  tables.WxCom.Enabled,
			Accounts: make(map[string]WxComAccountConfig),
		}
	}
	twins := make(map[string]*WxComDigitalTwinConfig)
	for _, row := range tables.WxComDigitalTwins {
		twins[row.AccountID] = &WxComDigitalTwinConfig{
			Enabled:         row.Enabled,
			PrivateChatOnly: row.PrivateChatOnly,
		}
	}
	senders := make(map[string][]string)
	for _, row := range tables.WxComDigitalSenders {
		senders[row.AccountID] = append(senders[row.AccountID], row.Value)
	}
	userMaps := make(map[string]map[string]string)
	for _, row := range tables.WxComDigitalUserMap {
		if userMaps[row.AccountID] == nil {
			userMaps[row.AccountID] = make(map[string]string)
		}
		userMaps[row.AccountID][row.Key] = row.Value
	}
	for _, row := range tables.WxComAccounts {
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
			AllowedIDs:        allowed["wxcom\x00"+row.AccountID],
			DefaultAgent:      row.DefaultAgent,
		}
		if twin := twins[row.AccountID]; twin != nil {
			twin.AllowedSenders = senders[row.AccountID]
			twin.UserMap = userMaps[row.AccountID]
			account.DigitalTwin = twin
		}
		if channels.WxCom != nil {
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
