# Buibui Config Admin 功能与代码导读

Author(s): Codex, project maintainers  
Last updated: 2026-11-30  
Audience: 维护 `cmd/app` 的开发者  
Related: [配置管理方案](./config-management.md) / [生产迁移手册](./config-production-migration.md)

## 1. 应用定位

`cmd/app` 是独立的 MyGo 原生应用，不是浏览器管理后台：

- 使用 `github.com/egoist/mygo/ui` 绘制。
- 没有 HTML、JavaScript、WebView、React、Ant Design。
- 通过 `net/http` 调用服务端 `/admin/v1/*`。
- 不直接连接数据库。
- 不保存根密钥，只保存派生认证密钥。

应用负责：

1. 读取和编辑各配置域。
2. 保存候选 revision。
3. 显式激活候选。
4. 查看发布历史并回滚。
5. 显示 active / running / pending restart 状态。

## 2. 目录与职责

```text
cmd/app/
├── main.go                         应用状态、动作编排、启动
├── mygo.json                       MyGo 应用名、标识、版本
├── internal/api/client.go          REST DTO、认证信封、请求封装
├── internal/state/
│   ├── store.go                    Agent 与总 Snapshot
│   ├── provider_store.go           Provider 页面状态
│   ├── mcp_store.go                MCP 页面状态
│   ├── channels_store.go           Channel 页面状态
│   ├── runtime_store.go            运行参数页面状态
│   └── history_store.go            发布历史页面状态
├── internal/views/
│   ├── shell.go                    Sidebar、Toolbar、概览、Agent
│   ├── provider_view.go            Provider 页面
│   ├── mcp_view.go                 MCP 页面
│   ├── channels_view.go            Channel 页面
│   ├── runtime_view.go             运行参数页面
│   ├── history_view.go             发布历史页面
│   └── settings_dialog.go          连接设置弹窗
└── *_test.go                       headless UI、REST、E2E
```

`cmd/app` 是独立 Go module。它通过 `replace` 在测试中依赖根模块的 `core/adminapi`、`core/config` 和 `internal/db`；生产运行只依赖自己的 API DTO 与 HTTP。

## 3. 运行时模型

MyGo 原生 UI 的 view 是每帧重建的状态函数。这个项目的模式是：

```text
Store.Snapshot()
  -> views.Shell()
  -> 当前页面 view
  -> 用户点击 / 输入
  -> Actions 回调 main.go
  -> 后台 goroutine 调 REST
  -> Store 提交结果
  -> win.Invalidate()
  -> 下一帧重新绘制
```

关键规则：

- 不要在 view 里发 HTTP。
- 不要在 view 里直接改 Store 内部字段。
- 异步请求统一用 `BeginXxx` / `FinishXxx` 状态对。
- Store 内部用互斥锁保护，`Snapshot()` 返回克隆副本。
- 页面上的长期列表、分割条位置保存在 `app` 字段里，不进入 Store。

## 4. 启动与连接

入口在 `main.go`：

- `newApp()`：初始化 Store、页面分割条和客户端解析函数。
- `mygo.App.WhenReady()`：创建窗口并触发首次 `reload()`。
- `app.view()`：把 Store Snapshot 和 `views.Actions` 交给 Shell。

连接配置路径：

```text
~/Library/Application Support/Buibui Config Admin/admin-client.json
```

内容：

```json
{
  "base_url": "http://127.0.0.1:9091",
  "admin_auth_key": "<base64 derived key>"
}
```

同一台机器运行开发和生产环境时，可以用 `profiles` 保存多套连接，并通过 `active` 选择当前环境。`config_key_file` 指向服务端使用的 `BUIBUI_CONFIG_KEY` 文件，app 连接时会本地派生认证密钥，不需要手工维护 `admin_auth_key`：

```json
{
  "active": "dev",
  "profiles": [
    {
      "name": "dev",
      "base_url": "http://127.0.0.1:9091",
      "config_key_file": "~/.config/buibui/config.key"
    },
    {
      "name": "prod",
      "base_url": "http://127.0.0.1:9092",
      "config_key_file": "~/.config/buibui/prod.key"
    }
  ]
}
```

连接设置中可以切换 `active` 环境、新增或删除环境，并修改当前环境的地址、根密钥文件或认证密钥。没有未保存修改时，选择环境会立即写入 `active` 并重新连接；修改地址或密钥后需要点“保存修改”。侧边栏顶部会显示当前环境名称。旧的单环境配置会显示为“默认”环境，第一次新增环境时会自动迁移为 `profiles` 结构。

配置了 `config_key_file` 后，app 会从服务端根密钥自动派生认证密钥，`admin_auth_key` 可以留空。只有 app 无法读取根密钥文件（例如远程服务端或权限隔离）时，才需要直接配置 `admin_auth_key`。

读取链路：

```text
clientFromUserData()
  -> resolveClientPath()
  -> readClientConfig()
  -> clientConfig.profile()
  -> clientProfile.authKey()（直接密钥或从根密钥文件派生）
  -> api.New()
```

路径和文件名逻辑在 `main.go`：

- `userDataClientPath()`：定位 MyGo 用户数据目录。
- `readClientConfig()`：解析 JSON。
- `readClient()`：校验 key 并创建 API Client。

连接设置弹窗：

- 入口：`internal/views/shell.go` 的 Sidebar 底部“连接设置”。
- 视图：`internal/views/settings_dialog.go` 的 `connectionDialog()`。
- 打开：`main.go` 的 `openConnectionSettings()`。
- 保存：`main.go` 的 `saveConnectionSettings()`。

行为要点：

- 地址和认证密钥在同一个弹窗里编辑。
- 密钥输入框使用 `Password()`，不回显已保存密钥。
- 已有密钥时，密钥留空表示沿用原值。
- 保存后写回 `admin-client.json`，权限 `0600`，并重新执行 `reload()`。
- 地址必须使用 `http` 或 `https`，密钥 Base64 解码后必须是 32 字节。

## 5. 页面总览

| 页面 | 视图入口 | 状态 | 主要动作 |
| --- | --- | --- | --- |
| 概览 | `overviewPage()`，`shell.go:278` | `api.Overview` | `reload()` |
| Agent | `agentsPage()` / `agentInspector()`，`shell.go:346` / `shell.go:505` | `state.AgentPage` | 保存、激活 |
| Provider | `providersPage()`，`provider_view.go:11` | `state.ProviderPage` | 保存、激活 |
| MCP | `mcpPage()`，`mcp_view.go:11` | `state.MCPPage` | 新增、保存、删除、激活 |
| Channel | `channelsPage()`，`channels_view.go:15` | `state.ChannelPage` | 六个 Tab、保存、激活 |
| 运行参数 | `runtimePage()`，`runtime_view.go:12` | `state.RuntimePage` | 保存、激活 |
| 发布历史 | `historyPage()`，`history_view.go:12` | `state.HistoryPage` | 读取、激活回滚 |
| 连接设置 | `connectionDialog()`，`settings_dialog.go:15` | `app` 字段 | 保存连接、重新加载 |

行号基于 2026-11-30 当前代码。后续以函数名和文件名为主，行号只用于快速定位。

## 6. 页面细节

### 6.1 概览

代码位置：

- 视图：`internal/views/shell.go` 的 `overviewPage()`。
- 数据：`internal/api/client.go` 的 `LoadOverview()`。
- 动作：`main.go` 的 `reload()`。

职责：

- 显示 active / running revision。
- 显示待重启状态。
- 显示 Agent、Provider、MCP、启用 Channel 数量。
- 读取失败时显示全局错误条和“重试”。

修改要点：

- `LoadOverview()` 当前由两个请求组成：`/admin/v1/runtime/config` 和 `/admin/v1/config`。
- 任一个请求失败会返回已成功读取的部分数据，并用 `errors.Join` 合并错误。
- 新增概览指标时，优先扩展 `api.Overview`，不要在 view 里额外发请求。

### 6.2 Agent

代码位置：

- 页面：`internal/views/shell.go` 的 `agentsPage()`。
- 列表：`agentListPanel()`。
- 编辑器：`agentInspector()`。
- 状态：`internal/state/store.go` 的 `AgentPage`、`AgentDraft`。
- 读取：`main.go` 的 `reloadAgents()`。
- 保存：`main.go` 的 `saveAgent()`。
- 激活：`main.go` 的 `activateAgent()`。
- REST：`/admin/v1/config/agents`。

关键点：

- Agent 页面没有单独的 view 文件，入口在 `shell.go`，这是当前目录结构里唯一这样的模块。
- 编辑时使用 `AgentDraft`，保存前不覆盖 `Agents` 原值。
- `UseAllMCP=true` 时提交的 `MCP` 为空，表示继承全部已启用 MCP。
- 编辑已有 Agent 时会保留原有 `MCPProvider` 映射，避免高级 MCP 配置被页面编辑逻辑清空。
- `IsDefault` 决定 `value.agent`；取消默认会清空默认 Agent。
- 候选保存后只显示 candidate revision，点“激活候选”才切换 active。

### 6.3 Provider

代码位置：

- 页面：`internal/views/provider_view.go` 的 `providersPage()`。
- 列表：`providerListPanel()`。
- 编辑器：`providerInspector()`。
- 状态：`internal/state/provider_store.go`。
- 读取：`main.go` 的 `reloadProviders()`。
- 保存：`main.go` 的 `saveProvider()`。
- 激活：`main.go` 的 `activateProvider()`。
- REST：`/admin/v1/config/providers`。

关键点：

- Provider 的 API Key 是只写字段，服务端不会通过读取接口返回明文。
- `ConfiguredSecrets` 只告诉页面哪些 Secret 已配置。
- 新增 Provider 时前端先做同名称检查，最终仍以服务端完整配置校验为准。
- 默认 Provider 通过 `value.provider` 维护。
- API Key 路径由 `state.SecretPath("providers", name, "api_key")` 生成。
- 修改地址或默认模型时，API Key 可以留空；清空 Key 需要明确勾选清空操作。

### 6.4 MCP

代码位置：

- 页面：`internal/views/mcp_view.go` 的 `mcpPage()`。
- 列表：`mcpListPanel()`。
- 编辑器：`mcpInspector()`。
- 键值编辑器：`mcpKeyValueEditor()`。
- 状态：`internal/state/mcp_store.go`。
- 读取：`main.go` 的 `reloadMCP()`。
- 保存：`main.go` 的 `saveMCP()`。
- 删除：`main.go` 的 `deleteMCP()`。
- 激活：`main.go` 的 `activateMCP()`。
- REST：`/admin/v1/config/mcp`。

关键点：

- 支持 stdio 和 HTTP 两种模式。
- stdio 使用 `command`、`args`、`env`。
- HTTP 使用 `url`、`http_headers`。
- Auth、Env 值、Header 值都通过 `secrets` 提交，不放在普通 `value` 中。
- 删除键值项时，代码会把被删除的 Secret 路径放入 `clear_secrets`。
- MCP 删除也是基于当前列表生成新的完整 MCP 模块快照，再保存候选 revision。

### 6.5 Channel

代码位置：

- 页面：`internal/views/channels_view.go` 的 `channelsPage()`。
- 企业微信：`wxComTab()`、`wxComList()`、`wxComInspector()`。
- 飞书：`feishuTab()`。
- Telegram：`telegramTab()`。
- WhatsApp：`whatsappTab()`。
- CLI：`cliTab()`。
- 会话绑定：`bindingsTab()`。
- 状态：`internal/state/channels_store.go`。
- 保存：`main.go` 的 `saveChannels()`。
- 激活：`main.go` 的 `activateChannels()`。
- REST：`/admin/v1/config/channels`。

六个 Tab：

1. 企业微信
2. 飞书
3. Telegram
4. WhatsApp
5. CLI
6. 会话绑定

关键点：

- Channel 页面保存的是整个 Channel 模块快照。
- 企业微信支持多账号、数字分身和发送者白名单；发送者映射统一在“用户映射”模块维护，账号的数字分身也可配置“固定映射用户”（该账号所有发送者都映射到同一 Web 用户/数字员工，优先于发送者映射）。
- 新增企业微信账号会在本地先检查 ID 非空和重复。
- 渠道默认 Agent 和会话绑定目标会引用 Agent；服务端会做跨模块引用校验。
- 飞书、Telegram、WhatsApp、企业微信的 Secret 字段都走 `secrets` / `clear_secrets`。
- Thread Binding 编辑使用下标选中，删除或重排时要注意 `SelectedBinding` 的边界。

### 6.6 用户映射

代码位置：

- 页面：`internal/views/mappings_view.go` 的 `mappingsPage()`。
- 状态：`internal/state/mappings_store.go`。
- 保存：`main.go` 的 `saveMapping()`。
- 激活：`main.go` 的 `activateMapping()`。
- REST：`/admin/v1/config/mappings`。

统一映射表：

- 数据库表：`config_user_mappings`。
- `type=mcp`：MCP Server 用户映射，`scope=mcp_server`。
- `type=digital_twin`：数字分身用户映射，`scope` 为企业微信账号 ID。
- MCP 和 Channel 不再单独创建用户映射表。

Channel 通用表：

- 通道主体：`config_channels`，用 `channel` 字段区分 telegram、whatsapp、feishu、cli、wxcom。
- 通道账号：`config_channel_accounts`，使用 `channel + account_id` 标识。
- 允许 ID：保存在通道或账号父表的 `allowed_ids` 字段中，逗号分隔；为空表示不限制，非空只允许列表内发送者，企业微信会向未授权发送者回复拒绝提示。
- 数字分身：`config_channel_digital_twins`。
- 数字分身模式：`mode` 字段，支持 `read`、`action`，空值按 `read`。
- 数字分身允许发送者：保存在 `allowed_senders` 字段中，逗号分隔。
- 数字分身固定映射用户：保存在 `config_channel_digital_twins.fixed_user`，非空时优先于 `user_mappings` 的发送者映射。
- 不再为 wxcom 等单一渠道创建专属主体、账号或数字分身表。

### 6.7 运行参数

代码位置：

- 页面：`internal/views/runtime_view.go` 的 `runtimePage()`。
- 分组：`runtimeSection()`。
- 状态：`internal/state/runtime_store.go`。
- 读取：`main.go` 的 `reloadRuntime()`。
- 保存：`main.go` 的 `saveRuntime()`。
- 激活：`main.go` 的 `activateRuntime()`。
- REST：`/admin/v1/config/runtime`。

维护内容：

- 公共运行配置统一存放在 `config_runtime` 单行表中，包括 Docker 镜像、Delegation、WebSocket、Page Router 和 MCP Server。
- WebSocket 允许来源仍是一对多数据，存放在 `config_runtime_allowed_origins`。
- WebSocket 开关、Host、Port、Path、超时、连接数、上传大小、文件保留时间。
- Page Router。
- Delegation 数字分身总开关。
- MCP Server。
- Docker 镜像等运行级参数。

关键点：

- 上传大小在 UI 以 MB 编辑，提交前左移 20 位换算为字节。
- `websocket.page_router.api_key` 和 `mcp_server.clientSecret` 是只写 Secret。
- `normalizeRuntimeValue()` 会补齐空结构，避免 view 里反复判空。
- `sanitizeRuntimeValue()` 会清空 Secret 展示值，只保留已配置状态。
- 运行参数中的 WebSocket、Page Router 和 MCP Server 变更需要重启；`delegation.enabled` 激活后立即生效。

### 6.8 发布历史

代码位置：

- 页面：`internal/views/history_view.go` 的 `historyPage()`。
- 状态：`internal/state/history_store.go`。
- 读取：`main.go` 的 `reloadHistory()`。
- 回滚：`main.go` 的 `activateHistory()`。
- 列表 REST：`/admin/v1/config/revisions`。
- 激活 REST：`/admin/v1/config/revisions/{id}/activate`。

关键点：

- 历史接口只返回版本摘要，不返回加密 payload。
- 列表显示 revision、创建时间、备注、active、running。
- 点击“激活所选版本”先进入确认弹窗，不直接发请求。
- 回滚只改变 active，running 保持不变，界面显示“待重启”。
- 回滚成功后 `FinishHistoryActivate()` 会清空其他模块页面状态，防止用回滚前的旧内容继续保存。
- 回滚失败时保留原 active 状态并显示服务端错误。

### 6.9 连接设置

代码位置：

- 入口：`internal/views/shell.go` 的 Sidebar 底部。
- 弹窗：`internal/views/settings_dialog.go` 的 `connectionDialog()`。
- 状态：`main.go` 的 `settingsOpen`、`settingsBaseURL`、`settingsAuthKey` 等字段。

关键点：

- 不提供账号密码登录。
- 认证密钥是部署凭证，不是用户密码。
- 保存前校验 URL scheme、主机、Base64 和 32 字节长度。
- 保存成功后写回 `admin-client.json`，并重新加载当前页面。
- 配置文件路径在弹窗里显示，便于排查“读的是哪个文件”。

## 7. Shell 与版本状态

代码位置：`internal/views/shell.go`。

Shell 包含：

- 侧边栏模块导航。
- 顶部工具栏。
- active / running / pending restart 状态。
- 全局读取错误条。
- 当前页面内容滚动区。

工具栏状态：

- `dirty`：当前模块有未保存修改。
- `candidateRevision`：已保存但未激活的版本。
- `waitingRestart`：active 与 running 不一致，或服务端报告 pending restart。

页面懒加载在 `main.go` 的 `setPage()` 中完成。切换页面时，如果该模块尚未 Loaded，就自动触发对应 `reloadXxx()`。

模块 GET 现在返回三个版本：

- `revision`：当前工作版本，也是保存候选时的 `If-Match`。
- `activeRevision`：已激活版本，也是激活和回滚时的 `If-Match`。
- `candidateRevision`：工作版本与 active 不一致时的候选版本。

各页面状态里的 `WorkingRevision` 用于保存候选；`ActiveRevision` 用于激活和显示 active。

激活或回滚会由服务端覆盖全部模块字段表。Store 会清空除当前页面外的其它模块状态，避免页面里的旧工作配置在下一轮保存时覆盖刚恢复的字段表。

主要动作编排位置：

| 动作 | 代码位置 |
| --- | --- |
| 总刷新 | `main.go:144` `reload()` |
| 页面懒加载 | `main.go:159` `setPage()` |
| Agent 读取 / 保存 / 激活 | `main.go:177` / `197` / `223` |
| Provider 保存 / 激活 | `main.go:273` / `325` |
| MCP 保存 / 删除 / 激活 | `main.go:375` / `409` / `449` |
| Channel 保存 / 激活 | `main.go:499` / `548` |
| 运行参数保存 / 激活 | `main.go:599` / `634` |
| 发布历史读取 / 回滚 | `main.go:665` / `685` |
| 连接设置打开 / 保存 | `main.go:1070` / `1102` |

## 8. REST 客户端与认证

代码位置：`internal/api/client.go`。

接口：

| Method | Path | 用途 |
| --- | --- | --- |
| `GET` | `/admin/v1/runtime/config` | active / running / pending |
| `GET` | `/admin/v1/config` | 完整脱敏配置与选项 |
| `GET` | `/admin/v1/config/{module}` | 模块脱敏快照 |
| `PUT` | `/admin/v1/config/{module}` | 写模块字段表并保存候选 revision |
| `GET` | `/admin/v1/config/revisions` | 发布历史摘要 |
| `POST` | `/admin/v1/config/revisions/{id}/activate` | 激活或回滚 |

认证头：

```text
X-Buibui-Timestamp
X-Buibui-Nonce
X-Buibui-Proof
```

客户端 `sign()` 会把以下内容放入 AES-GCM 声明：

- 协议版本
- 时间戳
- Nonce
- HTTP method
- path
- query
- body SHA-256

服务端在 `core/adminapi/auth.go` 校验时间窗、AEAD、声明字段和 Nonce 重放。

保存候选使用 `If-Match: "<work revision>"`，激活和回滚使用 `If-Match: "<active revision>"`。页面必须在保存时携带刚才读取到的 work revision。

## 9. Secret 数据流

普通值和 Secret 分开提交：

```json
{
  "value": {},
  "secrets": {
    "providers.openai.api_key": "new-secret"
  },
  "clear_secrets": [],
  "note": "本次修改"
}
```

规则：

1. `value` 不包含 Secret 明文。
2. `secrets` 只写不读。
3. `clear_secrets` 显式删除已有 Secret。
4. 读取接口返回 `configuredSecrets` 路径，不返回值。
5. 客户端页面只能用“已配置 / 未配置”和输入新值的方式工作。

新增 Secret 字段时必须同时处理：

- API DTO 里的字段。
- Store 的 `ConfiguredSecrets`。
- 保存时 `secrets` 路径。
- 清空时 `clear_secrets` 路径。
- 对应 headless 测试。

## 10. 新增或修改一个页面的步骤

1. 在 `internal/state/store.go` 增加 `Page` 常量和页面状态结构。
2. 新建或扩展 `internal/state/xxx_store.go`，实现：
   - `XxxLoaded`
   - `BeginXxxLoad`
   - `FinishXxx`
   - 选择、编辑、丢弃草稿
   - `BeginXxxAction`
   - `FinishXxxSave`
   - `FinishXxxActivate`
   - `FailXxxAction`
3. 在 `internal/views/xxx_view.go` 写页面 view，不直接发请求。
4. 在 `views.Actions` 暴露新页面的动作和列表状态。
5. 在 `main.go` 的 `view()`、`setPage()` 增加接线和懒加载。
6. 在 `main.go` 增加 `reloadXxx`、`saveXxx`、`activateXxx`。
7. 在 `internal/api/client.go` 增加读取、保存、激活方法。
8. 在 `main_test.go` 加 headless 交互测试。
9. 如涉及新 REST 调用，在 `internal/api/client_test.go` 加请求签名和响应测试。
10. 在本文档的“页面总览”和“页面细节”补一行。

## 11. 测试与验证

测试文件：

| 文件 | 覆盖内容 |
| --- | --- |
| `main_test.go` | 概览、Sidebar、Agent、Provider、MCP、Channel、运行参数、连接设置、布局 |
| `history_test.go` | 发布历史、回滚确认、失败保留 active |
| `internal/api/client_test.go` | 签名请求、结构化错误、模块读取、Secret 提交 |
| `e2e_test.go` | 隔离 SQLite + 管理 API + headless MyGo 页面 + 重启 |

常用命令：

```bash
cd cmd/app
go test -count=1 ./...
go vet ./...
go tool mygo build -skip-dmg
```

E2E 需要监听本地随机端口；在受限沙箱里可能被拒绝，应在正常开发机或 CI 中运行。

## 12. 常见修改点与陷阱

### 12.1 Agent 页面在 shell.go

Agent 是唯一没有独立 view 文件的模块。改 Agent UI 时不要只找 `agent_view.go`。

### 12.2 不要用旧页面保存回滚后的配置

发布历史回滚会清空其他模块状态。这样用户下次进入模块时会重新读取 active revision，而不是保存旧内容。

### 12.3 保存不等于生效

保存只生成候选 revision。必须再激活；只有数字分身开关、会话绑定和用户映射会立即生效，其余配置仍需重启业务服务。

### 12.4 active 与 running 不是一回事

- active：数据库当前指向的 revision。
- running：上一次完整生效的 revision。热更新只更新其中的热字段，不改变重启域配置。

两者不一致时显示“待重启”。

### 12.5 work、active、running 三者关系

- work：当前模块字段表组成的候选版本。
- active：已激活的完整发布件。
- running：业务服务启动时加载的版本。

保存候选后 work 前进，active 和 running 不变；激活后 active 前进，字段表被目标 revision 覆盖；重启后 running 追上 active。

### 12.6 Secret 输入框不是普通文本

读取时拿不到明文。不要试图在编辑时回填原 Secret；只显示“已配置”，让用户输入新值或保留。

### 12.7 MyGo view 不能做阻塞 IO

所有 HTTP 请求都在 `main.go` 的 goroutine 中执行，完成后通过 Store 提交并 `Invalidate()`。

### 12.8 连接设置不是账号登录

`admin_auth_key` 是部署时分发的派生密钥，不是用户名密码。应用没有 Session、Cookie 或登录页。

### 12.9 IDE 环境变量不能写 shell 表达式

GoLand 环境变量中输入 `$(cat ...)` 不会执行，表现为 Base64 错误。见迁移手册的 IDE 章节。

