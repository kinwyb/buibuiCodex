# PRD: 数据库化配置管理与 MyGo 原生管理端

**Source:** `docs/design/config-management.md`  
**Status:** Draft  
**Last updated:** 2026-11-30

## 1. Introduction / 产品概述

当前业务配置集中在 `buibui.json`，同时承担数据库连接、workspace、日志、Agent、Provider、MCP、Channel 和 WebSocket 参数等职责。配置文件持续膨胀，修改依赖人工编辑，缺少版本、校验、审计、Secret 保护和可靠回滚。

本产品把运行配置迁入数据库，提供不可变配置版本和显式激活流程。管理员使用独立 MyGo 原生 Go 应用，按 Agent、Provider、MCP、Channel、运行参数和发布历史操作配置，通过独立 REST API 保存修订、激活版本并查看待重启状态。

管理端不建立账号、密码、登录页、Session 或 Cookie。客户端和服务端使用从现有配置加密根密钥派生的认证子密钥，对每个请求生成 AES-GCM 认证信封。服务端解密并校验时间戳、Nonce、方法、路径和请求体哈希。

核心承诺：

- `buibui.json` 最终只保留启动所需 bootstrap 信息。
- 所有运行配置以加密完整快照保存。
- 页面按模块拆分，数据库不需要按模块拆表。
- 管理端使用 MyGo 原生 UI，不包含 WebView、HTML、JavaScript 或前端构建。
- 配置保存后默认等待激活和重启；数字分身开关、会话绑定和用户映射激活后立即生效。
- 管理前端不直接连接数据库。
- Secret 不落明文，不通过查询接口返回明文。

## 2. Goals / 产品目标

- 将 Agent、Provider、MCP、Channel、WebSocket 等运行配置迁移到数据库。
- 每次保存生成不可变 revision，并记录时间和备注。
- 管理员可以基于 active revision 保存候选版本。
- 管理员可以显式激活新版本或历史版本。
- 管理端明确展示 active revision、running revision 和待重启状态。
- 管理端按配置域提供独立模块，避免单一 JSON 文本框。
- 管理端使用 MyGo 原生 UI 和原生控件。
- 使用派生认证子密钥完成无账号密码的 REST 请求认证。
- 认证信封绑定时间戳、Nonce、方法、路径和请求体，防止伪造和简单重放。
- 配置在保存、激活和启动时使用同一套完整校验规则。
- 迁移期支持文件配置回退。

## 3. User Stories / 用户故事

### US-001: 拆分 bootstrap 与 runtime 配置

**Description:** 作为系统维护者，我希望启动配置和运行配置分离，以便数据库成为运行配置来源，同时保留文件引导信息。

**Acceptance Criteria:**

- [ ] `buibui.json` 可继续提供 database、workspace、log、admin_api 和 runtime_config_source。
- [ ] `runtime_config_source=file` 时，现有完整配置文件仍可启动服务。
- [ ] `runtime_config_source=db` 时，运行配置不从文件业务字段读取。
- [ ] 无效 Agent、Provider、MCP 或 Channel 引用在业务对象创建前失败。
- [ ] 启动错误包含可定位字段路径，不打印完整配置和 Secret。
- [ ] Go build、相关 Go 测试和 `go vet` 通过。

### US-002: 保存加密的不可变配置版本

**Description:** 作为管理员，我希望每次保存形成独立配置版本，以便审计和回滚。

**Acceptance Criteria:**

- [ ] 数据库保存 revision、active revision 和审计记录。
- [ ] 新 revision 一旦创建，管理 API 无法原地修改其配置内容。
- [ ] revision 的完整配置 payload 使用 AES-256-GCM 加密。
- [ ] `BUIBUI_CONFIG_KEY` 缺失时，数据库模式启动失败。
- [ ] 数据库中的 payload 不包含可读 API Key、Bot Secret 或 Client Secret。
- [ ] 保存 revision 和激活 revision 分别使用事务。
- [ ] 相关 Go 测试通过。

### US-003: 导入现有配置文件

**Description:** 作为系统维护者，我希望把现有 `buibui.json` 导入为配置版本，以便安全迁移。

**Acceptance Criteria:**

- [ ] `configctl validate --file buibui.json` 对合法文件返回成功。
- [ ] `configctl validate` 对缺失必需字段返回字段路径。
- [ ] `configctl import` 创建可加载的加密 revision。
- [ ] `configctl activate` 可激活导入版本。
- [ ] `configctl export` 默认只输出脱敏配置。
- [ ] `configctl derive-auth-key` 输出稳定的管理端认证子密钥。
- [ ] 导入版本与文件版本解析出的 runtime 配置字段等价。
- [ ] 相关 Go 测试通过。

### US-004: 数据库模式启动加载配置

**Description:** 作为系统维护者，我希望业务服务启动时读取 active revision，以便所有实例加载同一份已发布配置。

**Acceptance Criteria:**

- [ ] `runtime_config_source=db` 时，服务读取 `config_active` 指向的 revision。
- [ ] 服务解密、校验并填充默认值后才创建 Agent、Channel 和 WebSocket。
- [ ] 启动日志包含 running revision、schema version 和配置来源。
- [ ] 解密失败、校验失败或 active revision 不存在时，服务退出并返回可定位错误。
- [ ] 切回 `runtime_config_source=file` 并重启后，服务恢复旧文件加载行为。
- [ ] 相关 Go 测试通过。

### US-005: 原生客户端通过派生密钥认证请求

**Description:** 作为系统维护者，我希望管理端无需账号密码即可安全访问 REST，以便避免登录体系。

**Acceptance Criteria:**

- [ ] 服务端从 `BUIBUI_CONFIG_KEY` 使用 HKDF 派生 `adminAuthKey`。
- [ ] 原生客户端配置只包含 base_url 和派生后的 `adminAuthKey`。
- [ ] 每个请求生成随机 12 字节 Nonce、时间戳、方法、路径、查询参数和 body 哈希认证声明。
- [ ] 客户端使用 AES-256-GCM 生成 `X-Buibui-Proof`。
- [ ] 服务端对错误密钥、路径不匹配、body 哈希不匹配和过期时间返回 `401`。
- [ ] 服务端对 120 秒内重复 Nonce 返回 `401 admin_auth_replayed`。
- [ ] 管理 REST 不要求 Cookie、Session 或登录页。
- [ ] 认证信封单元测试和 `httptest` 通过。

### US-006: 提供独立管理 REST 和模块化配置接口

**Description:** 作为管理员，我希望按模块读取和保存配置，以便原生界面独立编辑各配置域。

**Acceptance Criteria:**

- [ ] 管理 REST 使用独立 `http.Server` 和独立端口。
- [ ] 管理 REST 不注册到 WS command registry。
- [ ] 支持读取和保存 agents、providers、mcp、channels、runtime 五个模块。
- [ ] 模块保存只替换目标模块，但服务端校验完整配置。
- [ ] 模块保存生成完整候选 revision，不自动激活。
- [ ] 响应不包含 Secret 明文。
- [ ] API 测试通过。

### US-007: 校验并保存候选配置版本

**Description:** 作为管理员，我希望提交配置时得到完整校验，以便错误配置不会进入数据库。

**Acceptance Criteria:**

- [ ] 保存请求必须携带 `If-Match: "<activeRevision>"`。
- [ ] `If-Match` 不一致时返回 `409 config_version_conflict`。
- [ ] Agent 名称重复、Provider 不存在、MCP 不存在或 Channel 引用不存在时返回 `422 config_invalid`。
- [ ] 校验错误响应包含字段路径和错误说明。
- [ ] Secret 通过 `secrets` 写入，通过 `clear_secrets` 清空。
- [ ] 未提交的 Secret 从 `If-Match` 指向的版本继承。
- [ ] 成功保存返回新 revision，并保持未激活状态。
- [ ] 同一 active revision 可以产生多个候选 revision。
- [ ] API 测试通过。

### US-008: 激活配置并展示待重启状态

**Description:** 作为管理员，我希望显式激活配置版本，以便清楚知道何时需要重启业务服务。

**Acceptance Criteria:**

- [ ] 激活接口必须携带 `If-Match`。
- [ ] 两个管理员基于同一 active revision 并发激活时，只有一个请求成功。
- [ ] 激活前重新执行完整配置校验。
- [ ] 激活成功后 `config_active` 指向目标 revision。
- [ ] 运行状态接口返回 activeRevision、runningRevision 和 pendingRestart。
- [ ] activeRevision 与 runningRevision 不同时，`pendingRestart=true`。
- [ ] 重启业务服务后，runningRevision 等于 activeRevision。
- [ ] API 测试通过。

### US-009: MyGo 原生管理端提供统一导航和发布栏

**Description:** 作为管理员，我希望通过原生 Sidebar 进入不同配置模块，并始终看到版本状态，以便快速切换和发布。

**Acceptance Criteria:**

- [ ] 独立 `cmd/app` Go module 可用 `go tool mygo dev` 启动。
- [ ] `go tool mygo build` 可生成当前平台原生应用。
- [ ] 应用使用 MyGo `package ui`，不包含 WebView、HTML 或 JavaScript。
- [ ] Sidebar 包含概览、Agent、Provider、MCP、Channel、运行参数和发布历史。
- [ ] Toolbar 显示 active revision、running revision、未保存状态和主要发布操作。
- [ ] 有未保存修改时，主操作为保存修订。
- [ ] 保存后有未激活候选版本时，主操作切换为激活 vN。
- [ ] 激活后界面显示待重启。
- [ ] MyGo view 测试、Go test 和 Go vet 通过。
- [ ] 启动原生应用验证桌面窗口布局。

### US-010: 概览页展示配置与运行状态

**Description:** 作为管理员，我希望在概览页查看版本和配置数量，以便快速判断系统是否待重启。

**Acceptance Criteria:**

- [ ] 页面显示 active revision 和 running revision。
- [ ] 页面显示 Agent、Provider、MCP 和已启用 Channel 数量。
- [ ] active 与 running 不一致时显示待重启提示。
- [ ] 点击 Sidebar 模块可进入对应配置页面。
- [ ] 页面使用 MyGo 原生布局、文本和状态控件。
- [ ] view 测试和 Go test 通过。
- [ ] 启动原生应用验证概览页布局。

### US-011: Agent 配置模块

**Description:** 作为管理员，我希望独立管理 Agent 的模型、Provider、MCP 和运行参数，以便调整 Agent 能力。

**Acceptance Criteria:**

- [ ] Agent 列表显示名称、默认状态、Provider、模型、MCP 数量和记忆开关。
- [ ] 默认 Agent 可从现有 Agent 列表中选择。
- [ ] 新增和编辑 Agent 使用右侧 Inspector 或 Dialog。
- [ ] Provider 选项来自当前配置中的 Provider。
- [ ] MCP 选项来自当前配置中的 MCP 定义。
- [ ] 删除 Agent 前显示原生 Alert dialog。
- [ ] 名称、Provider 和模型为空时显示字段校验错误。
- [ ] view 测试和 Go test 通过。
- [ ] 启动原生应用验证新增、编辑、删除和错误提示。

### US-012: Provider 配置模块

**Description:** 作为管理员，我希望独立管理模型供应商和 API Key 状态，以便 Agent 引用正确的模型服务。

**Acceptance Criteria:**

- [ ] Provider 列表显示名称、类型、API Base URL、默认模型和 Secret 状态。
- [ ] 新增和编辑 Provider 使用右侧 Inspector 或 Dialog。
- [ ] API Key 输入不显示现有明文。
- [ ] 已配置 API Key 时显示“已配置”状态。
- [ ] 输入新 API Key 时提交到 `secrets`。
- [ ] 清空 API Key 时提交到 `clear_secrets`。
- [ ] 修改被 Agent 引用的 Provider 名称时，保存阶段返回引用错误。
- [ ] view 测试和 Go test 通过。
- [ ] 启动原生应用验证 Secret 配置、覆盖和清空状态。

### US-013: MCP 配置模块

**Description:** 作为管理员，我希望管理 MCP 的 stdio 和 HTTP 接入方式，以便 Agent 可选择正确工具服务。

**Acceptance Criteria:**

- [ ] MCP 列表显示名称、模式、启用状态、命令或 URL。
- [ ] 新增和编辑 MCP 使用右侧 Inspector 或 Dialog。
- [ ] stdio 模式显示命令、参数和环境变量。
- [ ] HTTP 模式显示 URL 和 Header。
- [ ] 环境变量和 Header 支持增删键值。
- [ ] Auth 输入不显示现有明文。
- [ ] 删除被 Agent 引用的 MCP 时，保存阶段返回引用错误。
- [ ] view 测试和 Go test 通过。
- [ ] 启动原生应用验证两种模式和键值编辑。

### US-014: Channel 配置模块

**Description:** 作为管理员，我希望集中管理企业微信、飞书、Telegram、WhatsApp、CLI 和会话绑定，以便维护外部接入配置。

**Acceptance Criteria:**

- [ ] Channel 页面使用原生 Tabs 或 Segmented control 区分渠道类型。
- [ ] 每个渠道显示启用开关和对应凭证字段。
- [ ] 企业微信账号使用 Table 展示，并通过 Inspector 或 Dialog 编辑。
- [ ] 企业微信账号可配置 Bot ID、Secret、Allowed IDs、默认 Agent 和数字分身开关。
- [ ] 飞书、Telegram 和 WhatsApp 可配置本渠道所需字段。
- [ ] Session Binding 可编辑 Session Key、Target Channel、Target Agent 和 Priority。
- [ ] Channel 默认 Agent 选项来自当前 Agent 配置。
- [ ] view 测试和 Go test 通过。
- [ ] 启动原生应用验证各渠道页面和 Secret 字段。

### US-015: 运行参数模块

**Description:** 作为管理员，我希望集中管理 WebSocket、MCP Server、Delegation 和 Page Router 参数，以便调整运行时行为。

**Acceptance Criteria:**

- [ ] 运行参数页面包含 WebSocket、MCP Server、Delegation 和 Page Router 分组。
- [ ] WebSocket 可配置启用、Host、Port、Path、超时、连接数和文件限制。
- [ ] Delegation 可配置启用状态和 Allowed Channels。
- [ ] Page Router 可配置启用、模型、超时和动作数量限制。
- [ ] MCP Server 可配置名称、端口、Base URL、Issuer、Audience 和 Client Secret。
- [ ] 数字字段使用原生 Number input。
- [ ] view 测试和 Go test 通过。
- [ ] 启动原生应用验证分组、数字控件和 Secret 字段。

### US-016: 发布历史与回滚

**Description:** 作为管理员，我希望查看版本历史并激活旧版本，以便在新配置不可启动时快速回滚。

**Acceptance Criteria:**

- [ ] 发布历史显示 revision、创建时间、备注和 active 状态。
- [ ] 当前 running revision 有独立状态标识。
- [ ] 历史列表不返回 Secret 明文。
- [ ] 激活旧版本前显示原生 Alert dialog。
- [ ] 激活成功后 active revision 更新且 running revision 保持不变。
- [ ] 激活失败时显示服务端错误，不提前修改界面状态。
- [ ] view 测试和 Go test 通过。
- [ ] 启动原生应用验证历史列表、确认框和回滚状态。

### US-017: End-to-end test of native configuration publish and restart flow

**Description:** As a QA engineer, I want an automated end-to-end test covering the native management client, authenticated REST API, database and service restart so that we catch regressions across the whole configuration flow.

**Acceptance Criteria:**

- [ ] Automated test starts an isolated database and management API with a test-derived auth key.
- [ ] Test renders the MyGo Agent view without opening a window.
- [ ] Test edits an Agent model through the native view state and saves a candidate revision.
- [ ] Test generates a valid AES-GCM auth envelope for every REST request.
- [ ] Test activates the candidate revision and asserts `pendingRestart=true`.
- [ ] Test restarts the service and asserts `runningRevision=activeRevision`.
- [ ] Test reads back the Agent model and asserts the activated value is loaded.
- [ ] Test submits a missing Provider and asserts `422 config_invalid`, a visible field error and unchanged active revision.
- [ ] Test sends an invalid auth key and asserts `401 admin_auth_failed`.
- [ ] Test creates and removes its own database and service process.
- [ ] Test runs in CI and passes.

## 4. Functional Requirements / 功能需求

### 配置来源与启动

- FR-1: 系统必须在 bootstrap 中提供 database、workspace、log、admin_api 和 runtime_config_source。
- FR-2: 系统必须在 `runtime_config_source=file` 时读取旧完整配置文件。
- FR-3: 系统必须在 `runtime_config_source=db` 时从 config_active 读取运行配置。
- FR-4: 系统必须在创建业务对象之前完成运行配置解密和校验。
- FR-5: 系统必须在启动状态中记录当前 running revision。

### 配置版本与加密

- FR-6: 系统必须为每次保存创建不可变 revision。
- FR-7: 系统必须把完整运行配置加密后写入数据库。
- FR-8: 系统必须使用 `BUIBUI_CONFIG_KEY` 加密和解密配置 payload。
- FR-9: 系统必须将 active revision 与 running revision 分开记录。
- FR-10: 系统必须为保存和激活操作写入时间及 actor。
- FR-11: 系统必须在 REST 响应中移除 Secret 明文。
- FR-12: 系统必须支持 Secret 继承、覆盖和清空。

### 配置校验

- FR-13: 系统必须在保存时拒绝未知配置字段。
- FR-14: 系统必须校验 Agent 名称唯一。
- FR-15: 系统必须校验 Agent 引用的 Provider 存在。
- FR-16: 系统必须校验 Agent 引用的 MCP 存在。
- FR-17: 系统必须校验 Channel 的 default_agent 存在。
- FR-18: 系统必须返回包含字段路径的校验错误。
- FR-19: 系统必须在激活时重新执行完整配置校验。

### 无账号请求认证

- FR-20: 系统必须使用 HKDF 从 `BUIBUI_CONFIG_KEY` 派生 `adminAuthKey`。
- FR-21: 系统必须拒绝缺少认证信封的请求。
- FR-22: 系统必须校验认证信封的时间戳和 120 秒防重放窗口。
- FR-23: 系统必须校验认证声明中的 method、path、query 和 bodySha256。
- FR-24: 系统必须使用 AES-256-GCM 验证认证信封。
- FR-25: 系统必须不创建账号表、密码字段、Session 或登录接口。

### 管理 REST

- FR-26: 系统必须通过独立端口提供 `/admin/v1/*` REST API。
- FR-27: `GET /admin/v1/config` 必须返回 active revision 的脱敏配置和 ETag。
- FR-28: 系统必须提供 agents、providers、mcp、channels 和 runtime 模块读取接口。
- FR-29: 系统必须提供 agents、providers、mcp、channels 和 runtime 模块保存接口。
- FR-30: 模块保存必须只替换目标模块并校验完整配置。
- FR-31: `PUT` 必须使用 If-Match 防止基于过期 active revision 的保存。
- FR-32: 激活接口必须使用 If-Match 防止并发激活覆盖。
- FR-33: `GET /admin/v1/runtime/config` 必须返回 activeRevision、runningRevision 和 pendingRestart。

### MyGo 原生管理端

- FR-34: 管理端必须是独立 Go module。
- FR-35: 管理端必须使用 MyGo 原生 `package ui`。
- FR-36: 管理端必须不包含 WebView、HTML、JavaScript 或前端构建链。
- FR-37: 管理端必须提供概览、Agent、Provider、MCP、Channel、运行参数和发布历史七个模块。
- FR-38: 管理端必须使用 Sidebar 和 Toolbar 提供导航及发布操作。
- FR-39: 管理端必须使用 Table 和右侧 Inspector 或 Dialog 编辑实体。
- FR-40: 管理端必须显示未保存状态、候选版本和待重启状态。
- FR-41: Secret 字段必须只写不读。
- FR-42: Agent 的 Provider 和 MCP 选项必须来自当前配置。
- FR-43: 管理端必须在 REST 请求中生成 AES-GCM 认证信封。
- FR-44: 管理端必须从本地配置文件读取服务地址和派生认证密钥。

## 5. Non-Goals / 非目标

- 除数字分身开关、会话绑定和用户映射外，不实现其他配置热更新。
- 不实现账号、密码、用户表、角色权限或登录页。
- 不实现浏览器管理前端。
- 不要求管理 REST 支持 CORS。
- 不把 Agent、Provider、MCP 和 Channel 拆成独立配置表。
- 不允许管理端直接连接业务数据库。
- 不把管理 API 加入普通用户 WebSocket 协议。
- 不实现配置内容全文搜索。
- 不实现多租户配置隔离。
- 不删除历史 revision。
- 不在数据库模式下支持 SIGHUP 配置重载。

## 6. Design Considerations / 设计考虑

- 数据库保存完整加密快照，REST 和原生界面按模块操作。
- 原生界面采用固定 Sidebar、顶部 Toolbar、Table 和右侧 Inspector。
- 表格是 Agent、Provider、MCP、Channel 账号和发布历史的主要信息结构。
- 新增和编辑使用 SplitView Inspector 或 Dialog。
- 激活确认使用 Alert dialog，操作反馈使用 Toast。
- 同一页面只保留一个主要动作。
- Secret 显示“已配置”状态，不显示旧值。
- 长 URL、命令和 Header 使用 Tooltip 或可展开文本。
- 原生应用在较小窗口下保持表格横向滚动，不压缩关键按钮和状态文字。
- 管理端没有登录页；客户端配置缺失时显示部署配置错误。
- 管理端窗口只使用原生 UI，不提供浏览器回退。

## 7. Technical Considerations / 技术考虑

- 管理端使用 `github.com/egoist/mygo` 和 `github.com/egoist/mygo/ui`。
- 原生 UI 的 view 是状态函数，每帧重建。
- REST 请求在 goroutine 中执行，共享状态使用锁保护，慢请求不阻塞主线程。
- 原生应用使用标准 `net/http` 和 REST DTO，不使用 `mygo.Bind`。
- 原生应用是独立 Go module，可执行 `go tool mygo dev` 和 `go tool mygo build`。
- 管理 REST 位于当前 Go 服务内的独立 `http.Server`。
- 数据库支持现有 MySQL 和 SQLite 存储实现。
- payload 使用 AES-256-GCM 加密，根密钥只从环境变量读取。
- 认证子密钥使用 HKDF-SHA256 派生。
- 认证信封使用 AES-256-GCM，绑定时间戳、Nonce、方法、路径、查询参数和请求体哈希。
- config_revision、config_active 和 config_audit 的写入与激活必须事务化。
- 文件模式只作为迁移和紧急回退路径保留一个发布周期。
- 生产环境管理端口只绑定内网或由反向代理提供 TLS。
- 仓库内 `codex/jsonRpc/schema/` 保持排除，不纳入该功能的构建、测试或评审。

## 8. Success Metrics / 成功指标

- 100% 的运行配置修改通过 revision 保存，并记录时间和备注。
- 100% 的 active revision 可在重启后成为 running revision。
- 所有已定义 Secret 路径在数据库 payload 和 REST 响应中均不出现明文。
- 所有管理请求通过认证信封；错误密钥、路径篡改和请求体篡改均被拒绝。
- Nonce 重放测试全部被拒绝。
- 配置引用错误在保存阶段被拦截，不产生 active revision。
- 管理员可在 3 个原生界面动作内完成“保存修订 → 激活 → 确认待重启”。
- 管理员可在发布历史中 2 个原生界面动作内发起旧版本回滚。
- MyGo 原生应用在 macOS、Windows 和 Linux 构建流程中通过。
- 后端测试、build、vet、原生 view 测试和 E2E 全部通过。

## 9. Open Questions / 待确认问题

当前没有阻塞实施的开放问题。以下边界已确认：

- 管理 REST 与业务服务同进程、独立端口。
- 管理端是独立 MyGo 原生 Go 应用。
- 使用 REST，不使用 `mygo.Bind`。
- 配置默认通过重启生效；仅数字分身开关、会话绑定和用户映射热更新。
- 第一阶段使用完整快照，不拆实体关系表。
- 不建立账号、密码、Session 或登录页。
- 认证使用从 `BUIBUI_CONFIG_KEY` 派生的认证子密钥。
- 认证信封使用 AES-GCM，并绑定请求内容与时间窗。
