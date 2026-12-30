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
	WorkingRevision   uint64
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
	HotApplied      bool   `json:"hotApplied"`
	ApplyMode       string `json:"applyMode"`
}

// RevisionSummary 是发布历史中的不可变版本摘要，不包含配置 payload。
type RevisionSummary struct {
	Revision  uint64    `json:"revision"`
	CreatedAt time.Time `json:"createdAt"`
	Note      string    `json:"note"`
	CreatedBy string    `json:"createdBy"`
	Active    bool      `json:"active"`
	Running   bool      `json:"running"`
}

// HistorySnapshot 是发布历史与当前运行状态。
type HistorySnapshot struct {
	Revisions       []RevisionSummary
	ActiveRevision  uint64
	RunningRevision uint64
	PendingRestart  bool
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
	WorkingRevision   uint64
	PendingRestart    bool
}

// UserMapping 是一条统一用户映射。
type UserMapping struct {
	Type   string `json:"type"`
	Scope  string `json:"scope,omitempty"`
	Source string `json:"source"`
	Target string `json:"target"`
}

// UserMappingsValue 是用户映射模块的完整值。
type UserMappingsValue struct {
	Mappings []UserMapping `json:"mappings"`
}

// UserMappingsSnapshot 是用户映射模块与可选企微账号范围。
type UserMappingsSnapshot struct {
	Value             UserMappingsValue
	AccountOptions    []string
	ConfiguredSecrets []string
	ActiveRevision    uint64
	RunningRevision   uint64
	WorkingRevision   uint64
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
	WorkingRevision   uint64
	PendingRestart    bool
}

// Task 是定时任务配置。
type Task struct {
	ID             string       `json:"task_id"`
	Name           string       `json:"name"`
	Description    string       `json:"description"`
	Enabled        bool         `json:"enabled"`
	OneTime        bool         `json:"one_time"`
	Cron           string       `json:"cron"`
	SessionID      string       `json:"session_id"`
	Content        string       `json:"content"`
	NextRun        time.Time    `json:"next_run,omitempty"`
	Session        *TaskSession `json:"session,omitempty"`
	SessionMissing bool         `json:"session_missing,omitempty"`
}

// TaskSession 是定时任务可选的归属会话。
type TaskSession struct {
	SessionID  string    `json:"session_id"`
	Channel    string    `json:"channel"`
	AccountID  string    `json:"account_id"`
	ChatID     string    `json:"chat_id"`
	UserID     string    `json:"user_id"`
	CreateTime time.Time `json:"create_time"`
}

// TasksSnapshot 是定时任务列表和可选来源渠道。
type TasksSnapshot struct {
	Tasks    []Task
	Channels []string
}

// DigitalTwin 是渠道账号的数字分身分流配置。
type DigitalTwin struct {
	Enabled         bool              `json:"enabled"`
	Mode            string            `json:"mode,omitempty"`
	PrivateChatOnly *bool             `json:"private_chat_only,omitempty"`
	AllowedSenders  []string          `json:"allowed_senders,omitempty"`
	UserMap         map[string]string `json:"user_map,omitempty"`
	FixedUser       string            `json:"fixed_user,omitempty"`
	OfflineFallback string            `json:"offline_fallback,omitempty"`
}

const (
	DigitalTwinModeRead   = "read"
	DigitalTwinModeAction = "action"

	DigitalTwinOfflineFallbackAgent = "agent"
	DigitalTwinOfflineFallbackFail  = "fail"
)

// WxComAccount 是企业微信账号配置。
type WxComAccount struct {
	Enabled           bool         `json:"enabled"`
	BotID             string       `json:"bot_id"`
	Secret            string       `json:"secret"`
	WSURL             string       `json:"ws_url,omitempty"`
	HeartbeatInterval int          `json:"heartbeat_interval,omitempty"`
	ReconnectInterval int          `json:"reconnect_interval,omitempty"`
	MaxReconnect      int          `json:"max_reconnect,omitempty"`
	RequestTimeout    int          `json:"request_timeout,omitempty"`
	AllowedIDs        []string     `json:"allowed_ids"`
	DefaultAgent      string       `json:"default_agent"`
	DigitalTwin       *DigitalTwin `json:"digital_twin,omitempty"`
}

// WxComChannel 是企业微信通道配置。
type WxComChannel struct {
	Enabled  bool                    `json:"enabled"`
	Accounts map[string]WxComAccount `json:"accounts"`
}

// Account 是飞书、Telegram 和 WhatsApp 共用的账号配置。
type Account struct {
	Enabled           bool     `json:"enabled"`
	Name              string   `json:"name"`
	AllowedIDs        []string `json:"allowed_ids"`
	Token             string   `json:"token"`
	BridgeURL         string   `json:"bridge_url"`
	AppID             string   `json:"app_id"`
	AppSecret         string   `json:"app_secret"`
	EncryptKey        string   `json:"encrypt_key"`
	VerificationToken string   `json:"verification_token"`
	WebhookPort       int      `json:"webhook_port"`
	DefaultAgent      string   `json:"default_agent"`
}

// TelegramChannel 是 Telegram 通道配置。
type TelegramChannel struct {
	Enabled    bool               `json:"enabled"`
	Token      string             `json:"token"`
	AllowedIDs []string           `json:"allowed_ids"`
	Accounts   map[string]Account `json:"accounts"`
}

// WhatsAppChannel 是 WhatsApp 通道配置。
type WhatsAppChannel struct {
	Enabled    bool               `json:"enabled"`
	BridgeURL  string             `json:"bridge_url"`
	AllowedIDs []string           `json:"allowed_ids"`
	Accounts   map[string]Account `json:"accounts"`
}

// FeishuChannel 是飞书通道配置。
type FeishuChannel struct {
	Enabled           bool               `json:"enabled"`
	AppID             string             `json:"app_id"`
	AppSecret         string             `json:"app_secret"`
	EncryptKey        string             `json:"encrypt_key"`
	VerificationToken string             `json:"verification_token"`
	WebhookPort       int                `json:"webhook_port"`
	AllowedIDs        []string           `json:"allowed_ids"`
	Accounts          map[string]Account `json:"accounts"`
}

// CLIChannel 是 CLI 通道配置。
type CLIChannel struct {
	Enabled      bool     `json:"enabled"`
	AllowedIDs   []string `json:"allowed_ids"`
	DefaultAgent string   `json:"default_agent"`
}

// ThreadBinding 是会话绑定配置。
type ThreadBinding struct {
	SessionKey    string `json:"session_key"`
	TargetChannel string `json:"target_channel"`
	TargetAgent   string `json:"target_agent"`
	Priority      int    `json:"priority"`
}

// Channels 是 Channel 模块的完整配置。
type Channels struct {
	Telegram       TelegramChannel `json:"telegram"`
	WhatsApp       WhatsAppChannel `json:"whatsapp"`
	Feishu         FeishuChannel   `json:"feishu"`
	CLI            CLIChannel      `json:"cli"`
	WxCom          WxComChannel    `json:"wxcom"`
	ThreadBindings []ThreadBinding `json:"thread_bindings"`
}

// ChannelsValue 是 Channel 模块保存和读取的完整值。
type ChannelsValue struct {
	Channels Channels `json:"channels"`
}

// ChannelsSnapshot 是 Channel 模块的脱敏快照与运行状态。
type ChannelsSnapshot struct {
	Value             ChannelsValue
	ConfiguredSecrets []string
	ActiveRevision    uint64
	RunningRevision   uint64
	WorkingRevision   uint64
	PendingRestart    bool
	AgentOptions      []string
	ChannelOptions    []string
}

// PageRouter 是 WebSocket 前置界面路由配置。
type PageRouter struct {
	Enabled    bool   `json:"enabled"`
	APIKey     string `json:"api_key"`
	BaseURL    string `json:"base_url"`
	Model      string `json:"model"`
	DeepAction *bool  `json:"deep_action,omitempty"`
	Annotate   *bool  `json:"annotate,omitempty"`
	Timeout    int    `json:"timeout"`
	MaxPages   int    `json:"max_pages"`
	MaxActions int    `json:"max_actions"`
}

// WebSocket 是 WebSocket 服务配置。
type WebSocket struct {
	Enabled                bool        `json:"enabled"`
	Port                   int         `json:"port"`
	Host                   string      `json:"host"`
	Path                   string      `json:"path"`
	ReadTimeout            int         `json:"read_timeout"`
	WriteTimeout           int         `json:"write_timeout"`
	AllowOrigins           []string    `json:"allow_origins"`
	MaxClients             int         `json:"max_clients"`
	SendBuffer             int         `json:"send_buffer"`
	StreamCoalesce         *bool       `json:"stream_coalesce,omitempty"`
	StreamCoalesceMs       int         `json:"stream_coalesce_ms"`
	StreamCoalesceMaxBytes int         `json:"stream_coalesce_max_bytes"`
	HeartbeatInterval      int         `json:"heartbeat_interval"`
	ForwardAllChannels     bool        `json:"forward_all_channels"`
	DefaultAgent           string      `json:"default_agent"`
	Channel                string      `json:"channel"`
	FileDir                string      `json:"file_dir"`
	MaxUploadSize          int64       `json:"max_upload_size"`
	FileTTL                int         `json:"file_ttl"`
	AgentFiles             bool        `json:"agent_files"`
	PageRouter             *PageRouter `json:"page_router"`
}

// Delegation 是数字分身总开关。
type Delegation struct {
	Enabled bool `json:"enabled"`
}

// TwinRunner 是数字分身 runner 配置：本机 local-agent 优先，服务端 twin-runner 兜底。
type TwinRunner struct {
	Enabled               bool   `json:"enabled"`
	BaseURL               string `json:"base_url"`
	Secret                string `json:"secret"`
	ReadyTimeoutSeconds   int    `json:"ready_timeout_seconds"`
	RequestTimeoutSeconds int    `json:"request_timeout_seconds"`
	IdleCloseSeconds      int    `json:"idle_close_seconds"`
}

// MCPServerConfig 是 MCP Server 配置。
type MCPServerConfig struct {
	Name         string            `json:"name"`
	Port         int               `json:"port"`
	Version      string            `json:"version"`
	BaseURL      string            `json:"baseURL"`
	UserMap      map[string]string `json:"userMap"`
	Host         string            `json:"host"`
	Issuer       string            `json:"issuer"`
	Audience     string            `json:"audience"`
	JWKSURL      string            `json:"jwksURL"`
	ClientID     string            `json:"clientID"`
	ClientSecret string            `json:"clientSecret"`
}

// RuntimeValue 是运行参数模块的完整值。
type RuntimeValue struct {
	WebSocket   *WebSocket       `json:"websocket"`
	Delegation  *Delegation      `json:"delegation"`
	TwinRunner  *TwinRunner      `json:"twin_runner"`
	MCPServer   *MCPServerConfig `json:"mcp_server"`
	DockerImage string           `json:"docker_image"`
}

// RuntimeSnapshot 是运行参数模块的脱敏快照与运行状态。
type RuntimeSnapshot struct {
	Value             RuntimeValue
	ConfiguredSecrets []string
	ActiveRevision    uint64
	RunningRevision   uint64
	WorkingRevision   uint64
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
		Revision          uint64      `json:"revision"`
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
	snap.WorkingRevision = module.Revision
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

// LoadRevisions 读取不可变发布历史摘要和当前 active、running 版本。
func (c *Client) LoadRevisions(ctx context.Context) (HistorySnapshot, error) {
	var snapshot HistorySnapshot
	var data struct {
		Revisions       []RevisionSummary `json:"revisions"`
		ActiveRevision  uint64            `json:"activeRevision"`
		RunningRevision uint64            `json:"runningRevision"`
		PendingRestart  bool              `json:"pendingRestart"`
	}
	if err := c.get(ctx, "/admin/v1/config/revisions", nil, &data); err != nil {
		return snapshot, err
	}
	snapshot.Revisions = append([]RevisionSummary(nil), data.Revisions...)
	snapshot.ActiveRevision = data.ActiveRevision
	snapshot.RunningRevision = data.RunningRevision
	snapshot.PendingRestart = data.PendingRestart
	return snapshot, nil
}

// LoadProviders 读取 Provider 模块。
func (c *Client) LoadProviders(ctx context.Context) (ProvidersSnapshot, error) {
	var snap ProvidersSnapshot
	var module struct {
		Value             ProvidersValue `json:"value"`
		ConfiguredSecrets []string       `json:"configuredSecrets"`
		ActiveRevision    uint64         `json:"activeRevision"`
		RunningRevision   uint64         `json:"runningRevision"`
		Revision          uint64         `json:"revision"`
		PendingRestart    bool           `json:"pendingRestart"`
	}
	if err := c.get(ctx, "/admin/v1/config/providers", nil, &module); err != nil {
		return snap, err
	}
	snap.Value = module.Value
	snap.ConfiguredSecrets = module.ConfiguredSecrets
	snap.ActiveRevision = module.ActiveRevision
	snap.RunningRevision = module.RunningRevision
	snap.WorkingRevision = module.Revision
	snap.PendingRestart = module.PendingRestart
	return snap, nil
}

// LoadMappings 读取用户映射模块和企微账号范围。
func (c *Client) LoadMappings(ctx context.Context) (UserMappingsSnapshot, error) {
	var snap UserMappingsSnapshot
	var module struct {
		Value             UserMappingsValue `json:"value"`
		ConfiguredSecrets []string          `json:"configuredSecrets"`
		ActiveRevision    uint64            `json:"activeRevision"`
		RunningRevision   uint64            `json:"runningRevision"`
		Revision          uint64            `json:"revision"`
		PendingRestart    bool              `json:"pendingRestart"`
	}
	if err := c.get(ctx, "/admin/v1/config/mappings", nil, &module); err != nil {
		return snap, err
	}
	snap.Value = module.Value
	snap.ConfiguredSecrets = module.ConfiguredSecrets
	snap.ActiveRevision = module.ActiveRevision
	snap.RunningRevision = module.RunningRevision
	snap.WorkingRevision = module.Revision
	snap.PendingRestart = module.PendingRestart

	var cfg runtimeConfig
	if err := c.get(ctx, "/admin/v1/config", nil, &cfg); err != nil {
		return snap, fmt.Errorf("读取用户映射账号选项: %w", err)
	}
	for id := range cfg.Channels.WxCom.Accounts {
		snap.AccountOptions = append(snap.AccountOptions, id)
	}
	sort.Strings(snap.AccountOptions)
	return snap, nil
}

// SaveMappings 基于工作版本保存用户映射模块并生成候选版本。
func (c *Client) SaveMappings(
	ctx context.Context,
	value UserMappingsValue,
	expectedRevision uint64,
	note string,
) (ModuleSaveResult, error) {
	return c.SaveModule(ctx, "mappings", value, nil, nil, expectedRevision, note)
}

// LoadMCP 读取 MCP 模块。
func (c *Client) LoadMCP(ctx context.Context) (MCPSnapshot, error) {
	var snap MCPSnapshot
	var module struct {
		Value             MCPValue `json:"value"`
		ConfiguredSecrets []string `json:"configuredSecrets"`
		ActiveRevision    uint64   `json:"activeRevision"`
		RunningRevision   uint64   `json:"runningRevision"`
		Revision          uint64   `json:"revision"`
		PendingRestart    bool     `json:"pendingRestart"`
	}
	if err := c.get(ctx, "/admin/v1/config/mcp", nil, &module); err != nil {
		return snap, err
	}
	snap.Value = module.Value
	snap.ConfiguredSecrets = module.ConfiguredSecrets
	snap.ActiveRevision = module.ActiveRevision
	snap.RunningRevision = module.RunningRevision
	snap.WorkingRevision = module.Revision
	snap.PendingRestart = module.PendingRestart
	return snap, nil
}

// LoadChannels 读取 Channel 模块和当前 Agent、Channel 选项。
func (c *Client) LoadChannels(ctx context.Context) (ChannelsSnapshot, error) {
	var snap ChannelsSnapshot
	var module struct {
		Value             ChannelsValue `json:"value"`
		ConfiguredSecrets []string      `json:"configuredSecrets"`
		ActiveRevision    uint64        `json:"activeRevision"`
		RunningRevision   uint64        `json:"runningRevision"`
		Revision          uint64        `json:"revision"`
		PendingRestart    bool          `json:"pendingRestart"`
	}
	if err := c.get(ctx, "/admin/v1/config/channels", nil, &module); err != nil {
		return snap, err
	}
	snap.Value = module.Value
	snap.ConfiguredSecrets = module.ConfiguredSecrets
	snap.ActiveRevision = module.ActiveRevision
	snap.RunningRevision = module.RunningRevision
	snap.WorkingRevision = module.Revision
	snap.PendingRestart = module.PendingRestart

	var cfg runtimeConfig
	if err := c.get(ctx, "/admin/v1/config", nil, &cfg); err != nil {
		return snap, fmt.Errorf("读取 Channel 选项: %w", err)
	}
	snap.AgentOptions = cfg.agentNames()
	snap.ChannelOptions = cfg.channelOptions()
	return snap, nil
}

// LoadRuntime 读取运行参数模块。
func (c *Client) LoadRuntime(ctx context.Context) (RuntimeSnapshot, error) {
	var snap RuntimeSnapshot
	var module struct {
		Value             RuntimeValue `json:"value"`
		ConfiguredSecrets []string     `json:"configuredSecrets"`
		ActiveRevision    uint64       `json:"activeRevision"`
		RunningRevision   uint64       `json:"runningRevision"`
		Revision          uint64       `json:"revision"`
		PendingRestart    bool         `json:"pendingRestart"`
	}
	if err := c.get(ctx, "/admin/v1/config/runtime", nil, &module); err != nil {
		return snap, err
	}
	snap.Value = module.Value
	snap.ConfiguredSecrets = module.ConfiguredSecrets
	snap.ActiveRevision = module.ActiveRevision
	snap.RunningRevision = module.RunningRevision
	snap.WorkingRevision = module.Revision
	snap.PendingRestart = module.PendingRestart
	return snap, nil
}

// LoadTasks 读取全部定时任务。
func (c *Client) LoadTasks(ctx context.Context) (TasksSnapshot, error) {
	var snapshot TasksSnapshot
	var data struct {
		Tasks    []Task   `json:"tasks"`
		Channels []string `json:"channels"`
	}
	if err := c.get(ctx, "/admin/v1/tasks", nil, &data); err != nil {
		return snapshot, err
	}
	snapshot.Tasks = append([]Task(nil), data.Tasks...)
	snapshot.Channels = append([]string(nil), data.Channels...)
	return snapshot, nil
}

// LoadTaskSessions 按来源和用户筛选定时任务的候选会话。
func (c *Client) LoadTaskSessions(ctx context.Context, channel, userID string, limit int) ([]TaskSession, error) {
	query := url.Values{}
	if channel != "" {
		query.Set("channel", channel)
	}
	if userID != "" {
		query.Set("user_id", userID)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	var data struct {
		Sessions []TaskSession `json:"sessions"`
	}
	if err := c.get(ctx, "/admin/v1/tasks/sessions", query, &data); err != nil {
		return nil, err
	}
	return append([]TaskSession(nil), data.Sessions...), nil
}

// SaveTask 创建或更新定时任务，修改立即生效。
func (c *Client) SaveTask(ctx context.Context, taskID string, task Task) (Task, error) {
	var saved Task
	payload, err := json.Marshal(struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Enabled     bool   `json:"enabled"`
		OneTime     bool   `json:"one_time"`
		Cron        string `json:"cron"`
		SessionID   string `json:"session_id"`
		Content     string `json:"content"`
	}{
		Name:        task.Name,
		Description: task.Description,
		Enabled:     task.Enabled,
		OneTime:     task.OneTime,
		Cron:        task.Cron,
		SessionID:   task.SessionID,
		Content:     task.Content,
	})
	if err != nil {
		return saved, fmt.Errorf("编码定时任务: %w", err)
	}
	method := http.MethodPost
	path := "/admin/v1/tasks"
	if taskID != "" {
		method = http.MethodPut
		path += "/" + url.PathEscape(taskID)
	}
	if err := c.request(ctx, method, path, nil, payload, 0, &saved); err != nil {
		return saved, err
	}
	return saved, nil
}

// DeleteTask 删除定时任务。
func (c *Client) DeleteTask(ctx context.Context, taskID string) error {
	var result struct {
		Deleted bool `json:"deleted"`
	}
	path := "/admin/v1/tasks/" + url.PathEscape(taskID)
	return c.request(ctx, http.MethodDelete, path, nil, nil, 0, &result)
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
	Channels  Channels                   `json:"channels"`
	WebSocket WebSocket                  `json:"websocket"`
}

func (cfg runtimeConfig) agentNames() []string {
	names := make([]string, 0, len(cfg.Agents))
	for _, raw := range cfg.Agents {
		var agent struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &agent); err == nil && agent.Name != "" {
			names = append(names, agent.Name)
		}
	}
	sort.Strings(names)
	return names
}

func (cfg runtimeConfig) channelOptions() []string {
	seen := make(map[string]struct{})
	add := func(name string) {
		if name != "" {
			seen[name] = struct{}{}
		}
	}
	if cfg.WebSocket.Enabled {
		name := cfg.WebSocket.Channel
		if name == "" {
			name = "ws"
		}
		add(name)
	}
	if cfg.Channels.Telegram.Enabled {
		add("telegram")
		for id, account := range cfg.Channels.Telegram.Accounts {
			if account.Enabled {
				add("telegram:" + id)
			}
		}
	}
	if cfg.Channels.WhatsApp.Enabled {
		add("whatsapp")
		for id, account := range cfg.Channels.WhatsApp.Accounts {
			if account.Enabled {
				add("whatsapp:" + id)
			}
		}
	}
	if cfg.Channels.Feishu.Enabled {
		add("feishu")
		for id, account := range cfg.Channels.Feishu.Accounts {
			if account.Enabled {
				add("feishu:" + id)
			}
		}
	}
	if cfg.Channels.CLI.Enabled {
		add("cli")
	}
	if cfg.Channels.WxCom.Enabled {
		add("wxcom")
		for id, account := range cfg.Channels.WxCom.Accounts {
			if account.Enabled {
				add("wxcom:" + id)
			}
		}
	}
	options := make([]string, 0, len(seen))
	for name := range seen {
		options = append(options, name)
	}
	sort.Strings(options)
	return options
}

func (c Channels) enabledCount() int {
	count := 0
	for _, enabled := range []bool{
		c.Telegram.Enabled,
		c.WhatsApp.Enabled,
		c.Feishu.Enabled,
		c.CLI.Enabled,
		c.WxCom.Enabled,
	} {
		if enabled {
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
