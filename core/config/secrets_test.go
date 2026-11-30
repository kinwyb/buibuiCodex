package config

import (
	"bytes"
	"encoding/json"
	"errors"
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
