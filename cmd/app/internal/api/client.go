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
	"sort"
	"strconv"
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
	Fields  []ErrorField
}

// ErrorField 是管理 API 返回的字段级校验错误。
type ErrorField struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("管理 API 返回 HTTP %d", e.Status)
	}
	return fmt.Sprintf("%s (%s, HTTP %d)", e.Message, e.Code, e.Status)
}

// Agent 是 Agent 模块中的单个配置。
type Agent struct {
	Name         string                     `json:"name"`
	Description  string                     `json:"description"`
	Provider     string                     `json:"provider"`
	Model        string                     `json:"model"`
	MCP          []string                   `json:"mcp,omitempty"`
	MCPProvider  map[string]json.RawMessage `json:"mcp_provider,omitempty"`
	DockerImage  string                     `json:"docker_image"`
	EnableMemory bool                       `json:"enable_memory"`
}

// AgentsValue 是 Agent 模块保存和读取的完整值。
type AgentsValue struct {
	Agent  string  `json:"agent"`
	Agents []Agent `json:"agents"`
}

// AgentsSnapshot 是 Agent 模块的脱敏快照与运行状态。
type AgentsSnapshot struct {
	Module            string
	Value             AgentsValue
	ConfiguredSecrets []string
	ActiveRevision    uint64
	RunningRevision   uint64
	PendingRestart    bool
	ETag              string
	Providers         []string
	MCP               []string
}

// ModuleSaveResult 是保存模块后返回的候选版本信息。
type ModuleSaveResult struct {
	Revision        uint64 `json:"revision"`
	ActiveRevision  uint64 `json:"activeRevision"`
	RunningRevision uint64 `json:"runningRevision"`
	PendingRestart  bool   `json:"pendingRestart"`
}

// ActivationResult 是激活候选版本后返回的运行状态。
type ActivationResult struct {
	ActiveRevision  uint64 `json:"activeRevision"`
	RunningRevision uint64 `json:"runningRevision"`
	PendingRestart  bool   `json:"pendingRestart"`
	ApplyMode       string `json:"applyMode"`
}

// Provider 是 Provider 模块中的非敏感配置。
type Provider struct {
	Provider     string `json:"provider"`
	APIBaseURL   string `json:"api_base_url"`
	DefaultModel string `json:"default_model"`
}

// ProvidersValue 是 Provider 模块的完整值。
type ProvidersValue struct {
	Provider  string              `json:"provider"`
	Providers map[string]Provider `json:"providers"`
}

// ProvidersSnapshot 是 Provider 模块的脱敏快照与运行状态。
type ProvidersSnapshot struct {
	Value             ProvidersValue
	ConfiguredSecrets []string
	ActiveRevision    uint64
	RunningRevision   uint64
	PendingRestart    bool
}

// MCPServer 是 MCP 模块中的单个配置。
type MCPServer struct {
	Name    string            `json:"name"`
	Enabled bool              `json:"enabled,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Auth    string            `json:"auth,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"http_headers,omitempty"`
}

// MCPValue 是 MCP 模块的完整值。
type MCPValue struct {
	MCP []MCPServer `json:"mcp"`
}

// MCPSnapshot 是 MCP 模块的脱敏快照与运行状态。
type MCPSnapshot struct {
	Value             MCPValue
	ConfiguredSecrets []string
	ActiveRevision    uint64
	RunningRevision   uint64
	PendingRestart    bool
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

// LoadAgents 读取 Agent 模块和当前 Provider、MCP 选项。
func (c *Client) LoadAgents(ctx context.Context) (AgentsSnapshot, error) {
	var snap AgentsSnapshot
	var module struct {
		Module            string      `json:"module"`
		Value             AgentsValue `json:"value"`
		ConfiguredSecrets []string    `json:"configuredSecrets"`
		ActiveRevision    uint64      `json:"activeRevision"`
		RunningRevision   uint64      `json:"runningRevision"`
		PendingRestart    bool        `json:"pendingRestart"`
		ETag              string      `json:"etag"`
	}
	if err := c.get(ctx, "/admin/v1/config/agents", nil, &module); err != nil {
		return snap, err
	}
	snap.Module = module.Module
	snap.Value = module.Value
	snap.ConfiguredSecrets = module.ConfiguredSecrets
	snap.ActiveRevision = module.ActiveRevision
	snap.RunningRevision = module.RunningRevision
	snap.PendingRestart = module.PendingRestart
	snap.ETag = module.ETag

	var cfg runtimeConfig
	if err := c.get(ctx, "/admin/v1/config", nil, &cfg); err != nil {
		return snap, fmt.Errorf("读取 Agent 选项: %w", err)
	}
	snap.Providers = make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		snap.Providers = append(snap.Providers, name)
	}
	sort.Strings(snap.Providers)
	for _, raw := range cfg.MCP {
		var server struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		}
		if err := json.Unmarshal(raw, &server); err == nil && server.Name != "" && server.Enabled {
			snap.MCP = append(snap.MCP, server.Name)
		}
	}
	sort.Strings(snap.MCP)
	return snap, nil
}

// SaveAgents 基于 active revision 保存 Agent 模块并生成候选版本。
func (c *Client) SaveAgents(
	ctx context.Context,
	value AgentsValue,
	expectedRevision uint64,
	note string,
) (ModuleSaveResult, error) {
	return c.SaveModule(ctx, "agents", value, nil, nil, expectedRevision, note)
}

// LoadProviders 读取 Provider 模块。
func (c *Client) LoadProviders(ctx context.Context) (ProvidersSnapshot, error) {
	var snap ProvidersSnapshot
	var module struct {
		Value             ProvidersValue `json:"value"`
		ConfiguredSecrets []string       `json:"configuredSecrets"`
		ActiveRevision    uint64         `json:"activeRevision"`
		RunningRevision   uint64         `json:"runningRevision"`
		PendingRestart    bool           `json:"pendingRestart"`
	}
	if err := c.get(ctx, "/admin/v1/config/providers", nil, &module); err != nil {
		return snap, err
	}
	snap.Value = module.Value
	snap.ConfiguredSecrets = module.ConfiguredSecrets
	snap.ActiveRevision = module.ActiveRevision
	snap.RunningRevision = module.RunningRevision
	snap.PendingRestart = module.PendingRestart
	return snap, nil
}

// LoadMCP 读取 MCP 模块。
func (c *Client) LoadMCP(ctx context.Context) (MCPSnapshot, error) {
	var snap MCPSnapshot
	var module struct {
		Value             MCPValue `json:"value"`
		ConfiguredSecrets []string `json:"configuredSecrets"`
		ActiveRevision    uint64   `json:"activeRevision"`
		RunningRevision   uint64   `json:"runningRevision"`
		PendingRestart    bool     `json:"pendingRestart"`
	}
	if err := c.get(ctx, "/admin/v1/config/mcp", nil, &module); err != nil {
		return snap, err
	}
	snap.Value = module.Value
	snap.ConfiguredSecrets = module.ConfiguredSecrets
	snap.ActiveRevision = module.ActiveRevision
	snap.RunningRevision = module.RunningRevision
	snap.PendingRestart = module.PendingRestart
	return snap, nil
}

// SaveModule 基于 active revision 保存任意配置模块并生成候选版本。
func (c *Client) SaveModule(
	ctx context.Context,
	module string,
	value any,
	secrets map[string]string,
	clearSecrets []string,
	expectedRevision uint64,
	note string,
) (ModuleSaveResult, error) {
	var result ModuleSaveResult
	payload, err := json.Marshal(struct {
		Value        any               `json:"value"`
		Secrets      map[string]string `json:"secrets,omitempty"`
		ClearSecrets []string          `json:"clear_secrets,omitempty"`
		Note         string            `json:"note,omitempty"`
	}{
		Value:        value,
		Secrets:      secrets,
		ClearSecrets: clearSecrets,
		Note:         note,
	})
	if err != nil {
		return result, fmt.Errorf("编码 %s 配置: %w", module, err)
	}
	if err := c.request(ctx, http.MethodPut, "/admin/v1/config/"+module, nil, payload, expectedRevision, &result); err != nil {
		return result, err
	}
	return result, nil
}

// ActivateRevision 激活指定候选版本。
func (c *Client) ActivateRevision(
	ctx context.Context,
	revision uint64,
	expectedRevision uint64,
	note string,
) (ActivationResult, error) {
	var result ActivationResult
	payload, err := json.Marshal(struct {
		Note string `json:"note,omitempty"`
	}{Note: note})
	if err != nil {
		return result, fmt.Errorf("编码激活请求: %w", err)
	}
	path := fmt.Sprintf("/admin/v1/config/revisions/%d/activate", revision)
	if err := c.request(ctx, http.MethodPost, path, nil, payload, expectedRevision, &result); err != nil {
		return result, err
	}
	return result, nil
}

func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	return c.request(ctx, http.MethodGet, path, query, nil, 0, out)
}

func (c *Client) request(
	ctx context.Context,
	method string,
	path string,
	query url.Values,
	payload []byte,
	ifMatch uint64,
	out any,
) error {
	u := *c.base
	u.Path = joinPath(c.base.Path, path)
	u.RawQuery = query.Encode()

	var body io.Reader
	if payload != nil {
		body = strings.NewReader(string(payload))
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != 0 {
		req.Header.Set("If-Match", fmt.Sprintf("%q", strconv.FormatUint(ifMatch, 10)))
	}
	if err := c.sign(req, payload); err != nil {
		return err
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeAPIError(resp.StatusCode, responseBody)
	}

	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(responseBody, &envelope); err != nil {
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

func (c *Client) sign(req *http.Request, body []byte) error {
	nonce := make([]byte, 12)
	if _, err := io.ReadFull(c.rand, nonce); err != nil {
		return fmt.Errorf("生成 nonce: %w", err)
	}
	nonceText := base64.StdEncoding.EncodeToString(nonce)
	timestamp := c.now().Unix()
	bodySum := sha256.Sum256(body)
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
			Code    string       `json:"code"`
			Message string       `json:"message"`
			Fields  []ErrorField `json:"fields"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.Error.Code != "" {
		return &APIError{
			Status:  status,
			Code:    envelope.Error.Code,
			Message: envelope.Error.Message,
			Fields:  envelope.Error.Fields,
		}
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
