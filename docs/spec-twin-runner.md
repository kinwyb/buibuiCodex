# SPEC: 服务器端数字分身 Runner

> Technical specification derived from: `docs/design/twin-runner.md`
> Generated: 2026-12-15 | Target branch: `main` | Commit: `6acd5c5`

## 1. Summary

### 1.1 What This SPEC Covers

本 SPEC 把定稿设计 `docs/design/twin-runner.md` 转成可实现的工程契约：在 `buibuiCodex` 之外新增常驻服务 `cmd/twin-runner`（Go + rod，独立 `go.mod`，支持独立机器部署），用无头 Chromium 为指定用户按需打开 bodaWay 前端工作台，并以现有 Web 执行器协议注册成数字分身。

覆盖范围：

- `twin-runner` 控制面 HTTP API、浏览器与每用户 `BrowserContext` 生命周期、初始化脚本注入、容量与兜底回收。
- `buibuiCodex` 侧 `twin_runner` 配置进入 DB runtime config（含 Secret 加密、模块序列化、校验），`cmd/app` 管理端同步支持编辑。
- `core/ws/server` 的执行器查询 / 等待 / 任务观察者能力，`core/twinrunner` 的 HTTP 客户端、token 提供方、活动上报器与 `runnerExecutor` 包装。
- 错误语义、安全边界、测试与分阶段实施顺序。

不覆盖范围（与设计文档 Non-Goals 一致）：bodaWay 前端改动、token 签发服务、多 runner 集群调度、数字分身权限模型变更、`codex/jsonRpc/schema/`。

### 1.2 PRD Reference

- Source: `docs/design/twin-runner.md`
- 需求拆分：

| ID | Requirement |
| --- | --- |
| FR-1 | 已有在线 Web 执行器时直接复用现有委派链路，不触碰 runner |
| FR-2 | 无在线执行器时，后端按用户取 token 后通知 runner 打开无头 Chromium 页面 |
| FR-3 | 每用户一个独立 `BrowserContext` + `Page`，登录态与 storage 不串 |
| FR-4 | 页面脚本执行前注入 `boda_token`、`buibui.agent.executor-enabled`、`buibui.agent.viewer-id`、`boda_workbench.agent_collapsed`，必要时注入 `window.__BODA_SETTINGS__` |
| FR-5 | 页面自动连回 WS 注册 `executor.ready`，后端等待就绪后调用现有 `ws.Server.Delegate` |
| FR-6 | token 无效 / 页面未就绪 / runner 不可达都在有界时间内失败，自动关闭页面并给出明确提示，下次请求重新取 token |
| FR-7 | runner 根据 `idle_close_minutes` 与 buibuiCodex 经 API 上报的活动状态自动关闭空闲页面；任务运行中与等待人工确认中不关闭 |
| FR-8 | 员工浏览器抢先 ready 或新执行器接管时，关闭对应 runner 页面并继续使用在线执行器 |
| FR-9 | runner 为独立应用 `cmd/twin-runner`，独立 `go.mod`，支持独立机器部署，控制接口内网 HTTP + Bearer secret |
| FR-10 | 后端 `twin_runner` 配置存 DB runtime config（revision / 字段表 / Secret 加密 / 校验），`cmd/app` 运行参数页可编辑 |
| FR-11 | runner 自身配置独立（配置文件 / 环境变量），不写入 `buibui.json` 与 DB |
| FR-12 | bodaWay 前端零改动；token 由外部后台签发，runner 不持久化 token、不打印 token 日志 |
| FR-13 | 容量与兜底：`max_pages` 满返回 429、`max_page_lifetime_minutes` 回收、浏览器崩溃清理；后端重启保留 runner 页面并在恢复任务时复用 |
| FR-14 | 默认可回退：`twin_runner.enabled=false` 时行为与现状完全一致 |

### 1.3 Design Decisions Summary

| Decision | Choice | Rationale |
| --- | --- | --- |
| 运行位置 | 独立进程 `twin-runner`，可同机或独立机器 | Chromium 崩溃不拖垮主服务；网络位置通过 `base_url` 解耦 |
| 技术栈 | Go + `github.com/go-rod/rod`，模块 `github.com/kinwyb/buibuiCodex/cmd/twin-runner` | 与主服务同语言；`Incognito()` 对应每用户 `BrowserContext`；单文件编译 |
| 控制通道 | 内网 HTTP + `Authorization: Bearer <secret>` | 单 runner 部署最简单，无长连接状态 |
| 触发方式 | 按需 `open`，已有在线执行器直接复用 | 避免常驻大量页面 |
| token 来源 | `TokenProvider` 默认实现调用 `edp.GetToken(userID)` | 复用现有 `/login/secretLogin` + token 缓存 + `/login/userInfo` |
| 页面隔离 | 每用户 `browser.Incognito()` 独立 context + 独立 Page | 同源 `localStorage` 共享，必须按用户隔离 |
| 登录态注入 | `page.EvalOnNewDocument` 注入 storage 与可选 `__BODA_SETTINGS__` | 页面脚本前生效，前端零改动 |
| `viewerID` | `twin-<userID>`，超长时 `twin-<sha256 前 16 位>` | 满足 `validUserID`，作为 runner 与员工浏览器区分标识 |
| 空闲关闭 | runner 会话表维护 `busy` / `lastActiveAt`，buibuiCodex 仅通过 `POST /v1/sessions/active` 上报任务开始/结束；`reap` 在无活动任务且空闲到期时调 `close(idle)` | runner 负责全部页面状态，buibuiCodex 只做 API 调用方 |
| 后端配置 | DB runtime config 的 `twin_runner` 段，restart-only | 复用 revision、字段表、Secret 加密和管理端 |
| 管理端 | `cmd/app` 运行参数页新增「数字分身 Runner」分组 | 与 WebSocket / MCP Server 同入口维护 |
| 前端改动 | 无 | 注入键与现有读取路径完全重合 |

---

## 2. Architecture

### 2.1 System Context

```text
               ┌────────────────────────────── buibuiCodex ──────────────────────────────┐
企业微信消息 ──▶ BaseChannel ─▶ delegation.Bus ─▶ runnerExecutor                             │
               │                       │ 有执行器 ─▶ ws.Server.Delegate（现有链路）        │
               │                       │ 无执行器 ─▶ TokenProvider(edp.GetToken)           │
               │                       │            ─▶ twinrunner.Client ──HTTP──┐         │
               │ ws.Server ◀── WS 注册 executor.ready ────────────────────────────────┐   │
               │  ▲  DelegationObserver ─▶ Observer ──HTTP(active)──▶ runner          │   │
               └──┼─────────────────────────────────────┼───────────────────────────┼───┘
                  │ 页面 WS（?token=&viewerID=twin-<uid>）│                           │
        ┌─────────┴────────────────────────────────────┴───────────────────────────┼──────┐
        │ cmd/twin-runner（独立 Go 模块；可独立机器）                                  ▼      │
        │  HTTP API（Bearer secret）◀────────────────────────────── twinrunner.Client      │
        │  sessions map ─▶ 每用户 BrowserContext + Page（rod）                             │
        │  EvalOnNewDocument：boda_token / executor-enabled / viewer-id / __BODA_SETTINGS__│
        └──────────────────────────────┬─────────────────────────────────────────────────┘
                                       ▼
                     bodaWay 前端（无头 Chromium 打开工作台 `/`）
```

### 2.2 Component Design

| 组件 | 位置 | 职责 |
| --- | --- | --- |
| `twin-runner` | `cmd/twin-runner`（独立模块） | 会话表、`BrowserContext`/Page 生命周期、初始化脚本注入、容量与兜底回收、HTTP 控制接口 |
| `core/config` | `core/config/twin_runner.go` 等 | `TwinRunnerConfig` 定义、默认值、校验、DB 字段表映射、Secret 路径、模块序列化 |
| `core/ws/conn` | `core/ws/conn/hub.go` | 执行器变化通知（供 `WaitExecutor` 唤醒） |
| `core/ws/server` | `core/ws/server/*.go` | `HasActiveExecutor` / `WaitExecutor` / `HasActiveDelegatedTask` / `DelegationObserver` / `DelegationEnabled` |
| `core/twinrunner` | `core/twinrunner/*.go` | runner HTTP 客户端（含 `SetActive` / `Sessions`）、`TokenProvider`、`Observer`、`runnerExecutor`、`ViewerID` |
| `cmd/app` | `cmd/app/internal/{api,state,views}` | 管理端读取/编辑 `twin_runner` 配置 |
| `channel` | `channel/delegation.go` | 新错误类型到用户提示文案的映射 |

### 2.3 Module Interactions

关键时序（无在线执行器 → 拉起 runner → 委派）：

```text
BaseChannel.tryDelegate
  │ delegator.Delegate(req{UserID, Mode, Content, Origin})
  ▼
runnerExecutor.Delegate
  │ 1. wsServer.DelegationEnabled() == false → ErrDelegationDisabled
  │ 2. ws.ValidateDelegationRequest(req) 失败 → 原错误
  │ 3. wsServer.HasActiveExecutor(userID)
  │      ├─ true  → wsServer.Delegate(req)（现有链路）
  │      └─ false → single-flight ensure(userID, mode)
  │                   ├─ TokenProvider.Token(reqCtx, userID) → edp.GetToken
  │                   ├─ Client.Open(openCtx, {userID, token, mode})
  │                   ├─ wsServer.WaitExecutor(readyCtx, userID, readyTimeout)
  │                   └─ 返回 ExecutorBinding
  │ 4. binding.TargetID != ViewerID(userID) → Client.Close(userID, "superseded")（best-effort）
  │ 5. binding.TargetID == ViewerID(userID) → runner 会话表已持有页面（buibuiCodex 不保存状态）
  │ 6. wsServer.Delegate(req)
  ▼
ws.Server.Delegate（现有逻辑）──▶ Agent ──▶ ui.request / ui.response（现有 UI RPC）
  │ 发布成功 → observer.TaskStarted(userID)
  ▼
任务终态（finished / terminal error / HITL fallback / CancelLatest）
  │ takeDelegatedTask → observer.TaskEnded(userID)
  ▼
Observer.TaskStarted / TaskEnded → Client.SetActive → runner 维护 busy / lastActiveAt
runner janitor：无活动任务且空闲达到 idle_close_minutes → close(userID, "idle")
```

### 2.4 File Structure

```text
cmd/
├── twin-runner/                    [NEW 独立 Go 模块]
│   ├── go.mod                      module github.com/kinwyb/buibuiCodex/cmd/twin-runner
│   ├── go.sum
│   ├── main.go                     参数、配置加载、HTTP 启动、信号退出
│   ├── config.go                   Config、内嵌默认配置、文件 + 环境变量加载
│   ├── twin-runner.default.json    [NEW] 内嵌默认配置（go:embed）
│   ├── http.go                     路由、Bearer 鉴权、JSON 编解码、错误响应
│   ├── browser.go                  rod launcher 生命周期、健康检查、崩溃重建
│   ├── session.go                  sessions map、open/close/close-all、注入脚本、viewerID
│   └── *_test.go
└── app/
    └── internal/
        ├── api/client.go           [MODIFY] RuntimeValue 增加 twin_runner
        ├── state/runtime_store.go  [MODIFY] 克隆 / 脱敏 / Secret 草稿 / 默认值
        └── views/runtime_view.go   [MODIFY] 「数字分身 Runner」分组
core/
├── config/
│   ├── twin_runner.go              [NEW] TwinRunnerConfig
│   ├── config.go                   [MODIFY] RuntimeConfig.TwinRunner
│   ├── module.go                   [MODIFY] RuntimeModule.TwinRunner
│   ├── tables.go                   [MODIFY] runtimeToTables / tablesToRuntime
│   ├── secrets.go                  [MODIFY] twin_runner.secret
│   ├── validate.go                 [MODIFY] ValidateRuntime 校验
│   └── hot.go                      [MODIFY] canonicalRuntime 补齐默认值
├── db/config_tables.go             [MODIFY] ConfigRuntime 增加 TwinRunner* 列
├── twinrunner/                     [NEW]
│   ├── client.go                   HTTP 客户端、请求/响应类型、错误哨兵
│   ├── token.go                    TokenProvider、EDP 默认实现
│   ├── observer.go                 Observer（任务活动上报，无本地状态）
│   ├── executor.go                 runnerExecutor
│   ├── viewer.go                   ViewerID(userID)
│   └── *_test.go
└── ws/
    ├── conn/hub.go                 [MODIFY] WatchExecutor 通知
    └── server/
        ├── server.go               [MODIFY] Options.DelegationObserver、HasActiveExecutor、WaitExecutor、HasActiveDelegatedTask、DelegationEnabled
        ├── web_executor.go         [MODIFY] ValidateDelegationRequest、TaskStarted 通知
        ├── executor.go             [MODIFY] ExecutorRevoked 通知
        └── delegation_results.go   [MODIFY] takeDelegatedTask / CancelLatest 触发 TaskEnded
channel/delegation.go               [MODIFY] 新错误文案
main.go                             [MODIFY] runner 装配、recovery gate；启动/退出不 close-all
```

---

## 3. Data Model

### 3.1 Schema Changes

`config_runtime` 表新增以下列（GORM `AutoMigrate` 自动加列，无新表）：

| Column | Type | Default / Nullable | 说明 |
| --- | --- | --- | --- |
| `twin_runner_enabled` | bool | not null, 默认 false | 是否启用 runner 拉起 |
| `twin_runner_base_url` | varchar(512) | 空串 | runner 地址，如 `http://127.0.0.1:8770` |
| `twin_runner_secret_ciphertext` | text | 空 | Bearer secret 密文（沿用 `encryptOptionalSecret`） |
| `twin_runner_ready_timeout_seconds` | int | not null, 默认 10 | 等待 `executor.ready` 超时 |
| `twin_runner_request_timeout_seconds` | int | not null, 默认 15 | 调 runner HTTP 接口超时 |

runner 侧不落库；会话表为进程内存：

```text
userID -> { viewerID, browserContext, page, openedAt, state }
```

### 3.2 Entity Definitions

#### 3.2.1 `core/config/twin_runner.go`

```go
// TwinRunnerConfig 服务器端数字分身 runner 配置。
type TwinRunnerConfig struct {
	Enabled               bool   `json:"enabled"`
	BaseURL               string `json:"base_url"`
	Secret                string `json:"secret"`
	ReadyTimeoutSeconds   int    `json:"ready_timeout_seconds"`
	RequestTimeoutSeconds int    `json:"request_timeout_seconds"`
}

func (c *TwinRunnerConfig) SetDefaults() // 10 / 15
func (c *TwinRunnerConfig) IsEnabled() bool
func (c *TwinRunnerConfig) ReadyTimeout() time.Duration
func (c *TwinRunnerConfig) RequestTimeout() time.Duration
```

`core/config/config.go` 的 `RuntimeConfig` 增加：

```go
TwinRunner *TwinRunnerConfig `json:"twin_runner"`
```

`core/config/module.go` 的 `RuntimeModule` 增加字段 `TwinRunner *TwinRunnerConfig`（json tag `twin_runner`），`moduleValue` / `replaceModule` 同步读写。

#### 3.2.2 `core/twinrunner` 契约

```go
var (
	ErrRunnerUnavailable       = errors.New("twin runner unavailable")
	ErrRunnerOpenFailed        = errors.New("twin runner open failed")
	ErrRunnerCapacityExhausted = errors.New("twin runner capacity exhausted")
	ErrRunnerReadyTimeout      = errors.New("twin runner ready timeout")
	ErrTokenUnavailable        = errors.New("twin runner token unavailable")
)

type OpenRequest struct {
	UserID string `json:"userID"`
	Token  string `json:"token"`
	Mode   string `json:"mode"`
}

type CloseRequest struct {
	UserID string `json:"userID"`
	Reason string `json:"reason"`
}

type SessionInfo struct {
	UserID   string    `json:"userID"`
	ViewerID string    `json:"viewerID"`
	State    string    `json:"state"`
	OpenedAt time.Time `json:"openedAt"`
}

type Health struct {
	OK               bool `json:"ok"`
	BrowserConnected bool `json:"browserConnected"`
	Sessions         int  `json:"sessions"`
	MaxPages         int  `json:"maxPages"`
}

func ViewerID(userID string) string // "twin-"+userID；超 64 字符时 "twin-"+sha256(userID) hex[:16]

type Client struct { /* baseURL, secret, http.Client */ }
func NewClient(baseURL, secret string, timeout time.Duration) *Client
func (c *Client) Open(ctx context.Context, req OpenRequest) error
func (c *Client) Close(ctx context.Context, userID, reason string) error
func (c *Client) CloseAll(ctx context.Context, reason string) error
func (c *Client) Health(ctx context.Context) (Health, error)

type TokenProvider interface {
	Token(ctx context.Context, userID string) (string, error)
}
type TokenProviderFunc func(ctx context.Context, userID string) (string, error)
func (f TokenProviderFunc) Token(ctx context.Context, userID string) (string, error)
func EDPTokenProvider() TokenProvider // 内部调用 edp.GetToken(userID)

func (c *Client) SetActive(ctx context.Context, userID string, active bool) error
func (c *Client) Sessions(ctx context.Context) ([]SessionInfo, error)

type ObserverOptions struct {
	Client  *Client
	Timeout time.Duration
	Logger  *slog.Logger
}
func NewObserver(opts ObserverOptions) *Observer
func (o *Observer) TaskStarted(userID string) // POST /v1/sessions/active {active:true}
func (o *Observer) TaskEnded(userID string)   // POST /v1/sessions/active {active:false}
func (o *Observer) ExecutorRevoked(userID, targetID string) // twin target 被接管时 close(revoked)

type ExecutorOptions struct {
	Web            *server.Server
	Client         *Client
	Tokens         TokenProvider
	ReadyTimeout   time.Duration
	RequestTimeout time.Duration
	Logger         *slog.Logger
}
func NewExecutor(opts ExecutorOptions) *Executor // 实现 delegation.Executor 与 types.DelegationRecovery
```

#### 3.2.3 `core/ws/server` 增补

```go
var ErrWaitExecutorTimeout = errors.New("wait executor timeout")

// DelegationObserver 数字分身任务与执行器状态变化回调。
type DelegationObserver interface {
	TaskStarted(userID string)
	TaskEnded(userID string)
	ExecutorRevoked(userID, targetID string)
}

// Options 新增：
DelegationObserver DelegationObserver

func (s *Server) DelegationEnabled() bool
func (s *Server) HasActiveExecutor(userID string) bool
func (s *Server) HasActiveDelegatedTask(userID string) bool
func (s *Server) WaitExecutor(ctx context.Context, userID string, timeout time.Duration) (conn.ExecutorBinding, error)

// ValidateDelegationRequest 委派入参校验（ws.Delegate 与 runnerExecutor 共用）。
func ValidateDelegationRequest(req types.DelegationRequest) error
```

#### 3.2.4 `cmd/twin-runner` 自身配置

```go
type Config struct {
	Listen                 string   `json:"listen"`                    // 默认 "0.0.0.0:8770"
	Secret                 string   `json:"secret"`                    // 必填，可用 TWIN_RUNNER_SECRET 覆盖
	FrontendBaseURL        string   `json:"frontend_base_url"`         // 必填，如 "http://boda-way.internal/"
	APIBaseURL             string   `json:"api_base_url"`              // 可选，注入 __BODA_SETTINGS__.apiBaseUrl
	AgentWSURL             string   `json:"agent_ws_url"`              // 可选，注入 __BODA_SETTINGS__.agentWsUrl
	BrowserPath            string   `json:"browser_path"`              // 可空，rod 自动探测
	MaxPages               int      `json:"max_pages"`                 // 默认 8
	MaxPageLifetimeMinutes int      `json:"max_page_lifetime_minutes"` // 默认 240
	IdleCloseMinutes       int      `json:"idle_close_minutes"`        // 默认 10；<=0 关闭空闲回收
	Viewport               string   `json:"viewport"`                  // 默认 "1440x900"
	Locale                 string   `json:"locale"`                    // 默认 "zh-CN"
	Timezone               string   `json:"timezone"`                  // 默认 "Asia/Shanghai"
	ChromiumFlags          []string `json:"chromium_flags"`            // 默认见 5.1.1
}
```

默认值来自随二进制内嵌的 `twin-runner.default.json`（`go:embed`，其中 `secret` / `frontend_base_url` 留空）；加载顺序为：内嵌默认配置 → `-config` 指定的本地 JSON 文件（默认 `twin-runner.json`，文件不存在时允许仅用环境变量）→ 环境变量覆盖（`TWIN_RUNNER_SECRET`、`TWIN_RUNNER_LISTEN`、`TWIN_RUNNER_FRONTEND_BASE_URL`、`TWIN_RUNNER_API_BASE_URL`、`TWIN_RUNNER_AGENT_WS_URL`）。`Secret` 为空、`FrontendBaseURL` 为空、`MaxPages <= 0` 时启动失败并输出原因。

### 3.3 Relationships

- `RuntimeConfig.TwinRunner` ↔ `config_runtime` 新增列：`core/config/tables.go` 双向映射，Secret 用 `encryptOptionalSecret` / `decryptOptionalSecret`。
- `TwinRunnerConfig.Secret` 属于敏感字段清单：`core/config/secrets.go` 增加 `{"twin_runner", "secret"}` 到 `sensitiveSecretPathPatterns`，并补齐 `RedactRuntime`、`configuredSecretValues`、`applySecretTokens` 的 `twin_runner` 分支。
- 管理端 `cmd/app` 的 `api.RuntimeValue.TwinRunner` 与 `config.TwinRunnerConfig` JSON 字段一一对应。
- runner 配置与后端配置仅通过两项对齐：`twin_runner.base_url` ↔ runner `listen`，`twin_runner.secret` ↔ runner `secret`。

### 3.4 Migration Plan

1. 启动时 `AutoMigrate` 自动为 `config_runtime` 增加 6 列；旧数据零值即 `twin_runner.enabled=false`，行为不变。
2. 旧 revision payload 中没有 `twin_runner` 字段：`tablesToRuntime` 从字段表构造 `TwinRunnerConfig`（零值 + 默认值），`ValidateRuntime` 在未启用时允许空 `base_url`/`secret`。
3. 回滚：关闭 `twin_runner.enabled`（或关闭 `delegation.enabled`）即可回到现有行为；新增列可保留，无需回滚 SQL。
4. 旧版本 `cmd/app` 提交 runtime 模块时因 `decodeModuleValue` 使用 `DisallowUnknownFields` 与新字段不兼容，`cmd/app` 需与后端同批次升级。

---

## 4. API Design

### 4.1 Endpoints

#### 4.1.1 twin-runner 控制接口（内网 HTTP）

所有请求必须带 `Authorization: Bearer <secret>`（常量时间比较）。请求与响应均为 `application/json`。

| Method | Path | 描述 | Auth | Request | Response |
| --- | --- | --- | --- | --- | --- |
| POST | `/v1/sessions/open` | 为用户打开页面（同用户已存在则替换） | Bearer | `OpenRequest` | `200 {"ok":true}` |
| POST | `/v1/sessions/active` | 上报用户是否有进行中的任务（幂等） | Bearer | `ActiveRequest` | `200 {"ok":true}` |
| POST | `/v1/sessions/close` | 关闭用户页面（幂等） | Bearer | `CloseRequest` | `200 {"ok":true}` |
| POST | `/v1/sessions/close-all` | 关闭全部页面 | Bearer | `{"reason":"..."}` | `200 {"ok":true,"closed":N}` |
| GET | `/v1/sessions` | 查询当前会话 | Bearer | — | `200 {"sessions":[...],"count":N,"maxPages":M}` |
| GET | `/v1/health` | 健康检查 | 无（仅内网） | — | `200 {"ok":bool,"browserConnected":bool,"sessions":N,"maxPages":M}` |

`/v1/health` 不要求 Bearer（便于探针），不返回任何会话或 token 信息。

#### 4.1.2 管理端配置接口（复用现有）

不新增路由：现有 `/api/config/modules/runtime` 的 `value` 增加 `twin_runner` 字段；`configuredSecrets` 会出现 `twin_runner.secret`；`secrets` 提交时使用路径 `twin_runner.secret`。

### 4.2 Request/Response Schemas

#### 4.2.1 `POST /v1/sessions/open`

请求：

```json
{
  "userID": "E001",
  "token": "***",
  "mode": "read"
}
```

| 字段 | 类型 | 必填 | 校验 |
| --- | --- | --- | --- |
| `userID` | string | 是 | 同服务端 `validUserID`：`[A-Za-z0-9-]{1,64}` |
| `token` | string | 是 | 非空；不下发到日志 |
| `mode` | string | 否 | `read` / `action`，空按 `read` |

响应：

- `200 {"ok":true}`：context 已创建、初始化脚本已挂载、页面导航已发起（**不代表 `executor.ready`**）。
- `400 {"ok":false,"error":"invalid_request"|"invalid_user_id","message":"..."}`
- `401 {"ok":false,"error":"unauthorized"}`
- `429 {"ok":false,"error":"capacity_exhausted","message":"..."}`
- `500 {"ok":false,"error":"open_failed","message":"..."}`

#### 4.2.2 `POST /v1/sessions/close`

请求：`{"userID":"E001","reason":"idle"}`。

响应恒为 `200 {"ok":true}`（用户不存在或已关闭也返回成功）；`reason` 非法时按 `invalid_request` 返回 400。

`reason` 取值：`idle` / `ready_timeout` / `revoked` / `superseded` / `backend_restart` / `shutdown` / `lifetime`。

#### 4.2.3 `POST /v1/sessions/active`

请求：`{"userID":"E001","active":true}`。`active=true` 时 runner 标记 `busy=true` 并刷新 `lastActiveAt`；`active=false` 时清除 `busy` 并刷新 `lastActiveAt`（从此刻开始计算空闲）。用户页面不存在时幂等返回成功。

#### 4.2.4 `POST /v1/sessions/close-all`

请求：`{"reason":"backend_restart"}`；响应：`200 {"ok":true,"closed":3}`。

#### 4.2.5 `GET /v1/sessions`

```json
{
  "sessions": [
    {"userID": "E001", "viewerID": "twin-E001", "state": "open", "openedAt": "2026-12-15T10:00:00+08:00", "lastActiveAt": "2026-12-15T10:05:00+08:00", "busy": false}
  ],
  "count": 1,
  "maxPages": 8
}
```

#### 4.2.6 `GET /v1/health`

```json
{"ok": true, "browserConnected": true, "sessions": 1, "maxPages": 8}
```

浏览器未连接时 `ok=false`、`browserConnected=false`，HTTP 状态仍为 200。

#### 4.2.7 runtime 模块中的 `twin_runner`

```json
{
  "twin_runner": {
    "enabled": true,
    "base_url": "http://127.0.0.1:8770",
    "secret": "[REDACTED]",
    "ready_timeout_seconds": 10,
    "request_timeout_seconds": 15
  }
}
```

### 4.3 Error Responses

#### 4.3.1 `core/twinrunner` 错误映射

| 场景 | 错误 | 说明 |
| --- | --- | --- |
| 连接失败 / 超时 / 5xx / 响应体非法 | `ErrRunnerUnavailable` | `%w` 包装底层错误 |
| HTTP 429 | `ErrRunnerCapacityExhausted` | 页面达到 `max_pages` |
| HTTP 400 / 401 / 403 / 404 | `ErrRunnerOpenFailed` | 带 `error` 码与 `message` |
| `WaitExecutor` 超时 | `ErrRunnerReadyTimeout` | 页面未在 `ready_timeout_seconds` 内 ready |
| `TokenProvider.Token` 失败或返回空串 | `ErrTokenUnavailable` | `%w` 包装底层错误 |
| `wsServer.Delegate` 返回的已有错误 | 原样透传 | 复用 `ErrDelegationDisabled` 等 |

#### 4.3.2 渠道文案 `channel/delegation.go`

| 错误 | 用户提示 |
| --- | --- |
| `ErrTokenUnavailable` | 数字分身暂时不可用，请稍后再试 |
| `ErrRunnerUnavailable` / `ErrRunnerOpenFailed` / `ErrRunnerCapacityExhausted` / `ErrRunnerReadyTimeout` | 数字分身启动失败，请稍后再试 |
| 其他错误 | 保持现有 `digitalTwinErrorText` 映射 |

### 4.4 Breaking Changes

- bodaWay 前端：无改动，无破坏性变更。
- `buibuiCodex` DB：只新增列，无破坏性迁移。
- `cmd/app`：runtime 模块新增字段，需与后端同批次升级（见 3.4 第 4 条）。
- `cmd/twin-runner`：新模块，无历史版本兼容问题。

---

## 5. Business Logic

### 5.1 Core Algorithms

#### 5.1.1 runner 启动与浏览器生命周期

1. 加载配置，校验 `secret`、`frontend_base_url`、`max_pages`；`secret` 为空直接退出。
2. 默认 Chromium 参数：`--disable-dev-shm-usage`、`--disable-gpu`、`--disable-background-timer-throttling`、`--disable-renderer-backgrounding`、`--disable-backgrounding-occluded-windows`；`--no-sandbox` 仅由部署方在 `chromium_flags` 显式添加（容器非 root 运行时）。
3. 首次 `open` 时懒启动浏览器：`launcher.New().Bin(browserPath).Headless(true).Set(flags...)`，随后 `MustConnect`；启动失败返回 500 `open_failed`，不缓存失败 launcher。
4. 启动后给每个页面设置视口（`viewport`）、语言与时区（启动参数 / CDP Emulation）。
5. 浏览器连接断开或进程退出：清空 `sessions`，`browserConnected=false`；下一次 `open` 重新启动浏览器。
6. 收到 SIGINT / SIGTERM：停止接收新请求，关闭全部 context 与浏览器，退出。

#### 5.1.2 `open` 会话流程

```text
open(userID, token, mode):
  validate userID / token / mode
  同用户 open 在途串行（per-user in-flight）；全局 sessions 锁只在读写 map 时持有
  if sessions[userID] 存在: closeSession(userID, "superseded")   # 先释放旧 context
  if len(sessions) >= maxPages: return 429 capacity_exhausted
  ensureBrowserRunning()                                        # 失败 → 500 open_failed
  viewerID = ViewerID(userID)                                   # 与后端算法一致
  incognito = browser.Incognito()                               # 独立 BrowserContext
  page = incognito.Page(about:blank)
  page.EvalOnNewDocument(initScript(token, viewerID, apiBaseURL, agentWSURL))
  page.Navigate(frontendBaseURL + "/")                          # 有界超时（如 15s），不持全局锁
  lock: sessions[userID] = {viewerID, incognito, page, openedAt: now, state: "open"}
  return 200 {"ok":true}
```

- 导航失败：关闭刚创建的 context，返回 500 `open_failed`，不写入 `sessions`。
- `token` 只用于生成 `initScript` 字符串，不写入 session 结构，不写日志。
- 初始化脚本使用 `json.Marshal` 生成 JS 字面量：

```js
(() => {
  localStorage.setItem('boda_token', "<token>");
  sessionStorage.setItem('buibui.agent.executor-enabled', 'true');
  sessionStorage.setItem('buibui.agent.viewer-id', "<viewerID>");
  localStorage.setItem('boda_workbench.agent_collapsed', '1'); // 收起右侧助手面板
  // api_base_url / agent_ws_url 非空时才设置
  window.__BODA_SETTINGS__ = Object.assign(window.__BODA_SETTINGS__ || {}, {
    apiBaseUrl: "<apiBaseURL>",
    agentWsUrl: "<agentWSURL>"
  });
})();
```

#### 5.1.3 `viewerID` 算法（两端一致）

```text
ViewerID(userID):
  candidate = "twin-" + userID
  if len(candidate) <= 64: return candidate
  return "twin-" + hex(sha256(userID))[:16]
```

测试向量：`ViewerID("E001") == "twin-E001"`；`len(userID) > 59` 时结果长度 21 且只含 `[a-z0-9-]`。runner（独立模块）与 `core/twinrunner` 各自实现但必须通过相同测试向量。

#### 5.1.4 `WaitExecutor`（Hub 通知，不轮询）

```text
Hub 增加 executorListeners map[userID]map[chan struct{}]struct{}
WatchExecutor(userID) (<-chan struct{}, cancelFunc)   # 注册 buffered size 1 的 chan
notifyExecutor(userID)                                # SetExecutor / ClearExecutor / Remove 清理执行器时非阻塞发送

WaitExecutor(ctx, userID, timeout):
  if binding, ok := hub.ActiveExecutor(userID); ok: return binding, nil
  ch, stop := hub.WatchExecutor(userID); defer stop()
  timer = timeout > 0 ? NewTimer(timeout) : nil
  loop:
    select:
      case <-ch: if binding, ok := hub.ActiveExecutor(userID); ok: return binding, nil
      case <-timer.C: return zero, ErrWaitExecutorTimeout
      case <-ctx.Done(): return zero, ctx.Err()
```

#### 5.1.5 `runnerExecutor.Delegate`（single-flight）

```text
Delegate(ctx, req):
  if !web.DelegationEnabled(): return nil, delegation.ErrDelegationDisabled
  if err := server.ValidateDelegationRequest(req); err != nil: return nil, err
  if web.HasActiveExecutor(req.UserID):
      return web.Delegate(ctx, req)
  binding, err := ensure(ctx, req.UserID, req.Mode)     # single-flight
  if err != nil: return nil, err
  if binding.TargetID != ViewerID(req.UserID):
      # 等待期间员工浏览器抢先 ready，使用现有执行器
      go closeWithTimeout(userID, "superseded")
  else:
      idle.Track(req.UserID)
  return web.Delegate(ctx, req)

ensure(ctx, userID, mode):
  single-flight by userID（同用户并发请求共享一次 Ensure 结果，等待方按 ctx 退出）
  token, err := tokens.Token(reqCtx, userID)             # 失败 → ErrTokenUnavailable
  err = client.Open(openCtx, {userID, token, mode})      # 失败 → 映射 4.3.1
  if err != nil: return zero, err
  binding, err := web.WaitExecutor(readyCtx, userID, readyTimeout)
  if err != nil:
      closeWithTimeout(userID, "ready_timeout" or ctx 取消成因)
      return zero, ErrRunnerReadyTimeout（仅超时映射；ctx 取消返回 ctx.Err()）
  return binding, nil
```

- `reqCtx`/`openCtx` 使用 `context.WithTimeout(ctx, requestTimeout)`；`readyCtx` 使用 `context.WithTimeout(ctx, readyTimeout)`。
- `closeWithTimeout` 使用后台 context + `requestTimeout`，失败只记 warn 日志。
- `single-flight` 的等待方若 `ctx.Done()` 先到，直接返回 `ctx.Err()`，不取消正在执行的 Ensure。

#### 5.1.6 runner 端会话状态与空闲回收

所有 runner 会话状态（页面、`openedAt`、`lastActiveAt`、`busy`、容量、浏览器连接）只保存在 runner 的 `sessions` map 中，buibuiCodex 不保存任何副本。

```text
runner session: {userID, viewerID, page, openedAt, lastActiveAt, busy}
Open:         lastActiveAt = now, busy = false
SetActive:    busy = active, lastActiveAt = now（页面不存在时幂等）
Reap(now):    每 30s janitor 扫描：
    lifetime > 0 且 now - openedAt >= lifetime    → delete + close("lifetime")
    idle > 0 且 !busy 且 now - lastActiveAt >= idle → delete + close("idle")

buibuiCodex Observer（无状态）:
    TaskStarted(userID) → go Client.SetActive(userID, true)
    TaskEnded(userID)   → go Client.SetActive(userID, false)
    ExecutorRevoked(userID, targetID) → twin target 被接管时 go Client.Close(userID, "revoked")
```

- 启动与退出都不调用 `CloseAll`；页面生命周期由 runner 自己维护，跨 buibuiCodex 重启保留。
- buibuiCodex 需要 runner 状态时只调 API：`GET /v1/sessions`（恢复前判断页面是否存在）、`POST /v1/sessions/active`（上报活动）、`POST /v1/sessions/close`（被接管清理）。

#### 5.1.7 `DelegationObserver` 触发点

| 回调 | 触发位置 | 约束 |
| --- | --- | --- |
| `TaskStarted(userID)` | `ws.Server.Delegate` 成功 `PublishInput` 后 | 每个任务至多一次；`delegatedTask.started=true` |
| `TaskEnded(userID)` | `takeDelegatedTask`、`CancelLatest` 删除任务时 | 仅当 `started=true` 且任务确实被移除时触发一次；`CancelLatest` 会停止该来源 thread 的全部活动任务，每个被移除的任务各触发一次 |
| `ExecutorRevoked(userID, targetID)` | `handleExecutorReady` 中 `SetExecutor` 替换了其他连接 | 参数为被替换绑定的 `TargetID` |

`dropDelegatedTask`（发布失败）不触发 `TaskStarted` / `TaskEnded`。

#### 5.1.8 后端重启恢复（Delegation 持久化 + runner 会话复用）

职责划分：runner 持有页面运行态（BrowserContext / Page / session 表，不落库）；buibuiCodex 持久化业务态（Codex thread/turn + `SessionTurn.Delegation` JSON）。

```text
后端重启:
  main 建 Manager，recovery gate 关闭
  InitFromConfig 启动 Agent/app-server，recovery 卡在 gate 不扫描
  不再 close-all(backend_restart)；runner 自己维护会话状态与空闲回收
  wsServer.Start → uiBridge.SetTransport → channelManager.StartAll → close(gate)
  turnRecovery 扫出带 Delegation 的旧 turn → buildState 还原 Input.Delegation
  DelegationRecovery.ResumeDelegation:
    Executor.Ensure(reuseRunner=true):
      runner /v1/sessions 命中该用户 → 不调用 open，只等页面 WS 重连并 executor.ready
      等待就绪超时 → close(ready_timeout) 后重新 token + open
      runner 无该用户页面 → token + open + WaitExecutor
    ws.Server.RestoreDelegatedTask 重新登记任务（终态回发跟踪）
  启动 recovery continuation turn（ui_* 工具使用恢复后的 TargetID / Mode / Origin）
  终态事件 → handleDelegationResult → DelegationReplies 发回原渠道
```

- 页面 WS 自动重连并重发 `executor.ready`，`viewerID` 稳定为 `twin-<userID>`，所以无需重新 `open`。
- `open` 是替换语义，恢复路径必须先查 `GET /v1/sessions`，命中就只等待就绪。
- 无 continuation 的终态（原 turn 已完成 / 失败 / 恢复失败 / 重试次数超限）通过 `ReplyDelegation` 直接回发来源渠道，避免外部用户收不到结果。
- 启动与退出都不再调用 `close-all`；页面生命周期完全由 runner（`idle_close_minutes`、`max_page_lifetime_minutes`、页面崩溃清理）维护，`close-all` 仅供运维显式清理。

### 5.2 Validation Rules

| 位置 | 规则 |
| --- | --- |
| `core/config.ValidateRuntime` | `twin_runner.enabled=true` 时：`base_url` 非空且 scheme 为 http/https；`secret` 非空；三个时长均 > 0；未启用时允许全部留空 |
| runner `open` | `userID` 满足 `[A-Za-z0-9-]{1,64}`；`token` 非空；`mode` 为 `read`/`action`/空 |
| runner `close` | `reason` 必须属于 4.2.2 枚举 |
| runner `close-all` | `reason` 必须属于 4.2.2 枚举 |
| `runnerExecutor` | 复用 `ws.ValidateDelegationRequest`：`userID` 非空、`content` 非空、`mode` 合法 |
| `cmd/app` Secret 编辑 | 输入为空表示不修改；清空走 `clear_secrets` 的 `twin_runner.secret` |

### 5.3 State Machine

runner 单用户会话状态（唯一状态源，全部在 runner 内存）：

```text
absent ──open──▶ opening ──导航成功──▶ open(idle) ──任务开始/结束──▶ open(busy/空闲计时)
                     │                  │
                     └─导航失败──▶ absent  └─崩溃/context 丢失──▶ absent
open ──再次 open──▶ 关闭旧 context（superseded）──▶ opening ──▶ open
open ──超过 max_page_lifetime_minutes──▶ absent（reason=lifetime）
open(idle, !busy) ──空闲达到 idle_close_minutes──▶ absent（reason=idle）
open ──人工页面接管 twin 执行器──▶ buibuiCodex 调 close(revoked)──▶ absent
```

### 5.4 Edge Cases

| 场景 | 行为 |
| --- | --- |
| token 无效，页面跳 SSO 登录页 | 页面不会 `executor.ready`；`WaitExecutor` 超时 → `close(ready_timeout)` → 返回 `ErrRunnerReadyTimeout`；下次请求重新取 token |
| 等待期间员工浏览器抢先 ready | `WaitExecutor` 返回员工绑定，`TargetID != ViewerID` → `close(superseded)` → 用现有执行器委派 |
| 同一用户并发两条消息 | single-flight；只 `open` 一次；第二个请求等待同一个 Ensure 结果 |
| runner 已有该用户页面 | `open` 替换语义：关闭旧 context 后用新 token 重开 |
| 页面达到 `max_pages` | 返回 429 → `ErrRunnerCapacityExhausted` → 渠道提示启动失败 |
| 页面中途崩溃 / WS 断开 | Hub 清除执行器；runner 清理会话；后端下次请求重新 `open` |
| 任务进行中 / 等待审批 | buibuiCodex `HasActiveDelegatedTask=true`，Observer 上报 `active=true`，runner `busy=true` 不空闲回收 |
| `open` 后 `WaitExecutor` 超时 | 必调 `close(ready_timeout)`，避免残留页面 |
| 后端重启（runner 存活） | runner 页面与 `busy`/`lastActiveAt` 全部保留；页面 WS 自动重连重发 `executor.ready`；恢复任务通过 `GET /v1/sessions` 复用 runner 会话，不调用 `open`；结果按持久化 `Delegation.Origin` 回发 |
| 后端重启（runner 也重启） | runner session 表为空；恢复时走 token + `open` 新页面，Codex thread/turn 续跑 |
| 恢复时等待页面重连超时 | `close(ready_timeout)` 后重新 `open`；仍失败则标记 `failed` 并回发失败原因 |
| runner 返回 401（secret 不一致） | 归为 `ErrRunnerUnavailable` / `ErrRunnerOpenFailed`，日志记录配置不一致提示（不含 secret） |
| `userID` 过长 / 含非法字符 | runner 返回 400 `invalid_user_id`；后端侧 `validUserID` 本就不会放行 |

---

## 6. Error Handling

### 6.1 Error Taxonomy

| Error Code / 哨兵 | 来源 | HTTP Status | 触发条件 | 用户提示 |
| --- | --- | --- | --- | --- |
| `ErrDelegationDisabled` | 现有 | — | 数字分身总开关关闭 | 数字分身未启用 |
| `ErrIdentityInvalid` | 现有 | — | `userID` 为空 | 未找到你的 Web 账号绑定，请联系管理员 |
| `ErrContentRequired` | 现有 | — | 正文为空 | （现有行为） |
| `ErrExecutorModeUnsupported` | 现有 | — | 模式不合法或执行器不支持 | 当前在线数字分身不支持可操作模式，请刷新 Web 系统后重试 |
| `ErrTokenUnavailable` | 新增 | — | `edp.GetToken` 失败或空串 | 数字分身暂时不可用，请稍后再试 |
| `ErrRunnerUnavailable` | 新增 | — | 网络错误 / 超时 / 5xx / 非法响应 | 数字分身启动失败，请稍后再试 |
| `ErrRunnerOpenFailed` | 新增 | 400/401/403/404 | runner 拒绝或导航失败 | 数字分身启动失败，请稍后再试 |
| `ErrRunnerCapacityExhausted` | 新增 | 429 | 达到 `max_pages` | 数字分身启动失败，请稍后再试 |
| `ErrRunnerReadyTimeout` | 新增 | — | `WaitExecutor` 超时 | 数字分身启动失败，请稍后再试 |
| `ErrWaitExecutorTimeout` | 新增 | — | Hub 等待超时 | 由上层转换为 `ErrRunnerReadyTimeout` |
| `unauthorized` | runner | 401 | Bearer secret 缺失或错误 | —（内部） |
| `invalid_request` / `invalid_user_id` | runner | 400 | 入参非法 | —（内部） |
| `capacity_exhausted` | runner | 429 | 页面数达上限 | —（内部） |
| `open_failed` | runner | 500 | 浏览器启动或导航失败 | —（内部） |

### 6.2 Retry Strategy

- `TokenProvider`、`runner.Open`、`WaitExecutor` 在单次请求内**不重试**：失败即返回，由用户下一条消息触发重新申请 token 和重新打开页面。
- runner `Reap` 的 `close(idle)` 失败只记 warn 日志，会话已从 map 移除；`CloseAll`、`superseded`、`revoked` 同理为 best-effort。
- `edp.GetToken` 内部自带 token 缓存与 `/login/userInfo` 校验；runner 不感知其重试细节。

### 6.3 Failure Modes

| 依赖失败 | 影响 | 降级方式 |
| --- | --- | --- |
| runner 不可达 | 无执行器用户无法拉起 | 返回启动失败；已有在线执行器用户不受影响（先查 `HasActiveExecutor`） |
| token 服务失败 | 无法打开页面 | 返回 `ErrTokenUnavailable`；不调用 runner |
| Chromium 启动失败 | 所有新 `open` 失败 | runner 返回 500；下次 `open` 重新尝试启动 |
| 单个页面崩溃 | 该用户执行器丢失 | runner 移除会话；后端 Hub 移除执行器；下次请求重开 |
| 渠道回复发送失败 | 用户收不到结果 | 现有 `sendDelegatedResult` 逻辑（日志 warn） |
| DB 配置不可用 | 服务已按现有策略处理 | 启动失败/沿用现有 DB 配置加载错误处理 |

---

## 7. Security

### 7.1 Authentication & Authorization

- 后端 → runner：`Authorization: Bearer <secret>`，常量时间比较；secret 来自 DB（加密存储）与 runner 环境变量，两侧必须一致。
- runner 启动时 `secret` 为空直接失败，避免裸奔。
- 跨机部署：安全组 / 防火墙仅允许 `buibuiCodex` 主机访问 runner 端口；共享网络时在 runner 前加 HTTPS 反向代理，后端 `base_url` 使用 `https://`。
- 不暴露 Chromium 远程调试端口；调试仅允许绑定 `127.0.0.1` + SSH 隧道。
- 数字分身权限模型不变：仍由 read/action 档位、渠道白名单、企微审批控制。

### 7.2 Input Validation

- runner 只接受 JSON（`Content-Type: application/json`），拒绝未知字段（`DisallowUnknownFields`），请求体限制 1 MiB。
- `userID` 严格按 `[A-Za-z0-9-]{1,64}` 校验后再拼入 `viewerID` 与脚本；脚本字符串一律经 `json.Marshal` 转义，避免 JS 注入。
- 错误响应不回显 token；`open` 请求日志只记录 `userID`、`mode`、耗时、结果码。

### 7.3 Data Protection

- `twin_runner.secret` 在 DB 中沿用现有 AES-GCM 字段加密；API 快照脱敏为 `[REDACTED]`；支持 `secrets` / `clear_secrets` 路径操作。
- token 只存在于页面内存 / localStorage 与后端内存；runner 不持久化 token，不写日志。
- 每用户独立 `BrowserContext`，不设置持久化 `--user-data-dir`；关闭 context 即释放 storage。
- 日志脱敏：禁止打印 `Authorization`、token、secret。

---

## 8. Performance

### 8.1 Expected Load

- 单 runner 并发页面数由 `max_pages` 控制，默认 8；每页面按 150–250 MB 内存估算，独立机器部署时按此配置内存。
- 触发频率与企微私聊量同量级（低 QPS）；页面在空闲窗口内复用。
- 时延预算：`open` HTTP 请求 ≤ `request_timeout_seconds`（默认 15s）；等待 ready ≤ `ready_timeout_seconds`（默认 10s）；UI RPC 沿用 10s。

### 8.2 Optimization Strategy

- 空闲窗口内复用页面，避免重复启动 Chromium / 登录 / 加载前端。
- `WaitExecutor` 使用 Hub 通知，不轮询；runner janitor 固定 30s 扫描空闲与存活时间，不做每用户独立 timer。
- 浏览器进程常驻，`open` 只创建 incognito context 与 page。

### 8.3 Database Considerations

- 不新增表；只扩展 `config_runtime` 单行 + revision 字段表；查询模式不变。
- 空闲计时与会话状态全部在内存，无写库压力。

---

## 9. Testing Strategy

遵循仓库约定：绝不运行裸 `go test ./...`；排除 `codex/jsonRpc/schema`。

### 9.1 Unit Tests

**`core/twinrunner`**

- `Client`：用 `httptest.Server` 覆盖 open 成功 / 429 / 400 / 401 / 500 / 超时；close 幂等；close-all；health；鉴权头正确。
- `TokenProvider`：fake provider 覆盖成功、返回空串、返回错误 → `ErrTokenUnavailable`；`EDPTokenProvider` 用可替换函数测试包装逻辑。
- `ViewerID`：测试向量（普通、长 userID、非法字符由调用方拦截）。
- runner idle：`SetActive(true)` 时 busy 不关、`SetActive(false)` 重置空闲计时、空闲到点 close(idle)、`ExecutorRevoked` 只关 twin targetID；buibuiCodex `Observer` 只上报活动、不保存状态。
- `runnerExecutor`：有执行器直通不调 runner；无执行器 open + wait + delegate；ready 超时调用 close 并返回 `ErrRunnerReadyTimeout`；token 失败不调 runner；等待期间员工上线时 close(superseded) 并复用现有执行器；并发 single-flight 只 open 一次；`CancelLatest` 透传。

**`core/ws/server`**

- `WaitExecutor`：立即已有执行器、等待后 ready、超时返回 `ErrWaitExecutorTimeout`、ctx 取消。
- `DelegationObserver`：finished / terminal error / HITL fallback / CancelLatest / 发布失败，验证 `TaskStarted` 与 `TaskEnded` 次数与配对。
- `ExecutorRevoked`：新连接接管时以旧 `TargetID` 触发一次。

**`core/config`**

- `TwinRunnerConfig` 默认值；`runtimeToTables` / `tablesToRuntime` 往返（含 Secret 加解密）。
- `secrets`：`twin_runner.secret` 的配置路径、脱敏、`ApplySecretPath` / `ClearSecretPath`。
- `ValidateRuntime`：启用时缺失字段报错，未启用时允许为空。
- 模块读写：`RuntimeModule` 包含 `twin_runner`，未知字段拒绝。

**`cmd/app`**

- `RuntimeValue` 含 `twin_runner` 的 JSON 编解码、脱敏清空 Secret、`runtimeSecretDraftPresent` 检测、克隆。

**`cmd/twin-runner`**（在独立模块内 `go test ./...`）

- HTTP：鉴权失败、请求校验、open/close/close-all/sessions/health 状态码与响应体。
- 会话：重复 open 替换、重复 close 幂等、容量 429、`max_page_lifetime_minutes` 回收、`ViewerID` 与后端测试向量一致。
- 注入脚本：用本地 stub 页面验证 `boda_token`、`executor-enabled`、`viewer-id`、`__BODA_SETTINGS__` 在页面脚本前生效。

### 9.2 Integration Tests

- `core/ws` + `core/twinrunner`：`httptest` 模拟 runner，配合真实 `ws.Server` 与 fake 浏览器连接发送 `executor.ready`，验证端到端 Delegate 路径。
- `cmd/app` 与 `core/config`：runtime 模块快照 → 保存候选 → 激活的既有测试路径补充 `twin_runner` 字段。

### 9.3 Edge Case Tests

- token 无效：runner 不 ready → 超时关闭 → 下次重新 open（用 fake runner 计数验证）。
- 并发两条消息：single-flight 只调用一次 `open`。
- 员工浏览器抢先上线：`superseded` 关闭并委派成功。
- `max_pages` 满：429 → `ErrRunnerCapacityExhausted`。
- runner 不可达 / 返回 401：映射 `ErrRunnerUnavailable`，不影响已有在线执行器用户。

### 9.4 Acceptance Criteria Mapping

| FR | Test | Type | 描述 |
| --- | --- | --- | --- |
| FR-1 | `TestExecutorDelegateUsesActiveExecutorWithoutRunner` | unit | 有执行器直通，不调用 runner |
| FR-2 | `TestExecutorDelegateOpensRunnerWhenNoExecutor` | integration | 无执行器 → token → open → delegate |
| FR-3 | `TestSessionIsolationBetweenUsers` | integration | 两用户 context / storage 隔离 |
| FR-4 | `TestInitScriptInjectedBeforeDocument` | unit/integration | 页面脚本前注入 storage 与 settings |
| FR-5 | `TestWaitExecutorThenDelegate` | integration | `executor.ready` 后完成委派 |
| FR-6 | `TestReadyTimeoutClosesSession`、`TestTokenFailureSkipsRunner` | unit | 超时关闭、token 失败不调 runner、文案正确 |
| FR-7 | `TestReapClosesIdleSessionUnlessBusy`、`TestObserverReportsTaskActivity` | unit | runner 空闲关闭、任务中不关 |
| FR-8 | `TestExecutorRevokedClosesTwinSession`、`TestExecutorSupersededDuringWait` | unit | 接管 / 抢先上线处理 |
| FR-9 | `TestRunnerAuthRequiresBearerSecret`、`TestRunnerConfigRequiresSecret` | unit | 鉴权与启动校验 |
| FR-10 | `TestTwinRunnerConfigRoundTrip`、`TestRuntimeModuleContainsTwinRunner`、`TestAppRuntimeValueSanitizesTwinRunnerSecret` | unit | DB / 模块 / 管理端 |
| FR-11 | `TestRunnerConfigFileAndEnv` | unit | runner 自身配置加载 |
| FR-12 | `TestInitScriptDoesNotLogToken` / 代码审查项 | unit/manual | token 不入日志、前端零改动 |
| FR-13 | `TestRunnerCapacityExhausted`、`TestRunnerLifetimeRecycle`、`TestResumeDelegationReusesRunnerSession` | unit | 容量、兜底回收、重启恢复复用 |
| FR-14 | `TestDelegationDisabledBehaviorUnchanged` | unit | 关闭配置时走原逻辑 |

---

## 10. Implementation Plan

### 10.1 Phases

| Phase | 内容 | 依赖 | 验证命令 |
| --- | --- | --- | --- |
| 1 | `cmd/twin-runner`：独立 `go.mod`、配置加载、HTTP 接口、rod 浏览器池、session 生命周期、初始化脚本、容量与兜底 | — | `cd cmd/twin-runner && go test ./... && go build ./...` |
| 2 | `core/config` + `core/db`：`TwinRunnerConfig`、字段表、Secret 路径、模块序列化、校验、默认值 | — | `go test ./core/config ./core/db` |
| 3 | `cmd/app`：`RuntimeValue.TwinRunner`、store 克隆/脱敏、运行参数页分组与测试 | Phase 2 字段 | `cd cmd/app && go test ./...` |
| 4 | `core/ws/conn` + `core/ws/server`：Hub 通知、`WaitExecutor`、`HasActiveExecutor`、`HasActiveDelegatedTask`、`DelegationEnabled`、`DelegationObserver`、`ValidateDelegationRequest` | — | `go test ./core/ws/...` |
| 5 | `core/twinrunner`：Client（含 SetActive/Sessions）、TokenProvider、ViewerID、Observer、runnerExecutor | Phase 4 | `go test ./core/twinrunner/...` |
| 6 | `main.go` 装配与恢复门闩、页面跨重启保留、`channel/delegation.go` 文案、联调与文档更新 | Phase 1/2/4/5 | `go build $(go list ./... \| grep -v '/jsonRpc/schema')`、`go vet ...`、`go test ./core/twinrunner/... ./core/ws/... ./core/config/... ./channel/...` |

### 10.2 Issue Mapping

本仓库未创建 GitHub Issue，按 Phase 跟踪：

| Phase | SPEC Sections | Priority | Depends On |
| --- | --- | --- | --- |
| 1 | 3.2.4, 4.1.1, 4.2, 5.1.1–5.1.3, 7 | high | — |
| 2 | 3.1, 3.2.1, 3.3, 5.2 | high | — |
| 3 | 4.2.6, 5.2, 9.1(cmd/app) | medium | Phase 2 |
| 4 | 3.2.3, 5.1.4–5.1.7 | high | — |
| 5 | 3.2.2, 5.1.5–5.1.6, 6.1 | high | Phase 4 |
| 6 | 2.4, 6.3, 10.3 | high | 1,2,4,5 |

### 10.3 Incremental Delivery

1. 默认 `twin_runner.enabled=false`：未配置时运行行为与现状完全一致。
2. 部署 runner（同机或独立机器）→ 在 `cmd/app` 填入 `base_url` / `secret` 并启用 → 重启 `buibuiCodex` 使配置生效（restart-only）。
3. 验证单用户链路 → 小范围账号验证 → 全量。
4. 回退：关闭 `twin_runner.enabled` 立即回到“无在线执行器即失败”的现有行为；runner 可下线。
5. 监控：runner `/v1/sessions`、`/v1/health`、`open` 成功率、`ready_timeout` 次数、页面平均存活时长。

---

## 11. Open Questions & Risks

### 11.1 Unresolved Questions

无。设计评审中的技术选型、token 来源、部署形态、默认值与重启恢复策略均已确认（见 `docs/design/twin-runner.md` 的 Confirmed Decisions）。

### 11.2 Technical Risks

| Risk | Impact | Mitigation |
| --- | --- | --- |
| Chromium 内存占用导致 OOM | 页面被系统杀死、runner 受影响 | `max_pages` 上限 + 独立机器按 150–250 MB/页估算内存；`max_page_lifetime_minutes` 兜底 |
| token 无效触发 SSO 跳转，页面卡住 | 任务挂起 | `WaitExecutor` 超时关闭页面并返回失败；下次重新签发 token |
| 前端改动破坏自动 ready 路径（如 storage key 变化） | runner 页面无法注册执行器 | 联调验收用例覆盖；注入键集中在 runner 一处 |
| 独立机器网络分区或延迟 | open / ready 超时 | `request_timeout_seconds` / `ready_timeout_seconds` 可调；健康检查与日志定位 |
| secret 泄露 | 任意用户页面可被打开 | DB 加密存储 + 日志脱敏 + 安全组白名单 / HTTPS；secret 为空拒绝启动 |
| rod / Chromium 版本 API 差异 | 构建或运行时失败 | Phase 1 先通过 `go build` 与本地 stub 页面验证；`chromium_flags` 可配置 |
| 单 runner 单点 | 无执行器用户全部启动失败 | 本版 Non-Goal 明确不做多 runner；部署上先做进程级自动重启 |
| `edp.GetToken` 的 `mcp_server.userMap` 与渠道 `digital_twin.user_map` 叠加映射 | 用户 ID 被映射两次 | 现状既有行为；部署时保持两处映射一致，联调验证 |

### 11.3 Assumptions

- `DefaultAuthenticator` 校验 token 使用的 `edp.GetUserInfo` 与 bodaWay 登录使用同一后台，因此 `edp.GetToken(userID)` 返回的 token 可同时用于页面登录和 WS 鉴权。
- `mcp.NewMcp` 启动时已完成 `edp.NewAPIClient(cfg.BaseURL)`；`mcp.Start` 在渠道启动前初始化 `TokenCache`（`main.go` 现有顺序）。
- bodaWay 工作台路由 `/` 最小化加载即可注册工作台桥并自动发送 `executor.ready`（`MainLayout` + `AgentChatPage` 现有行为）。
- bodaWay 前端读取 `localStorage['boda_token']`、`sessionStorage['buibui.agent.executor-enabled']`、`sessionStorage['buibui.agent.viewer-id']` 与 `window.__BODA_SETTINGS__` 的键名保持现状。
- 独立机器部署时前端与 `buibuiCodex` WS 地址从 runner 机器可达，必要时通过 runner 配置 `api_base_url` / `agent_ws_url` 注入覆盖。
