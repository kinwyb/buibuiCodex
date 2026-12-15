package config

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kinwyb/buibuiCodex/core/db"
)

type testServiceBackend struct {
	service   *Service
	store     db.IConfig
	storage   db.IStorage
	workspace string
	key       []byte
}

func TestServiceImportEncryptsValidatedRuntime(t *testing.T) {
	backend := openTestService(t)
	runtime := validRuntimeConfig(backend.workspace)
	runtime.Providers["openai"].APIKey = "sk-database-secret"
	account := runtime.Channels.WxCom.Accounts["work"]
	account.Secret = "wxcom-database-secret"
	runtime.Channels.WxCom.Accounts["work"] = account
	runtime.TwinRunner = &TwinRunnerConfig{
		Enabled:               true,
		BaseURL:               "http://127.0.0.1:8770",
		Secret:                "runner-database-secret",
		ReadyTimeoutSeconds:   10,
		IdleCloseMinutes:      10,
		RequestTimeoutSeconds: 15,
	}

	revisionID, err := backend.service.Import(t.Context(), runtime, "initial import")
	if err != nil {
		t.Fatalf("Import() error = %v", err)
	}
	revision, err := backend.store.GetRevision(t.Context(), revisionID)
	if err != nil {
		t.Fatalf("GetRevision() error = %v", err)
	}
	if !strings.HasPrefix(revision.Payload, "v1:") {
		t.Fatalf("payload = %q", revision.Payload)
	}
	if strings.Contains(revision.Payload, "sk-database-secret") ||
		strings.Contains(revision.Payload, "wxcom-database-secret") ||
		strings.Contains(revision.Payload, "runner-database-secret") {
		t.Fatal("encrypted database payload contains secret plaintext")
	}
	if len(revision.Checksum) != 64 {
		t.Fatalf("checksum length = %d", len(revision.Checksum))
	}
	if _, err := backend.store.GetActive(t.Context()); !errors.Is(err, db.ErrConfigActiveNotFound) {
		t.Fatalf("GetActive() error = %v, want ErrConfigActiveNotFound", err)
	}

	loaded, err := backend.service.Load(t.Context(), revisionID)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, runtime) {
		t.Fatalf("loaded runtime differs from input\nloaded=%#v\ninput=%#v", loaded, runtime)
	}
}

func TestServiceImportRejectsInvalidRuntimeWithoutRevision(t *testing.T) {
	backend := openTestService(t)
	runtime := validRuntimeConfig(backend.workspace)
	runtime.Agents[0].ProviderName = "missing"

	if _, err := backend.service.Import(t.Context(), runtime, "invalid"); err == nil {
		t.Fatal("Import() error = nil")
	}
	revisions, err := backend.service.ListRevisions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(revisions) != 0 {
		t.Fatalf("invalid runtime created revisions: %#v", revisions)
	}
}

func TestServiceRejectsCorruptPayloadChecksumAndSchema(t *testing.T) {
	backend := openTestService(t)
	gdb := backend.storage.GetDB()

	decryptRevision, err := backend.service.Import(t.Context(), validRuntimeConfig(backend.workspace), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gdb.Model(&db.ConfigRevision{}).
		Where("id = ?", decryptRevision).
		Update("payload", "v1:broken").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := backend.service.Load(t.Context(), decryptRevision); !errors.Is(err, ErrConfigDecrypt) {
		t.Fatalf("Load(corrupt) error = %v, want ErrConfigDecrypt", err)
	}

	checksumRevision, err := backend.service.Import(t.Context(), validRuntimeConfig(backend.workspace), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gdb.Model(&db.ConfigRevision{}).
		Where("id = ?", checksumRevision).
		Update("checksum", strings.Repeat("0", 64)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := backend.service.Load(t.Context(), checksumRevision); !errors.Is(err, ErrConfigChecksum) {
		t.Fatalf("Load(checksum) error = %v, want ErrConfigChecksum", err)
	}

	schemaRevision, err := backend.service.Import(t.Context(), validRuntimeConfig(backend.workspace), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gdb.Model(&db.ConfigRevision{}).
		Where("id = ?", schemaRevision).
		Update("schema_version", 99).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := backend.service.Load(t.Context(), schemaRevision); !errors.Is(err, ErrConfigSchemaVersion) {
		t.Fatalf("Load(schema) error = %v, want ErrConfigSchemaVersion", err)
	}
}

func TestServiceActivateValidatesAndLoadsActiveRevision(t *testing.T) {
	backend := openTestService(t)
	revisionID, err := backend.service.Import(t.Context(), validRuntimeConfig(backend.workspace), "activate")
	if err != nil {
		t.Fatal(err)
	}
	previous, err := backend.service.Activate(t.Context(), revisionID, "activate")
	if err != nil {
		t.Fatalf("Activate() error = %v", err)
	}
	if previous != 0 {
		t.Fatalf("previous revision = %d, want 0", previous)
	}
	activeID, runtime, err := backend.service.LoadActive(t.Context())
	if err != nil {
		t.Fatalf("LoadActive() error = %v", err)
	}
	if activeID != revisionID || runtime.Agents[0].Name != "main" {
		t.Fatalf("active revision = %d, runtime = %#v", activeID, runtime)
	}
}

func TestServiceStoresReadableFieldTablesAndEncryptedSecrets(t *testing.T) {
	backend := openTestService(t)
	runtime := validRuntimeConfig(backend.workspace)
	runtime.Providers["openai"].APIKey = "sk-table-secret"
	runtime.Providers["openai"].APIBaseURL = "https://provider.example/v1"
	runtime.Agents[0].Description = "readable agent"
	runtime.MCP[0].Env = map[string]string{"TOKEN": "mcp-table-secret"}
	runtime.Channels.WxCom.Accounts["work"] = WxComAccountConfig{
		Enabled:      true,
		BotID:        "bot-readable",
		Secret:       "wxcom-table-secret",
		DefaultAgent: "main",
	}
	runtime.McpServer = &MCPServerConfig{Name: "buibui", Port: 9090}
	runtime.TwinRunner = &TwinRunnerConfig{
		Enabled:               true,
		BaseURL:               "http://127.0.0.1:8770",
		Secret:                "twin-runner-table-secret",
		ReadyTimeoutSeconds:   11,
		IdleCloseMinutes:      12,
		RequestTimeoutSeconds: 13,
	}
	runtime.UserMappings = []UserMappingConfig{
		{Type: UserMappingTypeMCP, Scope: UserMappingScopeMCPServer, Source: "mcp-ext", Target: "mcp-web"},
		{Type: UserMappingTypeDigitalTwin, Scope: "work", Source: "wx-user", Target: "web-user"},
	}

	revisionID, err := backend.service.Import(t.Context(), runtime, "tables")
	if err != nil {
		t.Fatal(err)
	}
	gdb := backend.storage.GetDB()

	var agent db.ConfigAgent
	agent = db.ConfigAgent{}
	if err := gdb.First(&agent).Error; err != nil {
		t.Fatal(err)
	}
	if agent.Name != "main" || agent.Description != "readable agent" || agent.Model != "" {
		t.Fatalf("agent row = %#v", agent)
	}
	var provider db.ConfigProvider
	if err := gdb.First(&provider).Error; err != nil {
		t.Fatal(err)
	}
	if provider.Name != "openai" || provider.APIBaseURL != "https://provider.example/v1" {
		t.Fatalf("provider row = %#v", provider)
	}
	if !strings.HasPrefix(provider.APIKeyCiphertext, "v1:") ||
		strings.Contains(provider.APIKeyCiphertext, "sk-table-secret") {
		t.Fatalf("provider secret is not encrypted: %q", provider.APIKeyCiphertext)
	}
	var mcp db.ConfigMCP
	if err := gdb.First(&mcp).Error; err != nil {
		t.Fatal(err)
	}
	if mcp.Name != "tools" || mcp.Command != "tools-server" {
		t.Fatalf("mcp row = %#v", mcp)
	}
	var env db.ConfigMCPEnv
	if err := gdb.First(&env).Error; err != nil {
		t.Fatal(err)
	}
	if env.Key != "TOKEN" || !strings.HasPrefix(env.ValueCiphertext, "v1:") ||
		strings.Contains(env.ValueCiphertext, "mcp-table-secret") {
		t.Fatalf("mcp env row = %#v", env)
	}
	var wxcom db.ConfigChannelAccount
	if err := gdb.Where("channel = ?", "wxcom").First(&wxcom).Error; err != nil {
		t.Fatal(err)
	}
	if wxcom.BotID != "bot-readable" ||
		!strings.HasPrefix(wxcom.SecretCiphertext, "v1:") ||
		strings.Contains(wxcom.SecretCiphertext, "wxcom-table-secret") {
		t.Fatalf("wxcom row = %#v", wxcom)
	}
	var channels []db.ConfigChannel
	if err := gdb.Order("channel ASC").Find(&channels).Error; err != nil {
		t.Fatal(err)
	}
	if len(channels) != 1 || channels[0].Channel != "wxcom" {
		t.Fatalf("generic channel rows = %#v", channels)
	}
	for _, tableName := range []string{
		"config_channel_telegram",
		"config_channel_whatsapp",
		"config_channel_feishu",
		"config_channel_cli",
		"config_channel_wxcom",
		"config_wxcom_accounts",
		"config_wxcom_digital_twin",
		"config_wxcom_digital_twin_user_map",
		"config_mcp_server_user_map",
		"config_channel_allowed_ids",
		"config_channel_digital_twin_senders",
		"config_websocket",
		"config_page_router",
		"config_delegation",
		"config_delegation_channels",
		"config_mcp_server",
	} {
		if gdb.Migrator().HasTable(tableName) {
			t.Fatalf("split sub-config table should not be created: %s", tableName)
		}
	}
	var mappings []db.ConfigUserMapping
	if err := gdb.Order("type ASC").Find(&mappings).Error; err != nil {
		t.Fatal(err)
	}
	if len(mappings) != 2 ||
		mappings[0].Type != UserMappingTypeDigitalTwin ||
		mappings[1].Type != UserMappingTypeMCP {
		t.Fatalf("user mapping rows = %#v", mappings)
	}
	var runtimeRow db.ConfigRuntime
	if err := gdb.First(&runtimeRow, 1).Error; err != nil {
		t.Fatal(err)
	}
	if !runtimeRow.WebSocketEnabled ||
		runtimeRow.WebSocketChannel != "ws" ||
		!runtimeRow.DelegationEnabled ||
		runtimeRow.MCPServerName == "" ||
		!runtimeRow.TwinRunnerEnabled ||
		runtimeRow.TwinRunnerBaseURL != "http://127.0.0.1:8770" ||
		!strings.HasPrefix(runtimeRow.TwinRunnerSecretCiphertext, "v1:") ||
		strings.Contains(runtimeRow.TwinRunnerSecretCiphertext, "twin-runner-table-secret") ||
		runtimeRow.TwinRunnerReadyTimeoutSeconds != 11 ||
		runtimeRow.TwinRunnerIdleCloseMinutes != 12 ||
		runtimeRow.TwinRunnerRequestTimeoutSeconds != 13 {
		t.Fatalf("runtime row = %#v", runtimeRow)
	}
	var work db.ConfigWork
	if err := gdb.First(&work, 1).Error; err != nil {
		t.Fatal(err)
	}
	if work.RevisionID != revisionID {
		t.Fatalf("work revision = %d, want %d", work.RevisionID, revisionID)
	}
}

func TestServiceRollbackRestoresFieldTables(t *testing.T) {
	backend := openTestService(t)
	initial := validRuntimeConfig(backend.workspace)
	initialRevision, err := backend.service.Import(t.Context(), initial, "initial")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.service.Activate(t.Context(), initialRevision, "initial"); err != nil {
		t.Fatal(err)
	}

	value := AgentsModule{
		Agent: "main",
		Agents: []*AgentConfig{{
			Name:         "main",
			ProviderName: "openai",
			Model:        "gpt-5-mini",
			Mcp:          []string{"tools"},
		}},
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	candidateRevision, activeRevision, err := backend.service.UpdateModule(
		t.Context(),
		ModuleAgents,
		initialRevision,
		ModuleUpdate{Value: raw, Note: "candidate"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if activeRevision != initialRevision {
		t.Fatalf("active revision changed before activation: %d", activeRevision)
	}
	gdb := backend.storage.GetDB()
	var agent db.ConfigAgent
	if err := gdb.First(&agent).Error; err != nil {
		t.Fatal(err)
	}
	if agent.Model != "gpt-5-mini" {
		t.Fatalf("working table model = %q, want candidate model", agent.Model)
	}

	if _, _, err := backend.service.ActivateIfMatch(
		t.Context(),
		initialRevision,
		initialRevision,
		"rollback",
	); err != nil {
		t.Fatal(err)
	}
	agent = db.ConfigAgent{}
	if err := gdb.First(&agent).Error; err != nil {
		t.Fatal(err)
	}
	if agent.Model != "" {
		t.Fatalf("rollback left candidate model in table: %q", agent.Model)
	}
	var work db.ConfigWork
	if err := gdb.First(&work, 1).Error; err != nil {
		t.Fatal(err)
	}
	if work.RevisionID != initialRevision {
		t.Fatalf("work revision after rollback = %d, want %d", work.RevisionID, initialRevision)
	}
	if candidateRevision == initialRevision {
		t.Fatal("candidate revision did not advance")
	}
}

func TestConfigTablesRoundTripPreservesRuntime(t *testing.T) {
	workspace := t.TempDir()
	key := []byte("0123456789abcdef0123456789abcdef")
	runtime := validRuntimeConfig(workspace)
	runtime.Agent = "main"
	runtime.Providers["openai"].APIKey = "sk-roundtrip"
	runtime.Providers["openai"].APIBaseURL = "https://provider.example/v1"
	runtime.Agents[0].Description = "roundtrip agent"
	runtime.Agents[0].Model = "gpt-5-mini"
	runtime.Agents[0].DockerImage = "agent-image"
	runtime.Agents[0].EnableMemory = true
	runtime.Agents[0].MCPProvider = map[string]*MCPConfig{
		"tools": {
			Name:    "tools",
			Enabled: true,
			Command: "override-command",
			Args:    []string{"--one", "--two"},
			Env:     map[string]string{"OVERRIDE_TOKEN": "override-env"},
			Auth:    "override-auth",
			Headers: map[string]string{"X-Override": "override-header"},
		},
	}
	runtime.TwinRunner = &TwinRunnerConfig{
		Enabled:               true,
		BaseURL:               "http://127.0.0.1:8770",
		Secret:                "twin-runner-roundtrip-secret",
		ReadyTimeoutSeconds:   12,
		IdleCloseMinutes:      13,
		RequestTimeoutSeconds: 14,
	}
	runtime.MCP[0].Auth = "mcp-auth"
	runtime.MCP[0].Args = []string{"--stdio"}
	runtime.MCP[0].Env = map[string]string{"MCP_TOKEN": "mcp-env"}
	runtime.MCP[0].Headers = map[string]string{"X-MCP": "mcp-header"}

	streamCoalesce := false
	deepAction := false
	annotate := false
	runtime.WebSocket.Host = "127.0.0.1"
	runtime.WebSocket.Port = 9001
	runtime.WebSocket.Path = "/config-ws"
	runtime.WebSocket.AllowOrigins = []string{"https://one.example", "https://two.example"}
	runtime.WebSocket.StreamCoalesce = &streamCoalesce
	runtime.WebSocket.StreamCoalesceMs = 75
	runtime.WebSocket.PageRouter = &PageRouterConfig{
		Enabled:    true,
		APIKey:     "router-secret",
		BaseURL:    "https://router.example/v1",
		Model:      "router-model",
		DeepAction: &deepAction,
		Annotate:   &annotate,
		Timeout:    12,
		MaxPages:   20,
		MaxActions: 30,
	}
	runtime.McpServer = &MCPServerConfig{
		Name:         "server",
		Port:         9099,
		Version:      "9.9.9",
		BaseURL:      "https://mcp.example",
		UserMap:      map[string]string{"u1": "mapped"},
		Host:         "https://mcp.example",
		Issuer:       "https://issuer.example",
		Audience:     "audience",
		JWKSURL:      "https://issuer.example/jwks",
		ClientID:     "client",
		ClientSecret: "client-secret",
	}

	privateOnly := false
	runtime.Channels.Telegram = &TelegramChannelConfig{
		Enabled:    true,
		Token:      "telegram-token",
		AllowedIDs: []string{"tg-1"},
		Accounts: map[string]AccountConfig{
			"tg-account": {
				Enabled:      true,
				Name:         "TG",
				AllowedIDs:   []string{"tg-user"},
				Token:        "telegram-account-token",
				DefaultAgent: "main",
			},
		},
	}
	runtime.Channels.WhatsApp = &WhatsAppChannelConfig{
		Enabled:    true,
		BridgeURL:  "https://bridge.example",
		AllowedIDs: []string{"wa-1"},
		Accounts: map[string]AccountConfig{
			"wa-account": {
				Enabled:      true,
				Name:         "WA",
				AllowedIDs:   []string{"wa-user"},
				BridgeURL:    "https://account-bridge.example",
				Token:        "whatsapp-token",
				DefaultAgent: "main",
			},
		},
	}
	runtime.Channels.Feishu = &FeishuChannelConfig{
		Enabled:           true,
		AppID:             "feishu-app",
		AppSecret:         "feishu-secret",
		EncryptKey:        "feishu-encrypt",
		VerificationToken: "feishu-verify",
		WebhookPort:       9100,
		AllowedIDs:        []string{"fs-1"},
		Accounts: map[string]AccountConfig{
			"fs-account": {
				Enabled:           true,
				Name:              "FS",
				AllowedIDs:        []string{"fs-user"},
				AppID:             "feishu-account-app",
				AppSecret:         "feishu-account-secret",
				EncryptKey:        "feishu-account-encrypt",
				VerificationToken: "feishu-account-verify",
				WebhookPort:       9101,
				DefaultAgent:      "main",
			},
		},
	}
	runtime.Channels.CLI = &CLIChannelConfig{
		Enabled:      true,
		AllowedIDs:   []string{"cli-user"},
		DefaultAgent: "main",
	}
	runtime.Channels.WxCom = &WxComChannelConfig{
		Enabled: true,
		Accounts: map[string]WxComAccountConfig{
			"work": {
				Enabled:           true,
				BotID:             "bot-id",
				Secret:            "wxcom-secret",
				WSURL:             "wss://wxcom.example",
				HeartbeatInterval: 10,
				ReconnectInterval: 20,
				MaxReconnect:      3,
				RequestTimeout:    30,
				AllowedIDs:        []string{"wx-user"},
				DefaultAgent:      "main",
				DigitalTwin: &DigitalTwinConfig{
					Enabled:         true,
					Mode:            DigitalTwinModeAction,
					PrivateChatOnly: &privateOnly,
					AllowedSenders:  []string{"sender-1"},
					UserMap:         map[string]string{"sender-1": "mapped-user"},
				},
			},
		},
	}
	runtime.Channels.ThreadBindings = []ThreadBindingConfig{{
		SessionKey:    "wxcom:chat",
		TargetChannel: "wxcom:work",
		TargetAgent:   "main",
		Priority:      5,
	}}

	tables, err := runtimeToTables(runtime, key)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables.UserMappings) != 2 {
		t.Fatalf("user mappings should use one table: %+v", tables.UserMappings)
	}
	got, err := tablesToRuntime(tables, key, workspace)
	if err != nil {
		t.Fatal(err)
	}
	if got.Workspace != workspace ||
		got.Provider != "openai" ||
		got.Agent != "main" ||
		got.Providers["openai"].APIKey != "sk-roundtrip" ||
		got.Providers["openai"].APIBaseURL != "https://provider.example/v1" {
		t.Fatalf("provider roundtrip = %#v", got.ManagerConfig)
	}
	gotAgent := got.Agents[0]
	if gotAgent.Description != "roundtrip agent" ||
		gotAgent.Model != "gpt-5-mini" ||
		gotAgent.DockerImage != "agent-image" ||
		!gotAgent.EnableMemory ||
		gotAgent.MCPProvider["tools"].Auth != "override-auth" ||
		gotAgent.MCPProvider["tools"].Env["OVERRIDE_TOKEN"] != "override-env" ||
		gotAgent.MCPProvider["tools"].Headers["X-Override"] != "override-header" {
		t.Fatalf("agent roundtrip = %#v", gotAgent)
	}
	if got.MCP[0].Auth != "mcp-auth" ||
		got.MCP[0].Env["MCP_TOKEN"] != "mcp-env" ||
		got.MCP[0].Headers["X-MCP"] != "mcp-header" ||
		len(got.MCP[0].Args) != 1 {
		t.Fatalf("mcp roundtrip = %#v", got.MCP[0])
	}
	if got.WebSocket.Host != "127.0.0.1" ||
		got.WebSocket.Port != 9001 ||
		got.WebSocket.Path != "/config-ws" ||
		len(got.WebSocket.AllowOrigins) != 2 ||
		got.WebSocket.PageRouter.APIKey != "router-secret" ||
		got.WebSocket.PageRouter.Model != "router-model" ||
		*got.WebSocket.PageRouter.DeepAction ||
		*got.WebSocket.PageRouter.Annotate {
		t.Fatalf("websocket roundtrip = %#v", got.WebSocket)
	}
	if !got.Delegation.Enabled ||
		got.TwinRunner.Enabled != true ||
		got.TwinRunner.BaseURL != "http://127.0.0.1:8770" ||
		got.TwinRunner.Secret != "twin-runner-roundtrip-secret" ||
		got.TwinRunner.ReadyTimeoutSeconds != 12 ||
		got.TwinRunner.IdleCloseMinutes != 13 ||
		got.TwinRunner.RequestTimeoutSeconds != 14 ||
		got.McpServer.ClientSecret != "client-secret" ||
		got.McpServer.UserMap["u1"] != "mapped" {
		t.Fatalf("runtime roundtrip = %#v %#v %#v", got.TwinRunner, got.Delegation, got.McpServer)
	}
	if len(got.UserMappings) != 2 {
		t.Fatalf("user mappings roundtrip = %+v", got.UserMappings)
	}
	if got.Channels.Telegram.Token != "telegram-token" ||
		got.Channels.Telegram.Accounts["tg-account"].Token != "telegram-account-token" ||
		got.Channels.WhatsApp.BridgeURL != "https://bridge.example" ||
		got.Channels.WhatsApp.Accounts["wa-account"].BridgeURL != "https://account-bridge.example" ||
		got.Channels.Feishu.AppSecret != "feishu-secret" ||
		got.Channels.Feishu.Accounts["fs-account"].AppSecret != "feishu-account-secret" ||
		got.Channels.CLI.DefaultAgent != "main" {
		t.Fatalf("channel roundtrip = %#v", got.Channels)
	}
	wxcom := got.Channels.WxCom.Accounts["work"]
	if wxcom.Secret != "wxcom-secret" ||
		wxcom.DigitalTwin == nil ||
		wxcom.DigitalTwin.Mode != DigitalTwinModeAction ||
		wxcom.DigitalTwin.UserMap["sender-1"] != "mapped-user" ||
		len(wxcom.DigitalTwin.AllowedSenders) != 1 ||
		len(got.Channels.ThreadBindings) != 1 ||
		got.Channels.ThreadBindings[0].Priority != 5 {
		t.Fatalf("wxcom roundtrip = %#v", wxcom)
	}
}

func openTestService(t *testing.T) testServiceBackend {
	t.Helper()
	workspace := t.TempDir()
	storage, err := db.NewSQLiteStorage(filepath.Join(workspace, "config.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	t.Cleanup(data.Close)
	key := []byte("0123456789abcdef0123456789abcdef")
	service, err := NewService(data.Config(), key, workspace)
	if err != nil {
		t.Fatal(err)
	}
	return testServiceBackend{
		service:   service,
		store:     data.Config(),
		storage:   storage,
		workspace: workspace,
		key:       key,
	}
}
