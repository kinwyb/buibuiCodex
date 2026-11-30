package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	encryptedConfigPrefix = "v1:"
	RedactedSecret        = "[REDACTED]"
)

var ErrConfigDecrypt = errors.New("config payload decrypt failed")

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
