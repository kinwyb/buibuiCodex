package api

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	headerTimestamp = "X-Buibui-Timestamp"
	headerNonce     = "X-Buibui-Nonce"
	headerProof     = "X-Buibui-Proof"
	authVersion     = 1
)

// Overview 是概览页需要的配置数量与运行版本状态。
type Overview struct {
	RuntimeLoaded       bool
	ConfigLoaded        bool
	ActiveRevision      uint64
	RunningRevision     uint64
	PendingRestart      bool
	AgentCount          int
	ProviderCount       int
	MCPCount            int
	EnabledChannelCount int
}

// APIError 是管理 REST 返回的结构化错误。
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("管理 API 返回 HTTP %d", e.Status)
	}
	return fmt.Sprintf("%s (%s, HTTP %d)", e.Message, e.Code, e.Status)
}

// Client 使用派生认证密钥为每个管理 REST 请求生成 AES-GCM 认证信封。
type Client struct {
	base *url.URL
	key  []byte
	http *http.Client
	now  func() time.Time
	rand io.Reader
}

func New(baseURL string, key []byte) (*Client, error) {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return nil, errors.New("base_url 不能为空")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("base_url 无效: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("base_url 必须使用 http 或 https")
	}
	if u.Host == "" {
		return nil, errors.New("base_url 缺少主机名")
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("admin_auth_key 解码后为 %d 字节，需要 32 字节", len(key))
	}
	return &Client{
		base: u,
		key:  append([]byte(nil), key...),
		http: &http.Client{Timeout: 15 * time.Second},
		now:  time.Now,
		rand: rand.Reader,
	}, nil
}

// LoadOverview 读取运行状态和 active revision 的脱敏配置。
// 任一请求失败时返回已成功读取的部分数据，并用 errors.Join 合并错误。
func (c *Client) LoadOverview(ctx context.Context) (Overview, error) {
	var ov Overview
	var errs []error

	var runtime runtimeStatus
	if err := c.get(ctx, "/admin/v1/runtime/config", nil, &runtime); err != nil {
		errs = append(errs, fmt.Errorf("读取运行状态: %w", err))
	} else {
		ov.RuntimeLoaded = true
		ov.ActiveRevision = runtime.ActiveRevision
		ov.RunningRevision = runtime.RunningRevision
		ov.PendingRestart = runtime.PendingRestart
	}

	var cfg runtimeConfig
	if err := c.get(ctx, "/admin/v1/config", nil, &cfg); err != nil {
		errs = append(errs, fmt.Errorf("读取配置: %w", err))
	} else {
		ov.ConfigLoaded = true
		ov.AgentCount = len(cfg.Agents)
		ov.ProviderCount = len(cfg.Providers)
		ov.MCPCount = len(cfg.MCP)
		ov.EnabledChannelCount = cfg.Channels.enabledCount()
	}

	return ov, errors.Join(errs...)
}

func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	u := *c.base
	u.Path = joinPath(c.base.Path, path)
	u.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	if err := c.sign(req); err != nil {
		return err
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeAPIError(resp.StatusCode, body)
	}

	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("解析响应: %w", err)
	}
	if len(envelope.Data) == 0 {
		return errors.New("响应缺少 data")
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("解析 data: %w", err)
	}
	return nil
}

func (c *Client) sign(req *http.Request) error {
	nonce := make([]byte, 12)
	if _, err := io.ReadFull(c.rand, nonce); err != nil {
		return fmt.Errorf("生成 nonce: %w", err)
	}
	nonceText := base64.StdEncoding.EncodeToString(nonce)
	timestamp := c.now().Unix()
	bodySum := sha256.Sum256(nil)
	claim := authClaim{
		Version:    authVersion,
		Timestamp:  timestamp,
		Nonce:      nonceText,
		Method:     req.Method,
		Path:       req.URL.Path,
		Query:      req.URL.RawQuery,
		BodySHA256: hex.EncodeToString(bodySum[:]),
	}
	plaintext, err := json.Marshal(claim)
	if err != nil {
		return fmt.Errorf("编码认证声明: %w", err)
	}
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	proof := gcm.Seal(nil, nonce, plaintext, nil)
	req.Header.Set(headerTimestamp, fmt.Sprint(timestamp))
	req.Header.Set(headerNonce, nonceText)
	req.Header.Set(headerProof, base64.StdEncoding.EncodeToString(proof))
	return nil
}

type authClaim struct {
	Version    int    `json:"v"`
	Timestamp  int64  `json:"timestamp"`
	Nonce      string `json:"nonce"`
	Method     string `json:"method"`
	Path       string `json:"path"`
	Query      string `json:"query"`
	BodySHA256 string `json:"bodySha256"`
}

type runtimeStatus struct {
	ActiveRevision  uint64 `json:"activeRevision"`
	RunningRevision uint64 `json:"runningRevision"`
	PendingRestart  bool   `json:"pendingRestart"`
}

type runtimeConfig struct {
	Agents    []json.RawMessage          `json:"agents"`
	Providers map[string]json.RawMessage `json:"providers"`
	MCP       []json.RawMessage          `json:"mcp"`
	Channels  channelsConfig             `json:"channels"`
}

type channelsConfig struct {
	Telegram *enabledChannel `json:"telegram"`
	WhatsApp *enabledChannel `json:"whatsapp"`
	Feishu   *enabledChannel `json:"feishu"`
	CLI      *enabledChannel `json:"cli"`
	WxCom    *enabledChannel `json:"wxcom"`
}

type enabledChannel struct {
	Enabled bool `json:"enabled"`
}

func (c channelsConfig) enabledCount() int {
	count := 0
	for _, channel := range []*enabledChannel{c.Telegram, c.WhatsApp, c.Feishu, c.CLI, c.WxCom} {
		if channel != nil && channel.Enabled {
			count++
		}
	}
	return count
}

func decodeAPIError(status int, body []byte) error {
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.Error.Code != "" {
		return &APIError{Status: status, Code: envelope.Error.Code, Message: envelope.Error.Message}
	}
	return &APIError{Status: status}
}

func joinPath(base, path string) string {
	switch {
	case base == "" || base == "/":
		return path
	case strings.HasSuffix(base, "/") && strings.HasPrefix(path, "/"):
		return strings.TrimSuffix(base, "/") + path
	case !strings.HasSuffix(base, "/") && !strings.HasPrefix(path, "/"):
		return base + "/" + path
	default:
		return base + path
	}
}
