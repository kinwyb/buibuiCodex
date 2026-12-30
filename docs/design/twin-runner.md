# 服务器端数字分身 Runner 方案

Author(s): Codex, project maintainers
Last updated: 2026-12-15
Discussion at: 服务器端无头浏览器数字分身 Runner 评审
Status: Final (已定稿)

> 2026-12-30 更新：twin-runner 在 local-agent 方案（`docs/design/local-agent.md`）中一度被移除，
> 现恢复为 local-agent 之后的服务端兜底执行器。优先级为：在线 Web 执行器 → 本机 runner（local-agent）→
> 服务端 twin-runner → `ErrTwinOffline`。本方案的控制协议、token 注入与配置字段保持不变。

## Abstract / 摘要

在 `buibuiCodex` 之外新增一个常驻的 `twin-runner` 服务，用无头 Chromium 为指定用户按需打开 bodaWay 前端工作台，并让它以现有 Web 执行器协议注册成数字分身。

服务端收到分身请求时先查是否已有在线执行器：有就直接复用；没有就向 runner 发一条 `open` 命令（附带外部后台签发的 token），runner 用该 token 设置页面登录态并打开工作台，页面自动连接 WS、发送 `executor.ready`，服务端等待就绪后走现有委派链路。一轮任务结束后超过配置的空闲时间没有新消息，服务端通知 runner 关闭对应页面。

前端不需要改动；token 签发接口由外部后台负责，不在本方案范围。

## Background / 背景与动机

现有数字分身是“页面执行器”模型：

- `ws.Server.Delegate` 要求 `conn.Hub` 里存在该用户的 `ActiveExecutor`，否则返回 `ErrTargetUnavailable`（`core/ws/server/web_executor.go:31`）。
- 执行器由真实浏览器标签页发送 `executor.ready` 注册，登记 `targetID/viewerID/sessionID/mode`（`core/ws/server/executor.go`）。
- Agent 的 `ui_observe` / `ui_navigate` / `ui_act` 通过 `ui.request` / `ui.response` 反向 RPC 操作该页面（`core/ws/server/ui.go`）。
- bodaWay 前端的登录 token 存在 `localStorage.boda_token`，Agent WS 直接复用这个 token；页面是否自动成为执行器由 `sessionStorage` 的 `buibui.agent.executor-enabled` 决定（`use-agent-chat.ts:53`、`use-agent-chat.ts:675`）。
- 页面桥不依赖可见性判断，headless Chromium 与普通浏览器走同一套 React 组件和 `bridged.ts`。

问题在于：员工电脑上的浏览器/桌面 app 不可能常驻在线，“没有在线执行器就失败”的体验无法接受。需要一个部署在服务器上、能同时管理多个用户页面、按需打开、空闲回收的执行器宿主。

## Goals / 目标

- 有在线执行器时直接复用，不改变现有行为。
- 没有在线执行器时，由后端自动拉起对应用户的页面，任务完成后自动回收。
- 多用户隔离，每个用户独立 `BrowserContext`，互不串 token 和页面状态。
- 页面空闲 X 分钟后关闭，避免长期占用内存和浏览器资源。
- 失败有界：token 无效、页面未就绪、runner 不可达都在固定时间内失败并返回明确提示。
- 前端零改动；现有 UI RPC 协议、审批和回复链路全部复用。
- 保持单实例部署前提；为后续多 runner 扩展留接口。

## Non-Goals / 非目标

- 不部署到员工电脑，不使用 MyGo 桌面 app。
- 不改 bodaWay 前端代码；不要求页面样式与员工端一致。
- 不实现 token 签发服务；只定义 token 提供方接口。
- 不改变数字分身权限模型（read/action 档位、企微审批、结果回传）。
- 第一版不做多 runner 集群调度和跨实例路由。
- 不修改 `codex/jsonRpc/schema/`。

## Design Decisions Summary

| Decision | Choice | Rationale |
| --- | --- | --- |
| 运行位置 | 服务器侧独立 `twin-runner` 进程 | 与 Agent 服务隔离，Chromium 崩溃不拖垮主服务 |
| 技术栈 | Go + `rod`，独立模块 `cmd/twin-runner`（目录内单独 `go.mod`） | 与主服务同语言工具链；`Incognito()` 直接对应每用户 `BrowserContext`；单文件交叉编译 |
| 浏览器 | 无头 Chromium，每用户一个 `BrowserContext` + `Page` | 同源 localStorage 共享，必须按用户隔离 |
| 控制通道 | v1 后端通过 HTTP 调 runner（内网 + Bearer secret） | 单 runner 部署最简单；不引入长连接重连逻辑 |
| 触发方式 | 按需 `open`，复用已有在线执行器 | 避免常驻大量页面 |
| token 来源 | 后端 `TokenProvider` 默认复用 `mcp/edp` 的 `edp.GetToken(userID)`，随 `open` 下发 | 与前端解耦；runner 不持久化 token；复用现有 secretLogin / 缓存 |
| 页面登录态 | `rod` 的 `EvalOnNewDocument` 写 `localStorage` / `sessionStorage` | 前端无需改动 |
| `viewerID` | `twin-<userID>` 稳定值 | 重开 Page 复用同一 twin 会话；便于区分 runner 与员工浏览器 |
| 空闲关闭 | 后端持有空闲计时，到点发 `close`；runner 另有最大存活兜底 | 任务终态只在后端可见 |
| 后端配置存储 | 放入 DB runtime config 的 `twin_runner` 段（非 `buibui.json`） | 复用现有 revision / 字段表 / 密钥加密 / 管理端编辑 |
| 管理端配置 | `cmd/app` 运行参数页新增「数字分身 Runner」分组 | 与 WebSocket、MCP Server 等配置同一入口维护 |
| 部署形态 | 支持与 `buibuiCodex` 同机或独立机器；内网 HTTP + Bearer secret，跨机走防火墙白名单 / HTTPS 反代 | runner 与前端、后端网络位置解耦，`base_url` 指向 runner 即可 |
| 前端改动 | 无 | 注入点与现有读取路径完全重合 |

## Architecture / 总体结构

```text
企业微信消息
   │
   ▼
BaseChannel ──▶ delegation.Bus ──▶ runnerExecutor
                                      │
           ┌──────────────────────────┴──────────────────────────┐
           │ 有 ActiveExecutor                                   │ 无 ActiveExecutor
           ▼                                                     ▼
    ws.Server.Delegate                              TokenProvider.Token(userID)
                                                                 │
                                                                 ▼
                                                twin-runner HTTP（POST /sessions/open）
                                                                 │
                                                                 ▼
                                      无头 Chromium（每用户独立 context/page）
                                                                 │
                                                     打开 bodaWay 工作台
                                                     WS 连回 + executor.ready
                                                                 │
                          WaitExecutor(userID, timeout) ◀────────┘
                                      │
                                      ▼
                              ws.Server.Delegate
                                      │
                 Agent（ui_observe / ui_navigate / ui_act）
                                      │
                       ui.request / ui.response（现有协议）
                                      │
                任务终态 ──▶ 空闲计时 ──▶ runner（POST /sessions/close）
```

组件职责：

| 组件 | 职责 |
| --- | --- |
| `buibuiCodex` | 判断在线执行器、取 token、调 runner、等待 ready、空闲回收、错误提示 |
| `twin-runner` | 管理 Chromium 池与每用户 Page，执行 `open` / `close`，资源上限与崩溃清理 |
| bodaWay 前端 | 现有代码：拿注入的 token 登录、连 WS、注册执行器、响应页面桥 RPC |
| 外部 token 服务 | 按用户签发短期 token（本方案只定义接口） |

## Detailed Flows / 关键流程

### 1. 已有在线执行器（行为不变）

1. `runnerExecutor.Delegate` 先查 `wsServer.HasActiveExecutor(userID)`。
2. 有则直接调用 `wsServer.Delegate`，后续完全走现有链路。
3. 不触碰 runner。

### 2. 无在线执行器，按需拉起

1. `runnerExecutor.Delegate` 检查无在线执行器。
2. 按 `userID` 做 single-flight，避免并发请求重复开页。
3. 调 `TokenProvider.Token(ctx, userID)` 取 token。
4. 调 `runner.Open(ctx, userID, token, mode)`。
5. 调 `wsServer.WaitExecutor(ctx, userID, readyTimeout)` 等待页面注册执行器。
6. 成功后调用 `wsServer.Delegate` 发布任务；若返回的 `ExecutorBinding.TargetID` 不是 runner 的稳定 `viewerID`（说明期间员工浏览器抢先上线），则关闭刚开的 runner 页面并继续使用现有执行器。
7. 超时或失败：调 `runner.Close(userID, reason)` 并返回错误，由渠道回复明确提示。

### 3. 任务结束后空闲关闭

1. `wsServer` 在任务进入终态时通过 `DelegationObserver.TaskEnded(userID)` 通知空闲管理器；`TaskStarted` 时刷新活跃时间。
2. 终态包括：`EventFinished`、带 `Terminal=true` 的 `EventError`、`EventUserInput` / `EventApproval` 的 HITL fallback、`CancelLatest`（含微信“停止”）、发布失败后的 `dropDelegatedTask`。
3. 空闲管理器按固定周期扫描（如 30 秒），对 `runnerUsers` 中记录的用户检查：
   - 当前没有活动任务（`wsServer.HasActiveDelegatedTask(userID) == false`）；
   - `now - lastActiveAt >= idleClose`；
   - 则调用 `runner.Close(userID, "idle")` 并从 `runnerUsers` 移除。
4. `idleClose` 内来了新消息：`Delegate` 会复用已在线执行器，`TaskStarted` 刷新活跃时间，计时自然重置。
5. 任务运行中、等待审批中：因为仍有活动任务，不关闭。

### 4. token 无效

1. 页面拿到无效 token，`/login/userInfo` 失败，AuthProvider 清 token。
2. 在启用 SSO 的 web 构建里页面可能跳转到 SSO 登录页；这不影响流程。
3. 页面不会发 `executor.ready`，`WaitExecutor` 在 `readyTimeout` 后超时。
4. 后端调用 `runner.Close(userID, "ready_timeout")` 关闭页面，回复用户“数字分身启动失败，请稍后再试”。
5. 下次请求重新向 token 服务申请新 token 并重新打开。

### 5. 员工自己的浏览器抢先上线

- 单用户单执行器规则不变：新 ready 的执行器会撤销旧执行器（`executor.go:59`）。
- 若被撤销的旧 `TargetID` 是 runner 的 `twin-<userID>`，`DelegationObserver.ExecutorRevoked` 通知空闲管理器调用 `runner.Close(userID, "revoked")`，避免残留页面。
- 若任务执行中则现有 busy 规则直接拒绝接管，不会出现中途换页。

### 6. 并发与重试

- 同一 `userID` 的 `open` 在 `runnerExecutor` 内 single-flight，第二个请求等待第一个 Ensure 完成后直接复用执行器。
- `runner.Open` 对同一用户已存在页面时采用替换语义（关闭旧 context，用新 token 重开），避免残留失效登录态。
- `runner.Close` 幂等；对不存在的用户返回成功。

## Control API / 控制协议

v1 采用内网 HTTP，`buibuiCodex` 作为客户端，`twin-runner` 作为服务端。请求均带 `Authorization: Bearer <secret>`。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/v1/sessions/open` | 为指定用户打开页面（已存在则替换） |
| POST | `/v1/sessions/close` | 关闭指定用户页面（幂等） |
| POST | `/v1/sessions/close-all` | 关闭全部页面，后端启动/停止时调用 |
| GET | `/v1/sessions` | 运维观测：当前页面、打开时间、状态 |
| GET | `/v1/health` | 健康检查：浏览器可连接、容量信息 |

`POST /v1/sessions/open`：

```json
{
  "userID": "E001",
  "token": "***",
  "mode": "read"
}
```

返回 `200 {"ok":true}` 表示 context 已创建、页面导航已发起；**不代表 `executor.ready` 已完成**，就绪以 `WaitExecutor` 为准。返回 `429 {"ok":false,"error":"capacity_exhausted"}` 表示并发页面达到上限。

`POST /v1/sessions/close`：

```json
{
  "userID": "E001",
  "reason": "idle"
}
```

`reason` 取值：`idle` / `ready_timeout` / `revoked` / `superseded` / `backend_restart` / `shutdown` / `lifetime`。

## Runner 服务设计

### 技术选型

使用 Go + `github.com/go-rod/rod`，代码放仓库内 `cmd/twin-runner`，目录内自带独立 `go.mod`（`module github.com/kinwyb/buibuiCodex/cmd/twin-runner`，不依赖主模块，与现有 `cmd/app` 的独立模块做法一致；Go 会自动跳过嵌套模块，不影响主仓库 `go list ./...`）。

- `rod` 的 `browser.Incognito()` 直接创建独立 `BrowserContext`（CDP `Target.createBrowserContext`），正好对应“每用户一个 context”。
- `page.EvalOnNewDocument(js)` 在页面脚本执行前注入 `localStorage` / `sessionStorage`。
- 编译产物是单个静态二进制（`CGO_ENABLED=0`），部署只需二进制 + 系统 Chromium。
- 浏览器启动：`launcher.New().Bin(cfg.BrowserPath).Headless(true).Set(flags...)`；每用户：

```go
incognito, _ := browser.Incognito()          // Target.createBrowserContext
page, _ := incognito.Page(proto.TargetCreateTarget{URL: "about:blank"})
_ = page.EvalOnNewDocument(initScript(userID, token, viewerID))
_ = page.Navigate(cfg.FrontendBaseURL)
// 关闭：page.Close() + incognito.Close()（disposeBrowserContext）
```

- 浏览器进程级崩溃：`rod` 连接断开后置 runner 为 unhealthy，清理会话表；下次 `open` / `health` 时重建 launcher 与浏览器连接。
- 备选 `chromedp`（同样支持独立 browser context），仅作备选；协议与接口不变。
- 构建与测试：`cd cmd/twin-runner && CGO_ENABLED=0 go build -o twin-runner .`、`go test ./...`。

### 页面与上下文配置

- 每个用户：一个 `BrowserContext` + 一个 `Page`，不复用 context 打开多个用户页面。
- 视口固定 `1440×900`，`locale=zh-CN`，`timezoneId=Asia/Shanghai`（避免响应式分支和日期展示漂移，不追求像素一致）。
- 启动参数：`--disable-dev-shm-usage`、`--disable-gpu`、`--disable-background-timer-throttling`、`--disable-renderer-backgrounding`、`--disable-backgrounding-occluded-windows`；容器内以非 root 运行并按需 `--no-sandbox`。
- 安装中文字体（如 `fonts-noto-cjk`），避免布局测量异常。

### 打开页面初始化脚本

runner 用 `page.EvalOnNewDocument` 注入（页面脚本执行前生效）：

```js
localStorage.setItem('boda_token', token);
sessionStorage.setItem('buibui.agent.executor-enabled', 'true');
sessionStorage.setItem('buibui.agent.viewer-id', viewerID);
localStorage.setItem('boda_workbench.agent_collapsed', '1'); // 收起右侧助手面板
```

- `viewerID` 由 runner 按用户稳定生成：`twin-<userID>`；必须满足服务端 `validUserID`（仅 `A-Za-z0-9-`，长度 ≤ 64），超长时取哈希后缀。
- 若 runner 连接的前端构建自带正确的 API / WS 地址则无需额外注入；如部署需要，可通过 `EvalOnNewDocument` 设置 `window.__BODA_SETTINGS__`（`apiBaseUrl`、`agentWsUrl`），前端 `runtime-config.ts` 在模块顶层读取，无需改代码。
- 导航到工作台 `/`；`MainLayout` 注册工作台桥、`AgentChatPage` 常驻（收起是 `display:none` 不卸载），收到 hello 后自动发送 `executor.ready`。
- `boda_workbench.agent_collapsed=1` 让工作台默认收起右侧助手（只留 44px 窄轨），页面桥不受影响，截图能看到更多业务内容。

### 会话生命周期

- 会话表：`userID -> {context, page, viewerID, openedAt, lastEventAt}`。
- `open`：若同用户已有会话，先关闭旧 context 再创建新 context。
- `close`：关闭并删除 context，释放 local/session storage 与页面内存；幂等。
- 页面崩溃、context 关闭、导航异常：从会话表移除，记录日志；后端下次 `WaitExecutor` 失败或下次请求重新 `open`。
- 容量：`max_pages` 达到上限时拒绝新 `open`（429）；`max_page_lifetime_minutes`（如 240 分钟）兜底回收。
- 后端重启：`main.go` 启动时调用 `close-all` 清理孤儿页面（后端内存任务本身已丢失，重新打开成本可接受）。
- 日志：记录 `userID`、`viewerID`、`open/close` 原因、耗时、失败原因；**严禁记录 token**。

### 安全

- runner 只监听内网地址，接口强制 Bearer secret（`secret` 为空拒绝启动）；不暴露远程调试端口（调试时仅绑定 127.0.0.1 并通过 SSH 隧道）。
- 跨机部署时安全组 / 防火墙只放行 `buibuiCodex` 所在机器访问 runner 端口；如经过共享网络，在 runner 前加 HTTPS 反向代理，后端 `base_url` 填 `https://...`。
- context 不设置持久化用户目录，token 只存在于页面内存/localStorage，关闭即失效。
- runner 进程与 `buibuiCodex` 分开部署，独立权限与资源限制；建议独立容器或 systemd 服务。
- 页面操作仍受现有 read/action 档位和企微审批约束，不增加额外权限。

### Runner 自身配置

runner 是独立应用，自己的启动参数不放进 `buibui.json`，也不进 DB；由 `cmd/twin-runner` 自己的配置文件（如 `twin-runner.json`）或环境变量提供，`secret` 建议走环境变量 `TWIN_RUNNER_SECRET`：

```json
{
  "listen": "0.0.0.0:8770",
  "secret": "***",
  "frontend_base_url": "http://boda-way.internal/",
  "api_base_url": "",
  "agent_ws_url": "ws://buibui-codex.internal:8765/ws",
  "browser_path": "/usr/bin/chromium",
  "max_pages": 8,
  "max_page_lifetime_minutes": 240,
  "viewport": "1440x900",
  "locale": "zh-CN",
  "timezone": "Asia/Shanghai",
  "chromium_flags": ["--disable-dev-shm-usage", "--disable-gpu"]
}
```

- `secret` 必须与后端 DB 里 `twin_runner.secret` 一致。
- `max_pages` / `max_page_lifetime_minutes` 是 runner 自己的资源兜底；`ready_timeout_seconds` / `idle_close_minutes` 留在后端，因为任务终态与等待就绪只在 `buibuiCodex` 可见。
- `api_base_url` / `agent_ws_url` 可选，非空时通过 `EvalOnNewDocument` 注入 `window.__BODA_SETTINGS__`（`apiBaseUrl` / `agentWsUrl`），覆盖前端构建期默认值；独立机器部署且前端构建产物默认指向 localhost 或错误地址时必须配置。`agent_ws_url` 必须是 runner 机器能访问到的 `buibuiCodex` WS 地址。
- `frontend_base_url` 由 runner 机器访问，必须指向 runner 网络可达的 bodaWay web 部署。

### 部署形态

runner 支持两种部署位置，控制协议与后端代码完全一致，只改 `twin_runner.base_url`：

| 形态 | 说明 | 注意点 |
| --- | --- | --- |
| 同机部署 | `base_url = http://127.0.0.1:8770` | 最简单；与 `buibuiCodex` 共享 CPU/内存，注意 `max_pages` 与容器内存限制 |
| 独立机器部署 | `base_url = http://<runner 内网地址>:8770`（或 HTTPS 反代地址） | 独立机器需能访问 `frontend_base_url` 与 `agent_ws_url`（`buibuiCodex` WS）；安全组只放行后端 IP；runner 机器安装 Chromium 与中文字体（`fonts-noto-cjk`）、配置时区 |

独立机器部署的检查清单：

1. runner 机器能访问前端页面地址和 `agent_ws_url`；`buibuiCodex` 机器能访问 runner 的 `base_url`。
2. `twin_runner.secret`（DB）与 runner 的 `secret`（env / 配置文件）一致。
3. runner 机器 `max_pages` 按内存设置（每个页面按 150–250 MB 估算），`buibuiCodex` 侧 `ready_timeout_seconds` 覆盖跨机网络耗时。
4. 每套 `buibuiCodex` 只配置一个 runner 地址；多 runner 调度不在本版范围。

## buibuiCodex 改动清单

### 配置

`twin_runner` 配置进数据库的 runtime config（与 WebSocket、Delegation、MCP Server 同一套 revision / 字段表 / 密钥加密机制），不写 `buibui.json`。

1. 新增 `core/config/twin_runner.go`：

```go
type TwinRunnerConfig struct {
	Enabled               bool   `json:"enabled"`
	BaseURL               string `json:"base_url"`
	Secret                string `json:"secret"`
	ReadyTimeoutSeconds   int    `json:"ready_timeout_seconds"`
	IdleCloseMinutes      int    `json:"idle_close_minutes"`
	RequestTimeoutSeconds int    `json:"request_timeout_seconds"`
}
```

`SetDefaults()` 填 `ready_timeout_seconds=10`、`idle_close_minutes=10`、`request_timeout_seconds=15`；`RuntimeConfig` 增加 `TwinRunner *TwinRunnerConfig \`json:"twin_runner"\``，默认关闭。

2. `core/db/config_tables.go`：`ConfigRuntime` 增加字段（GORM `AutoMigrate` 自动加列）：
   - `TwinRunnerEnabled bool`
   - `TwinRunnerBaseURL string`
   - `TwinRunnerSecretCiphertext string`（`gorm:"type:text"`）
   - `TwinRunnerReadyTimeoutSeconds int`
   - `TwinRunnerIdleCloseMinutes int`
   - `TwinRunnerRequestTimeoutSeconds int`
3. `core/config/tables.go`：`runtimeToTables` / `tablesToRuntime` 双向映射，Secret 用现有 `encryptOptionalSecret` / `decryptOptionalSecret`。
4. `core/config/secrets.go`：注册敏感路径 `twin_runner.secret`（`RedactRuntime`、`configuredSecretValues`、`ApplySecretPath`、`ClearSecretPath`）。
5. `core/config/module.go`：`RuntimeModule` 增加 `TwinRunner *TwinRunnerConfig`，`moduleValue` / `replaceModule` 带上；管理端 API 无需改路由。
6. `core/config/validate.go`：启用时校验 `base_url` 为 http/https、`secret` 非空、各超时为正、`ready_timeout_seconds` 小于渠道回调超时；未启用时允许留空。
7. `core/config/hot.go`：`twin_runner` 视为 restart-only 字段（不进 `hotOnlyView`），与 WebSocket 配置一致；激活后提示需重启。
8. `cmd/configctl` 不用改代码，import / export / validate 自动支持 `twin_runner` 字段。

`TokenProvider` 默认实现直接复用现有 `mcp/edp` 的 `edp.GetToken(userID)`（`/login/secretLogin` + token 缓存 + `/login/userInfo` 校验；`NewAPIClient` / `NewTokenCache` 在 `mcp/server.go` 启动时初始化），不新增 token 签发配置；接口可注入，测试用 fake 实现。

### `cmd/app` 配置管理端

- `internal/api/client.go`：新增 `TwinRunner` 结构体并挂到 `RuntimeValue`（字段与 `core/config.TwinRunnerConfig` 对齐）。
- `internal/state/runtime_store.go`：`cloneRuntimeValue`、`sanitizeRuntimeValue`（清空 Secret）、`runtimeSecretDraftPresent`（新增 Secret 录入检测）、默认值补齐。
- `internal/views/runtime_view.go`：新增「数字分身 Runner」分组：启用开关、Base URL、Secret（`secretEditor` + `twin_runner.secret`）、就绪超时、空闲关闭分钟、请求超时。
- `internal/api/client_test.go` 及状态测试补充 `twin_runner` 序列化 / 密钥脱敏用例。

### 新增包 `core/twinrunner`

- `Client`：HTTP 调用 `open` / `close` / `close-all` / `health`，带超时和鉴权头。
- `TokenProvider` 接口：`Token(ctx, userID) (string, error)`；默认实现调用 `edp.GetToken(userID)`，由 `main.go` 注入，测试可替换为 fake。
- `IdleManager`：维护 `runnerUsers map[userID]time.Time` 和扫描 ticker；持有 `*ws.Server`（或窄接口）和 runner `Client`。
- 错误定义：`ErrRunnerUnavailable`、`ErrRunnerOpenFailed`、`ErrRunnerReadyTimeout`、`ErrTokenUnavailable`。

### `core/ws/server` 增补（不改变现有协议）

- `HasActiveExecutor(userID) bool`：包装 `hub.ActiveExecutor`。
- `WaitExecutor(ctx, userID, timeout) (conn.ExecutorBinding, error)`：等待 `SetExecutor` 通知，超时/取消返回错误。
  - `conn.Hub` 在 `SetExecutor` / `ClearExecutor` / `Remove` 时唤醒对应等待者，避免轮询。
- `HasActiveDelegatedTask(userID) bool`：导出已有内部方法（`delegation_results.go:81`）。
- `Options` 增加可选 `DelegationObserver`：
  - `TaskStarted(userID)`：新任务发布成功后调用。
  - `TaskEnded(userID)`：任务从 `delegatedTasks` 移除时调用（覆盖 `EventFinished`、terminal `EventError`、HITL fallback、`CancelLatest`、`dropDelegatedTask`）。
  - `ExecutorRevoked(userID, targetID)`：执行器被新连接接管时调用。
- 在 `handleExecutorReady` 的接管分支，记录被撤销的旧 `targetID` 并通知 observer。

### 执行器包装与装配

- 新增 `runnerExecutor`（实现 `delegation.Executor`）：
  - `Delegate`：有在线执行器 → 直接 `wsServer.Delegate`；没有 → single-flight `Ensure`（取 token → `runner.Open` → `WaitExecutor` → 校验 targetID）→ `wsServer.Delegate`。
  - `CancelLatest`：透传 `wsServer.CancelLatest`。
- `main.go` 在 `delegation.NewBus()` 后注册 `runnerExecutor` 代替直接注册 `wsServer`（`main.go:154`）；runner 未启用时保持现状直接注册 `wsServer`，行为完全兼容。
- 启动时如 runner 已启用，best-effort 调用 `runner.CloseAll(ctx)`。
- 配置热更新：`twin_runner` 属重启生效（与现有非热更新配置一致）；`delegation.enabled` 仍可热切换。

### 渠道错误提示

`channel/delegation.go` 的 `digitalTwinErrorText` 增加：

- runner 不可达 / 启动失败 / ready 超时 → “数字分身启动失败，请稍后再试”
- token 获取失败 → “数字分身暂时不可用，请稍后再试”

保留原有 `ErrTargetUnavailable` 含义（未启用 runner 时仍提示先登录 Web）。

## Failure Handling / 失败与边界

| 场景 | 行为 |
| --- | --- |
| 已有在线执行器 | 直接复用，不调 runner |
| runner 已启用但不可达 | 返回“数字分身启动失败”，不打开页面 |
| token 获取失败 | 返回“数字分身暂时不可用”；不调 runner |
| token 无效导致 SSO 跳转 | 页面不会 ready；`WaitExecutor` 超时 → `close` → 返回失败；下次重新签发 token |
| 页面打开超时（10s） | `close` 并返回失败，不悬挂任务 |
| 页面中途崩溃 | WS 断开，Hub 移除执行器；runner 从会话表清理；下次请求重新打开 |
| 任务执行中空闲计时器触发 | 不关闭（`HasActiveDelegatedTask == true`） |
| 用户浏览器抢先 ready | 现有接管规则撤销 runner 执行器 → observer 关闭 runner 页面 |
| 同一用户并发消息 | `Ensure` single-flight；只打开一个页面 |
| 达到 `max_pages` | runner 返回 429 → 渠道提示启动失败 |
| 后端重启 | 启动时 `close-all` 清理孤儿页面；后续请求按需重开 |
| runner 重启 | 所有执行器掉线；后续请求重新打开并等待 ready |

## Testing Plan / 验证方案

遵循仓库约定，不运行裸 `go test ./...`。

### 单元测试（buibuiCodex）

- `core/twinrunner`：fake runner HTTP server 覆盖 `open` 成功、容量不足、超时、`close` 幂等；`IdleManager` 覆盖“任务中不关、空闲到点关、新任务重置计时、非 runner 用户不关”。
- `core/ws/server`：`WaitExecutor` 通知/超时/取消；`DelegationObserver` 在 finished / terminal error / cancel / HITL fallback 各路径只触发一次 `TaskEnded`。
- `runnerExecutor`：有执行器直通；无执行器先 open 再 delegate；ready 超时关闭页面并返回错误；等待期间员工浏览器上线时关闭 runner 页面并使用现有执行器。
- `channel`：新错误文案映射。
- `core/config`：`twin_runner` 字段表往返、Secret 加密/脱敏/`ConfiguredSecretPaths`、模块更新与校验错误。
- `cmd/app`：`RuntimeValue` 含 `twin_runner` 的脱敏、Secret 草稿检测与克隆。

### Runner 测试

- （`cmd/twin-runner` 内独立 `go test ./...`）
- HTTP 接口：鉴权、`open/close/close-all/health`、重复 `open` 替换、重复 `close` 幂等、容量限制。
- 页面隔离：两个用户并行打开，localStorage token 不串。
- 初始化脚本：验证页面加载后 `boda_token`、`executor-enabled`、`viewer-id` 生效（可用本地 stub 页面替代真实前端）。

### 端到端验收（联调环境）

1. 无在线执行器时发企微私聊 → runner 自动打开页面 → 收到“已转给数字分身” → 页面回复结果。
2. 页面完成后保持空闲，X 分钟后 runner 页面自动关闭且无残留进程。
3. 空闲窗口内再次发消息 → 复用现有页面，不重新打开。
4. token 无效 → 页面跳转/停留 → 超时后页面关闭，微信收到失败提示；下一轮有新 token 时恢复正常。
5. 员工浏览器同时在线时，优先使用浏览器执行器，runner 不重复打开。
6. 查看 `GET /v1/sessions` 确认并发页面数与回收状态。
7. 现有数字分身测试（`core/ws/... ./channel/...`）全部通过。

## Rollout / 上线与回退

- 默认 `twin_runner.enabled=false`，配置关闭时与原行为完全一致。
- 开启步骤：部署 runner → 配 `twin_runner` → 验证单用户 → 小范围白名单。
- 回退：关闭 `twin_runner.enabled` 或关闭 `delegation.enabled`，立即回到现有“无在线执行器即失败”的行为。
- 监控：runner 页面数/内存、`open` 成功率、ready 超时次数、平均页面存活时长。

## Implementation Plan / 实施顺序

1. `cmd/twin-runner`（独立 `go.mod`）：配置加载 + HTTP 接口 + rod 浏览器池 + 每用户 `Incognito()` context + `EvalOnNewDocument` + `open/close/close-all` + 容量和兜底回收。
2. `buibuiCodex` 配置：`core/config` 的 `TwinRunnerConfig` + DB 字段表 + Secret 路径 + 模块序列化 + 校验；`cmd/app` 运行参数页同步加分组。
3. `buibuiCodex`：`core/ws/server` 的 `HasActiveExecutor` / `WaitExecutor` / observer / `HasActiveDelegatedTask`。
4. `core/twinrunner` 客户端 + `TokenProvider`（默认 `edp.GetToken`）+ `IdleManager` + `runnerExecutor` 包装与 `main.go` 装配。
5. 错误文案、启动时 `close-all`。
6. 单元测试 + 联调验收 + 补充 `core/ws/README.md` 说明。

## Confirmed Decisions / 已确认事项

1. Runner 技术栈：Go + `rod`，独立模块 `cmd/twin-runner`，目录内自带 `go.mod`。
2. `TokenProvider`：默认直接用 `edp.GetToken(userID)`。
3. 部署位置：支持独立机器部署（也可同机），独立机器配置见「部署形态」。
4. 默认值：`ready_timeout_seconds=10`、`idle_close_minutes=10`、`request_timeout_seconds=15`、`max_pages=8`、`max_page_lifetime_minutes=240`；均可配置。
5. 后端启动时调用 `close-all` 清理孤儿页面。
6. 后端配置存入 DB runtime config 的 `twin_runner` 段，并在 `cmd/app` 运行参数页维护；runner 自身配置独立。
