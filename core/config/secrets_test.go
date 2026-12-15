package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestEncryptPayloadRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{0x11}, 32)
	plaintext := []byte(`{"providers":{"openai":{"api_key":"secret"}}}`)
	first, err := EncryptPayload(key, plaintext)
	if err != nil {
		t.Fatalf("EncryptPayload() error = %v", err)
	}
	second, err := EncryptPayload(key, plaintext)
	if err != nil {
		t.Fatalf("EncryptPayload(second) error = %v", err)
	}
	if first == second {
		t.Fatal("each encryption must use a new nonce")
	}
	if !strings.HasPrefix(first, encryptedConfigPrefix) {
		t.Fatalf("payload prefix = %q", first)
	}
	decrypted, err := DecryptPayload(key, first)
	if err != nil {
		t.Fatalf("DecryptPayload() error = %v", err)
	}
	if !bytes.Equal(decrypted, plaintext) {
		t.Fatalf("decrypted payload = %s", decrypted)
	}

	corrupted := first[:len(first)-1] + "A"
	if corrupted == first {
		corrupted = first[:len(first)-1] + "B"
	}
	if _, err := DecryptPayload(key, corrupted); !errors.Is(err, ErrConfigDecrypt) {
		t.Fatalf("DecryptPayload(corrupted) error = %v, want ErrConfigDecrypt", err)
	}
}

func TestRedactRuntimeRemovesAllConfiguredSecrets(t *testing.T) {
	cfg := validRuntimeConfig(t.TempDir())
	secretValues := []string{
		"provider-api-key",
		"mcp-auth",
		"mcp-env-secret",
		"mcp-header-secret",
		"agent-mcp-auth",
		"wxcom-secret",
		"telegram-token",
		"telegram-account-token",
		"whatsapp-bridge-secret",
		"whatsapp-account-token",
		"feishu-app-secret",
		"feishu-encrypt-key",
		"feishu-verification-token",
		"feishu-account-app-secret",
		"page-router-key",
		"mcp-server-client-secret",
		"twin-runner-secret",
	}
	cfg.Providers["openai"].APIKey = secretValues[0]
	cfg.MCP[0].Auth = secretValues[1]
	cfg.MCP[0].Env = map[string]string{"TOKEN": secretValues[2]}
	cfg.MCP[0].Headers = map[string]string{"Authorization": secretValues[3]}
	cfg.Agents[0].MCPProvider = map[string]*MCPConfig{
		"override": {
			Name: "override",
			Auth: secretValues[4],
		},
	}
	wxAccount := cfg.Channels.WxCom.Accounts["work"]
	wxAccount.Secret = secretValues[5]
	cfg.Channels.WxCom.Accounts["work"] = wxAccount
	cfg.Channels.Telegram = &TelegramChannelConfig{
		Enabled: true,
		Token:   secretValues[6],
		Accounts: map[string]AccountConfig{
			"tg": {Enabled: true, Token: secretValues[7]},
		},
	}
	cfg.Channels.WhatsApp = &WhatsAppChannelConfig{
		Enabled:   true,
		BridgeURL: secretValues[8],
		Accounts: map[string]AccountConfig{
			"wa": {Enabled: true, Token: secretValues[9]},
		},
	}
	cfg.Channels.Feishu = &FeishuChannelConfig{
		Enabled:           true,
		AppSecret:         secretValues[10],
		EncryptKey:        secretValues[11],
		VerificationToken: secretValues[12],
		Accounts: map[string]AccountConfig{
			"fs": {Enabled: true, AppSecret: secretValues[13]},
		},
	}
	cfg.WebSocket.PageRouter = &PageRouterConfig{
		Enabled: true,
		APIKey:  secretValues[14],
	}
	cfg.McpServer = &MCPServerConfig{ClientSecret: secretValues[15]}
	cfg.TwinRunner = &TwinRunnerConfig{Secret: secretValues[16]}

	RedactRuntime(cfg)
	encoded, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	output := string(encoded)
	for _, secret := range secretValues {
		if strings.Contains(output, secret) {
			t.Fatalf("redacted output contains secret %q: %s", secret, output)
		}
	}
	if !strings.Contains(output, RedactedSecret) {
		t.Fatalf("redacted output has no placeholder: %s", output)
	}
	if cfg.Providers["openai"].DefaultModel != "gpt-5" {
		t.Fatal("redaction removed non-secret provider fields")
	}
}

func TestSecretPathsSetInheritAndClearExplicitFields(t *testing.T) {
	cfg := validRuntimeConfig(t.TempDir())
	cfg.MCP[0].Auth = "mcp-old-auth"
	cfg.MCP[0].Env = map[string]string{"TOKEN": "mcp-old-token"}
	cfg.MCP[0].Headers = map[string]string{"Authorization": "Bearer old"}
	cfg.Agents[0].MCPProvider = map[string]*MCPConfig{
		"tools": {
			Name: "tools",
			Auth: "agent-mcp-old-auth",
		},
	}
	account := cfg.Channels.WxCom.Accounts["work"]
	account.Secret = "wxcom-old-secret"
	cfg.Channels.WxCom.Accounts["work"] = account
	cfg.WebSocket.PageRouter = &PageRouterConfig{APIKey: "page-router-old-key"}
	cfg.McpServer = &MCPServerConfig{ClientSecret: "mcp-server-old-secret"}
	cfg.TwinRunner = &TwinRunnerConfig{Secret: "twin-runner-old-secret"}

	paths := ConfiguredSecretPaths(cfg)
	for _, expected := range []string{
		"mcp.tools.auth",
		"mcp.tools.env.TOKEN",
		"mcp.tools.http_headers.Authorization",
		"agents.main.mcp_provider.tools.auth",
		"channels.wxcom.accounts.work.secret",
		"websocket.page_router.api_key",
		"twin_runner.secret",
		"mcp_server.clientSecret",
	} {
		if !slices.Contains(paths, expected) {
			t.Fatalf("secret path %q missing from %#v", expected, paths)
		}
	}

	if err := ApplySecretPath(cfg, "providers.openai.api_key", "provider-new"); err != nil {
		t.Fatal(err)
	}
	if err := ApplySecretPath(cfg, "mcp.tools.env.TOKEN", "mcp-new-token"); err != nil {
		t.Fatal(err)
	}
	if err := ApplySecretPath(cfg, "agents.main.mcp_provider.tools.auth", "agent-new-auth"); err != nil {
		t.Fatal(err)
	}
	if err := ApplySecretPath(cfg, "twin_runner.secret", "twin-runner-new-secret"); err != nil {
		t.Fatal(err)
	}
	if cfg.Providers["openai"].APIKey != "provider-new" ||
		cfg.MCP[0].Env["TOKEN"] != "mcp-new-token" ||
		cfg.Agents[0].MCPProvider["tools"].Auth != "agent-new-auth" ||
		cfg.TwinRunner.Secret != "twin-runner-new-secret" {
		t.Fatalf("secret values were not applied: %#v", cfg)
	}
	if err := ClearSecretPath(cfg, "mcp.tools.env.TOKEN"); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.MCP[0].Env["TOKEN"]; ok {
		t.Fatal("cleared MCP env secret is still present")
	}
	if err := ClearSecretPath(cfg, "twin_runner.secret"); err != nil {
		t.Fatal(err)
	}
	if cfg.TwinRunner.Secret != "" {
		t.Fatalf("cleared twin_runner secret = %q", cfg.TwinRunner.Secret)
	}
	if err := ApplySecretPath(cfg, "providers.openai.default_model", "not-secret"); err == nil {
		t.Fatal("non-sensitive path was accepted")
	}
}

func TestSecretPathsEscapeDotsInMapKeys(t *testing.T) {
	cfg := validRuntimeConfig(t.TempDir())
	cfg.MCP[0].Env = map[string]string{"A.B": "secret"}

	paths := ConfiguredSecretPaths(cfg)
	if !slices.Contains(paths, `mcp.tools.env.A\.B`) {
		t.Fatalf("escaped secret path missing from %#v", paths)
	}
	if err := ClearSecretPath(cfg, `mcp.tools.env.A\.B`); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.MCP[0].Env["A.B"]; ok {
		t.Fatal("escaped MCP env key was not cleared")
	}
}

func TestInheritSecretPathDoesNotRecreateDeletedMapKeys(t *testing.T) {
	cfg := validRuntimeConfig(t.TempDir())
	cfg.MCP[0].Env = map[string]string{"KEEP": "old"}
	cfg.MCP[0].Headers = map[string]string{"X-Keep": "old"}

	if err := inheritSecretPath(cfg, "mcp.tools.env.KEEP", "updated"); err != nil {
		t.Fatal(err)
	}
	if err := inheritSecretPath(cfg, "mcp.tools.http_headers.X-Keep", "updated"); err != nil {
		t.Fatal(err)
	}
	if cfg.MCP[0].Env["KEEP"] != "updated" || cfg.MCP[0].Headers["X-Keep"] != "updated" {
		t.Fatalf("existing secrets were not inherited: %#v", cfg.MCP[0])
	}

	_ = inheritSecretPath(cfg, "mcp.tools.env.DELETED", "secret")
	_ = inheritSecretPath(cfg, "mcp.tools.http_headers.X-Deleted", "secret")
	if _, ok := cfg.MCP[0].Env["DELETED"]; ok {
		t.Fatal("deleted env key was recreated by inheritance")
	}
	if _, ok := cfg.MCP[0].Headers["X-Deleted"]; ok {
		t.Fatal("deleted header key was recreated by inheritance")
	}
}
