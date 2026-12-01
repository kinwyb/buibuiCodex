# 将运行配置迁入数据库，由 MyGo 原生管理端通过加密认证发布

Author(s): Codex, project maintainers  
Last updated: 2026-11-30  
Discussion at: 当前配置管理方案评审  
Status: Under review

配套文档：

- [生产迁移手册](./config-production-migration.md)
- [管理端功能与代码导读](./config-admin-app-guide.md)

## Abstract / 摘要

我们决定把 Agent、Provider、MCP、Channel、WebSocket 业务参数等运行配置迁入数据库，并通过独立 REST 管理面读写。数据库保存不可变完整配置快照，使用“版本 + 激活指针”发布；业务服务重启后完整加载 active revision，少量热更新字段在激活时即时下发。

管理端是独立的 MyGo 原生 Go 应用，使用 `package ui` 在 GPU 上绘制，不包含 HTML、JavaScript、WebView、React、Ant Design 或浏览器构建链。原生应用通过标准 `net/http` 调用 `/admin/v1/*`。

管理端不建立账号、密码、登录页、Session 或 Cookie。客户端使用由现有配置加密根密钥派生的认证子密钥，为每个请求生成 AES-GCM 认证信封。服务端解密并校验时间戳、Nonce、方法、路径和请求体哈希，验证请求确实由持有派生密钥的客户端发出。

管理操作只生成或激活配置版本。绝大多数配置仍只在业务服务重启后生效；只有显式列入热更新边界的字段会在激活时立即下发。

## Background / 背景与动机

当前配置集中在 `buibui.json`。它同时包含数据库连接、workspace、日志、Agent、Provider、MCP、Channel 和 WebSocket 参数。随着能力增加，文件已经很难校验、审计和回滚。

启动流程先读取文件，再根据文件中的数据库配置连接数据库，见 `main.go`。因此数据库不能成为唯一配置来源；否则服务在连接数据库之前无法知道数据库地址。

配置消费集中在启动阶段：

- Agent 在 `core.Manager.InitFromConfig` 中创建工作区和 Agent 实例。
- Channel 在 `channel.Manager.InitializeFromConfig` 中通过工厂创建。
- WebSocket 的端口、路径和文件接口在 `Start` 中确定。

这些对象都有独立生命周期，不适合在一份配置保存后全部原地替换。

仓库里已有 `core/config.Manager`，但它没有调用方，只检查输入是不是合法 JSON，没有类型校验、引用校验、版本管理、Secret 保护和审计。

我们需要解决四件事：

1. 把运行配置从文件迁入数据库。
2. 让配置修改可校验、可激活、可回滚。
3. 为各配置域提供独立管理界面。
4. 用无账号密码的方式认证原生管理端。

## Goals / 目标

- 运行配置以数据库为唯一来源。
- `buibui.json` 只保留 bootstrap 配置。
- 配置保存为完整、加密、不可变 revision。
- 管理端按 Agent、Provider、MCP、Channel、运行参数和发布历史分模块。
- 管理端使用 MyGo 原生 UI，不依赖浏览器和 Web 前端工具链。
- 管理端通过 REST 访问服务端，不直接连接数据库。
- 不建立账号、密码、Session、Cookie 或登录页。
- 使用现有加密体系派生认证子密钥，并生成请求认证信封。
- Secret 不以明文落库，也不通过查询接口返回明文。
- 默认通过重启生效；仅数字分身开关、会话绑定和用户映射支持热更新。
- 迁移期支持文件配置回退。

## Non-Goals / 非目标

- 除数字分身开关、会话绑定和用户映射外，其他运行配置不做热更新。
- 不实现账号体系、角色权限矩阵或用户管理。
- 不实现浏览器管理前端。
- 不把管理 API 注册到普通用户 WebSocket 协议。
- 不把 Agent、Provider、MCP、Channel 拆成独立发布表。
- 不提供按 Secret 字段独立查询。
- 不支持数据库模式下通过 `SIGHUP` 热加载配置。
- 不实现多租户配置隔离。

## Design / 设计

### 系统边界

```text
cmd/app
MyGo 原生 Go 应用
        │
        │ HTTPS + AES-GCM 认证信封
        ▼
adminapi.Server  127.0.0.1:9091
        │
        │ ConfigService
        ▼
config_* 模块字段表 + config_work
        │
        │ 组装、校验、发布
        ▼
config_revision + config_active + config_audit
        ▼
数据库


业务服务启动
        │
        ├── 读取 bootstrap
        ├── 连接数据库
        ├── 读取 config_active
        ├── 解密、校验、填充默认值
        └── 初始化 Agent / Channel / WebSocket
```

管理 REST 使用独立 `http.Server` 和独立端口。它不挂到 `core/ws/server.Server` 的 mux 上，也不注册 WS 命令。

### 配置分为 bootstrap 和 runtime 两部分

`buibui.json` 最终只保留 bootstrap 配置：

```json
{
  "database": {
    "username": "buibui",
    "password": "******",
    "server": "127.0.0.1:3306",
    "database": "buibui"
  },
  "workspace": "/srv/buibui/workspace",
  "log": {
    "level": "info",
    "file": "/var/log/buibui/buibui.log",
    "max_size": 100,
    "max_backups": 7,
    "compress": true
  },
  "admin_api": {
    "enabled": true,
    "host": "127.0.0.1",
    "port": 9091
  },
  "runtime_config_source": "db"
}
```

bootstrap 字段继续由文件或环境变量提供：

| 配置 | 原因 |
| --- | --- |
| `database` | 连接数据库之前无法从数据库读取 |
| `workspace` | 决定 SQLite 路径、Agent 工作区和技能目录 |
| `log` | 数据库连接失败时仍然需要日志 |
| `admin_api` | 管理监听地址不能依赖管理服务自身 |
| `BUIBUI_CONFIG_KEY` | 配置 payload 加密根密钥，只由服务端持有 |

其余内容进入 runtime 配置：

```text
providers
provider
agent
agents
mcp
docker_image
channels
websocket
delegation
mcp_server
```

`runtime_config_source` 是迁移期开关：

- `file`：继续从旧版 `buibui.json` 加载完整配置，保持现有行为。
- `db`：只读取 bootstrap 字段，运行配置从 `config_active` 加载。

### 模块数据按字段拆表，发布件保存完整快照

配置数据按业务模块和字段拆表，便于直接比较数据库内容。非敏感字段使用普通列；Secret 字段使用独立密文列。发布时从这些表组装完整 runtime，校验后写入不可变 revision。

核心模块表：

```text
config_agents                  Agent 主字段
config_agent_mcps              Agent 选择的 MCP
config_agent_mcp_overrides     Agent 级 MCP 覆盖
config_providers               Provider 字段
config_mcps                    MCP 主字段
config_mcp_args/envs/headers   MCP 参数、环境变量、Header
config_channel_telegram        Telegram 主配置
config_channel_whatsapp        WhatsApp 主配置
config_channel_feishu          飞书主配置
config_channel_cli             CLI 主配置
config_channel_wxcom           企业微信通道开关
config_channel_accounts        通用多账号
config_channel_allowed_ids     Channel 白名单
config_wxcom_accounts          企业微信账号
config_wxcom_allowed_ids       企业微信账号白名单
config_wxcom_digital_twin      企业微信数字分身
config_thread_bindings         会话绑定
config_websocket               WebSocket 字段
config_page_router             Page Router 字段
config_delegation              数字分身总开关
config_mcp_server              MCP Server 字段
config_runtime                 Docker 等运行字段
config_work                    当前工作 revision
```

发布件仍然使用三张版本表：

```text
config_revision
  id              bigint primary key auto increment
  schema_version  int not null
  payload         blob not null
  checksum        varchar(64) not null
  note            varchar(512)
  created_by      varchar(128) not null
  created_at      datetime not null

config_active
  id              tinyint primary key
  revision_id     bigint not null
  activated_by    varchar(128) not null
  activated_at    datetime not null

config_audit
  id                    bigint primary key auto increment
  action                varchar(32) not null
  revision_id           bigint not null
  previous_revision_id  bigint
  actor                 varchar(128) not null
  note                  varchar(512)
  created_at            datetime not null
```

`config_revision.id` 同时作为对外版本号。`payload` 是完整 runtime 配置的密文，用于历史、激活和回滚；模块字段表用于直接查看、查询和比较当前工作配置。`created_by` 和 `actor` 在没有账号体系时固定记录为 `admin-key`。

### 模块接口更新字段表并生成完整发布件

原生管理端每个模块读取和提交自己的配置域：

```text
GET /admin/v1/config/agents
PUT /admin/v1/config/agents

GET /admin/v1/config/providers
PUT /admin/v1/config/providers

GET /admin/v1/config/mcp
PUT /admin/v1/config/mcp

GET /admin/v1/config/channels
PUT /admin/v1/config/channels

GET /admin/v1/config/runtime
PUT /admin/v1/config/runtime
```

模块保存流程：

```text
读取 config_work 和全部模块字段表
→ 组装当前工作 runtime
→ 替换目标模块
→ 对完整配置执行类型和引用校验
→ 在同一事务中写回全部模块字段表
→ 生成新的完整 revision
→ config_work 指向候选 revision
→ 等待管理员激活
```

模块与字段的映射：

| Module | Runtime 字段 |
| --- | --- |
| `agents` | `agents`、`agent` |
| `providers` | `providers`、`provider` |
| `mcp` | `mcp` |
| `channels` | `channels` |
| `runtime` | WebSocket、Delegation、MCP Server、Docker Image |

### 配置生命周期只有保存、激活和重启三步

```text
原生管理端读取 work revision 42
        │
        ▼
提交一个模块的完整内容
        │ If-Match: "42"
        ▼
服务端组装并校验完整配置
        │
        ▼
字段表写回，插入不可变 revision 43，但仍未激活
        │
        ▼
管理员显式激活 revision 43
        │
        ▼
目标 revision 写回全部字段表，config_active 从 42 切换到 43
        │
        ▼
原生管理端显示 pending_restart
        │
        ▼
重启业务服务
        │
        ▼
running revision 从 42 变成 43
```

保存不会自动激活。模块保存使用 work revision 做 `If-Match`，同一个工作版本只能串行产生一个候选；激活和回滚使用 active revision 做 `If-Match`。激活或回滚在一个事务中把目标 revision 的完整配置写回全部模块字段表，再切换 `config_active`。

### 热更新边界

激活时先比较“除热更新字段外的配置指纹”。指纹一致时，本次只有热更新字段发生变化，业务服务不需要重启；指纹不一致时，热更新字段仍立即下发，但其他字段继续等待重启。

热更新字段：

- `delegation.enabled`
- `channels.thread_bindings`
- `channels.wxcom.accounts.*.digital_twin`
- `user_mappings` 派生出的企业微信分身用户映射和 MCP 用户映射

其他字段，包括 Agent、Provider、MCP 客户端、Channel 凭证与账号开关、WebSocket 监听参数、MCP Server 监听参数和 bootstrap，仍属于重启域。

激活响应通过 `applyMode` 区分：

- `hot`：只有热更新字段变化，已立即生效。
- `hot_restart`：热更新字段已下发，但还有其他字段需要重启。
- `restart`：没有可热更新变化，或未注入热应用入口，等待重启。

### 配置 payload 继续使用 AES-256-GCM 加密

配置中包含 Provider API Key、企业微信 Secret、飞书 Secret、MCP Header、Page Router API Key 和 MCP Server Client Secret。

加密要求：

- 算法：AES-256-GCM。
- 根密钥：环境变量 `BUIBUI_CONFIG_KEY`，base64 编码的 32 字节随机密钥。
- 每次保存生成新的 12 字节 nonce。
- 存储格式：`v1:<base64(nonce || ciphertext)>`。
- 密钥缺失：`runtime_config_source=db` 时服务启动失败。

整份 payload 加密解决数据库落库安全问题。REST 查询仍然必须脱敏。

### 管理端认证使用从现有密钥派生的认证子密钥

我们不建立账号、密码或登录页。认证依靠客户端持有派生密钥，服务端能用同一派生密钥验证请求。

服务端启动时从配置根密钥派生认证子密钥：

```text
adminAuthKey = HKDF-SHA256(
    ikm  = BUIBUI_CONFIG_KEY,
    salt = "buibui-config-v1",
    info = "admin-api-auth"
)
```

`BUIBUI_CONFIG_KEY` 只留在服务端。部署时把派生出的 `adminAuthKey` 写入原生管理端本地配置文件，客户端拿不到根密钥，无法解密数据库中的配置 payload。

每个请求生成一个随机 Nonce，并构造认证声明：

```json
{
  "v": 1,
  "timestamp": 1790000000,
  "nonce": "base64-16-bytes",
  "method": "PUT",
  "path": "/admin/v1/config/agents",
  "query": "",
  "bodySha256": "hex-sha256"
}
```

客户端使用 `adminAuthKey` 和 Nonce 执行 AES-256-GCM 加密，并发送：

```text
X-Buibui-Timestamp: 1790000000
X-Buibui-Nonce: <base64 nonce>
X-Buibui-Proof: <base64 ciphertext>
```

服务端校验：

1. 时间戳在服务端时钟前后 60 秒内。
2. Nonce 未在最近 120 秒内使用。
3. AES-GCM 认证标签有效。
4. 解密声明中的 method、path、query 和 bodySha256 与当前请求完全一致。
5. 版本字段等于当前支持的认证协议版本。

任意一项失败返回 `401 admin_auth_failed`。Nonce 重放返回 `401 admin_auth_replayed`。

该认证方式没有账号和登录态，但客户端仍然持有一个密钥。密钥不是可猜测的随机请求，而是控制管理 API 访问的部署凭证。

### 原生管理端不嵌入配置根密钥

MyGo 原生应用通过独立配置文件获得：

```json
{
  "base_url": "https://buibui-admin.example.com",
  "admin_auth_key": "<base64 derived key>"
}
```

该文件位于应用用户数据目录，权限要求 `0600`。它不打进 MyGo 二进制，也不通过源码提交。部署时由管理员单独分发；轮换时同时替换服务端根密钥派生结果和客户端配置。

原生应用左下角提供“连接设置”，可创建或修改 `base_url` 和 `admin_auth_key`。已保存的认证密钥不会回显；只修改地址时密钥留空即可沿用原值。保存成功后写回同一文件并重新加载当前页面。

第一版没有账号身份，因此审计 actor 固定为 `admin-key`。如果以后需要区分多个管理端，可以增加多个派生密钥和 `keyId`，但仍不需要账号体系。

### Secret 输入只写不读

配置整份加密不等于 REST 可以返回 Secret。模块保存请求把 Secret 修改与普通配置分开：

```json
{
  "value": {
    "providers": {}
  },
  "secrets": {
    "providers.openai.api_key": "sk-new-value"
  },
  "clear_secrets": [],
  "note": "更新供应商模型"
}
```

规则：

- `secrets` 中的路径写入新值。
- `clear_secrets` 中的路径清空。
- 两边都没有出现的 Secret 从 `If-Match` 指向的版本继承。
- `GET` 只返回 `configuredSecrets` 路径列表，不返回值。

敏感路径使用显式清单维护，至少覆盖：

- `providers.*.api_key`
- `mcp.*.auth`
- `mcp.*.env.*`
- `mcp.*.http_headers.*`
- `agents.*.mcp_provider.*.auth`
- `agents.*.mcp_provider.*.env.*`
- `agents.*.mcp_provider.*.http_headers.*`
- `channels.wxcom.accounts.*.secret`
- `channels.telegram.token`
- `channels.telegram.accounts.*.token`
- `channels.whatsapp.bridge_url`
- `channels.whatsapp.accounts.*.bridge_url`
- `channels.whatsapp.accounts.*.token`
- `channels.feishu.app_secret`
- `channels.feishu.encrypt_key`
- `channels.feishu.verification_token`
- `channels.feishu.accounts.*.token`
- `channels.feishu.accounts.*.app_secret`
- `channels.feishu.accounts.*.encrypt_key`
- `channels.feishu.accounts.*.verification_token`
- `websocket.page_router.api_key`
- `mcp_server.clientSecret`

### 校验只在配置边界执行一次

保存、激活和启动共用同一个完整校验函数：

```text
语法层
  JSON 可解析
  不允许未知字段

类型层
  Config 可反序列化
  schema_version 在支持范围内
  端口、超时、文件大小等数值合法

引用层
  Agent 名称唯一
  Agent provider 可解析
  Agent model 或 provider.default_model 存在
  Agent 引用的 MCP 存在
  Channel default_agent 存在
  Thread Binding target_agent 和 target_channel 存在
  ManagerConfig.ResolveAgentConfig 可完整 dry-run
```

通过校验后，Agent、Channel 和 WS 只消费已填充默认值的强类型配置，不在内部重复判断字段是否存在。

### REST API 使用资源版本而不是命令接口

管理服务监听独立地址，建议默认只绑定 `127.0.0.1`，由反向代理提供 TLS。原生管理端不使用浏览器，因此不配置 CORS，也不使用 Cookie。

通用请求头：

```text
X-Buibui-Timestamp: <unix seconds>
X-Buibui-Nonce: <base64 nonce>
X-Buibui-Proof: <base64 AES-GCM ciphertext>
Content-Type: application/json
If-Match: "<active revision>"
```

接口：

| Method | Path | 说明 |
| --- | --- | --- |
| `GET` | `/admin/v1/health` | 服务存活检查 |
| `GET` | `/admin/v1/config` | 返回 active revision 的完整脱敏配置 |
| `GET` | `/admin/v1/config/{module}` | 返回指定模块的脱敏配置 |
| `PUT` | `/admin/v1/config/{module}` | 合并模块并生成候选 revision |
| `POST` | `/admin/v1/config/validate` | 只校验完整配置，不落库 |
| `GET` | `/admin/v1/config/revisions` | 返回版本摘要 |
| `GET` | `/admin/v1/config/revisions/{id}` | 返回指定版本脱敏配置 |
| `POST` | `/admin/v1/config/revisions/{id}/activate` | 激活指定版本 |
| `GET` | `/admin/v1/runtime/config` | 返回运行版本和待重启状态 |

成功响应使用：

```json
{
  "data": {}
}
```

错误响应使用：

```json
{
  "error": {
    "code": "config_invalid",
    "message": "配置校验失败",
    "fields": []
  }
}
```

`GET /admin/v1/config` 返回 `ETag: "<revision>"` 和 `Cache-Control: no-store`。

模块保存返回新 revision，但不会自动激活：

```json
{
  "data": {
    "revision": 43,
    "activeRevision": 42,
    "pendingRestart": false
  }
}
```

激活后返回：

```json
{
  "data": {
    "activeRevision": 43,
    "runningRevision": 43,
    "pendingRestart": false,
    "hotApplied": true,
    "applyMode": "hot"
  }
}
```

如果同一版本还包含重启域字段，`pendingRestart` 为 `true`，`applyMode` 为 `hot_restart`，`runningRevision` 保持上一次完整生效的版本。

### MyGo 原生管理端按配置域拆分页面

管理端是独立 Go module，使用 MyGo 原生 UI。它不包含 WebView、HTML、JavaScript、前端构建和浏览器路由。

```text
┌──────────────────────────────────────────────────────────────┐
│ 配置管理         active v43 / running v42     保存修订  激活 │
├──────────────┬───────────────────────────────────────────────┤
│ 概览          │ 页面标题                         主要操作     │
│ Agent         │                                               │
│ Provider      │ Table + 右侧 Inspector                        │
│ MCP           │                                               │
│ Channel       │                                               │
│ 运行参数      │                                               │
│ 发布历史      │                                               │
└──────────────┴───────────────────────────────────────────────┘
```

模块职责：

| Module | 主要内容 |
| --- | --- |
| 概览 | 运行版本、激活版本、待重启状态、实体数量 |
| Agent | 默认 Agent、模型、Provider、MCP、Docker 镜像、记忆开关 |
| Provider | 供应商类型、API Base URL、默认模型、Secret 状态 |
| MCP | stdio/HTTP、命令、参数、环境变量、Header、Auth |
| Channel | 企业微信、飞书、Telegram、WhatsApp、CLI、Thread Binding |
| 运行参数 | WebSocket、Page Router、Delegation、MCP Server |
| 发布历史 | revision、创建时间、备注、激活和回滚 |

MyGo 原生 UI 映射：

| 需求 | 原生控件 |
| --- | --- |
| 模块导航 | `Sidebar` |
| 实体列表 | `Table` |
| 新增、编辑 | `SplitView` 右侧 Inspector 或 `Dialog` |
| 发布栏 | `Toolbar` |
| 渠道切换 | `Tabs` 或 `SegmentedControl` |
| 配置表单 | `Form`、Text input、Select、Switch、Number input |
| 保存备注 | `Dialog` |
| 激活确认 | `Alert dialog` |
| 成功和失败反馈 | `Toast` 与界面内状态区 |

原生界面保留企业后台的紧凑信息结构，但不模拟 Ant Design 组件。视觉样式使用 MyGo 主题、间距和原生控件行为。

前端状态模型：

```text
AppState
├── currentPage
├── config
├── activeRevision
├── runningRevision
├── dirty
├── saving
├── candidateRevision
└── auth/client errors
```

MyGo 的 view 是状态函数，每帧重建。REST 请求放在 goroutine 中执行，通过锁保护共享状态，完成后触发下一帧重绘。慢请求不能阻塞主线程。

开发命令：

```bash
go tool mygo dev
go tool mygo build
```

### 原生客户端启动流程

```text
1. 读取 MyGo 用户数据目录下的 admin-client.json；缺失时可在“连接设置”中创建
2. 校验 base_url 和 admin_auth_key
3. 创建原生窗口和 Sidebar
4. 请求 GET /admin/v1/config 与 runtime/config
5. 渲染概览和模块列表
6. 请求失败时显示错误状态并允许重试
```

没有登录页。客户端配置缺失或认证失败时显示部署配置错误，并在左下角“连接设置”中编辑 REST 地址与认证密钥，不提供用户名密码输入。

### 启动流程在配置加载前不创建业务对象

```text
1. 读取 bootstrap
2. 初始化日志
3. 连接数据库并创建 Data
4. 创建 ConfigService 和管理 REST Server
5. 根据 runtime_config_source 加载 runtime 配置
6. 解密、校验并填充默认值
7. 初始化 Manager、MCP、WS 和 Channel
8. 记录 runningRevision
9. 对外报告 pendingRestart
```

启动加载失败时，进程记录明确错误并退出。数据库模式失效时，可把 `runtime_config_source` 改回 `file` 并重启。

### 模块和文件边界

```text
core/config/
├── bootstrap.go          [NEW: bootstrap 文件和监听配置]
├── config.go             [MODIFY: runtime 配置]
├── validate.go           [NEW: 默认值和完整校验]
├── secrets.go            [NEW: payload 加密、脱敏和 Secret 合并]
├── auth.go               [NEW: HKDF 派生密钥和认证信封]
├── service.go            [NEW: 模块合并、保存、激活和加载]
├── dto.go                [NEW: REST 输入输出 DTO]
└── manager.go            [DELETE: 未使用的文件配置管理器]

core/db/
├── config.go             [NEW: revision、active、audit 的 GORM 存储]
└── db.go                 [MODIFY: Data.Config() 初始化]

core/adminapi/
├── server.go             [NEW: 独立 http.Server]
├── auth.go               [NEW: Nonce、时间窗和认证信封校验]
├── config_handler.go     [NEW: 配置 REST handlers]
├── runtime_handler.go    [NEW: 运行状态 handler]
├── response.go           [NEW: 统一 JSON 和错误]
└── *_test.go             [NEW: httptest 覆盖]

cmd/configctl/
└── main.go               [NEW: import、validate、activate、export、derive-auth-key]

cmd/app/
├── main.go               [NEW: MyGo 应用入口]
├── mygo.json             [NEW: 原生应用元数据]
├── resources/icon.png    [NEW: 应用图标]
├── internal/state/       [NEW: 页面、配置和发布状态]
├── internal/api/         [NEW: REST 客户端和认证信封]
├── internal/views/       [NEW: 侧栏、表格、Inspector、Dialog、Toast]
└── internal/pages/       [NEW: 七个配置模块]
```

`core/adminapi` 不能导入 `core/ws`。`cmd/app` 是独立 Go module，只依赖 REST DTO 和 MyGo，不依赖服务端内部包。

## Rationale / 理由与取舍

### 字段表和完整快照同时保留

只存一份完整加密 payload 无法直接比较 Agent 模型、Provider 地址、MCP 命令等字段，排查业务问题时必须先把整段密文解出来。只存模块字段表又会让跨模块引用校验、原子激活和历史回滚分散到多张表。

因此当前方案把职责拆开：

- 模块字段表：可读、可查询、可直接比较当前工作配置。
- Secret 密文列：只保护敏感值，不把整张配置表变成密文。
- `config_revision`：不可变发布件，用于激活和回滚。
- `config_active`：运行时版本指针。
- `config_work`：当前工作版本，用于串行保存。

字段表解决可读性，完整快照解决一致性，两者同时保留。

### 我们选择 MyGo 原生应用，因为它符合当前工具型后台场景

配置管理是高频表单、表格和状态操作，不需要复杂 CSS、富文档或 WebGL。MyGo 原生 UI 可以直接用 Go 写页面，单文件打包，启动快，也不需要维护 Node 和 Web 构建链。

我们不选择 React + Ant Design Web 前端，因为当前需求不需要浏览器能力，还要额外承担前端依赖、CORS、前端测试和发布流程。

### 我们不建立账号体系，因为需求只要求控制管理面访问

账号、密码、Session 和 RBAC 会引入用户表、密码策略、找回流程和会话失效，明显超出配置管理需求。

我们选择派生认证子密钥和 AES-GCM 认证信封。客户端仍然持有密钥，但不需要用户输入账号密码。服务端可以撤销或轮换客户端配置。

### 我们不把配置根密钥交给原生客户端

根密钥可以解密数据库中的完整配置和全部 Secret。把根密钥打进客户端二进制或配置文件，会让管理的脱敏边界失效。

我们使用 HKDF 派生只用于请求认证的子密钥。客户端拿到子密钥只能生成认证信封，不能解密配置 payload。

### 我们不用客户端随机字符串加明文比较作为认证

客户端自行生成的随机字符串如果不绑定共享密钥，任何人都可以生成一组新的明文和密文。

认证信封把随机 Nonce、时间戳、HTTP 方法、路径、查询参数和请求体哈希一起放进 AEAD。服务端验证的是“持有派生密钥的客户端确实签署了当前请求”，而不是“某个随机字符串看起来一致”。

### 我们不保留浏览器 CORS

原生 Go 客户端不是浏览器，不发送 Origin，也不执行 CORS 预检。管理 API 的安全边界由 TLS、认证信封、时间窗和 Nonce 防重放控制。

## Compatibility / 兼容性

本方案对现有 WS 协议和普通用户行为是增量改动。Agent、Channel 和 WebSocket 构造函数继续接收同一个 runtime `Config`。

迁移路径：

1. 新增 bootstrap 解析、数据库表和管理服务，`runtime_config_source` 默认 `file`。
2. 使用 `configctl import` 导入现有 `buibui.json`。
3. 激活导入 revision，业务服务仍以 `file` 模式运行。
4. 切换 `runtime_config_source=db` 并重启验证。
5. 部署 MyGo 原生管理端和派生认证密钥。
6. 观察一个发布周期后移除 bootstrap 中的 runtime 字段兼容读取。

如果数据库模式上线失败，把 `runtime_config_source` 改回 `file` 并重启即可恢复旧行为。

数据库模式启用后，`SIGHUP` 不再读取文件更新企业微信数字分身开关。所有配置统一通过 REST 发布并重启。

## Implementation / 实现与过渡

### 阶段一：拆分 bootstrap 并建立校验边界

- 新增 `BootstrapConfig`。
- 把 database、workspace 和初始化日志字段迁到 bootstrap。
- 新增 `ValidateRuntime`。
- 增加 `runtime_config_source=file|db`，默认 `file`。
- 保持现有业务初始化调用不变。

### 阶段二：实现完整快照、加密和导入

- 新增 revision、active 和 audit 存储。
- 实现 payload AES-256-GCM 加解密。
- 实现 Secret 路径提取、继承、清空和脱敏。
- 新增 `configctl validate/import/activate/export`。
- 实现 `derive-auth-key`，用于生成客户端认证子密钥。

### 阶段三：实现数据库模式启动

- 从 active revision 解密并加载 runtime 配置。
- 记录 running revision。
- 支持 file 模式回退。
- 启动失败返回明确错误。

### 阶段四：实现认证信封和独立管理 REST

- 实现 HKDF 派生 `adminAuthKey`。
- 实现时间窗、Nonce 防重放、AES-GCM 信封和请求绑定校验。
- 实现模块配置读取、保存、校验、激活和运行状态接口。
- 实现 `If-Match` 并发控制。

### 阶段五：实现 MyGo 原生管理端

- 新建 `cmd/app` 独立 Go module。
- 使用 `go tool mygo dev` 和 `go tool mygo build`。
- 建立 Sidebar、Toolbar、Table、SplitView Inspector 和 Dialog。
- 完成概览、Agent、Provider、MCP、Channel、运行参数和发布历史。
- 完成 REST 客户端、认证信封生成、共享状态锁和异步加载。
- 不引入 WebView、前端构建、CORS 或浏览器依赖。

### 阶段六：切换并移除旧路径

- 生产切换 `runtime_config_source=db`。
- 删除未使用的 `core/config.Manager`。
- 移除数据库模式下的 `SIGHUP` 文件重载。
- 更新部署文档、密钥分发说明和回退流程。
- 一个发布周期后删除 bootstrap 中的 runtime 字段兼容读取。

## Error Model / 错误模型

| HTTP | code | 场景 |
| --- | --- | --- |
| `401` | `admin_auth_failed` | 认证信封缺失、解密失败、请求不匹配或时间过期 |
| `401` | `admin_auth_replayed` | Nonce 已在防重放窗口内使用 |
| `404` | `revision_not_found` | 指定 revision 不存在 |
| `409` | `config_version_conflict` | `If-Match` 与 active revision 不一致 |
| `422` | `config_invalid` | 类型、字段、引用或启动校验失败 |
| `422` | `config_decrypt_failed` | 配置 payload 密文损坏或根密钥不匹配 |
| `500` | `internal` | 数据库或其他未分类错误 |

日志只记录 revision、错误类型、字段路径和来源 IP，不记录认证密钥、Secret、完整配置或原始请求体。

## Test Plan / 测试计划

单元测试：

- bootstrap 加载和缺字段失败。
- runtime 默认值填充和跨模块引用校验。
- Secret 路径提取、继承、覆盖、清空和脱敏。
- payload AES-GCM 加解密。
- HKDF 派生密钥稳定性。
- 认证信封正确签名、错误密钥、路径不匹配、body 哈希不匹配、时间过期和 Nonce 重放。
- revision 创建、激活、回滚和审计。
- `If-Match` 并发冲突。
- 模块字段表保存可读业务字段，Secret 列只保存密文。
- 保存模块时字段表与候选 revision 同事务写入。
- 激活和回滚用目标 revision 覆盖全部字段表。
- work revision 串行化并发保存。

HTTP 测试：

- 有效认证信封可以读取配置。
- 缺失、伪造、过期或重放信封返回 `401`。
- 模块读取和保存只替换目标模块。
- 保存生成候选 revision 但不自动激活。
- 模块 GET 同时返回 work、active 和 candidate revision。
- 激活后 pendingRestart 状态正确。

MyGo 原生测试：

- view 不需要真实窗口即可渲染。
- 点击 Sidebar 切换模块。
- 编辑 Agent 后 dirty 状态出现。
- 保存备注 Dialog 和激活确认 Dialog 可操作。
- 认证失败和配置错误显示界面状态。
- Sidebar、Table、Inspector 和 Toolbar 在最小窗口尺寸下不重叠。

E2E：

- 启动隔离数据库、管理 API 和测试用原生状态控制器。
- 修改 Agent 模型，生成 revision，激活并重启服务。
- 验证 runningRevision 等于 activeRevision 且新模型被加载。
- 提交不存在的 Provider，验证 `422` 且 active revision 不变。
- 使用错误认证密钥验证请求被拒绝。

## Rollout Checklist / 上线检查

- 生产环境已配置并备份 `BUIBUI_CONFIG_KEY`。
- 已通过 `configctl derive-auth-key` 生成管理端认证子密钥。
- MyGo `admin-client.json` 仅保存在受控用户目录，权限为 `0600`。
- 管理端口只对内网或带 TLS 的反向代理开放。
- 旧 `buibui.json` 已通过 `configctl validate`。
- 导入 revision 已在测试环境以 `db` 模式启动验证。
- 已演练认证密钥轮换、旧 revision 激活和 file 模式回退。
- MyGo 原生应用已完成 macOS、Windows 和 Linux 目标平台构建验证。
