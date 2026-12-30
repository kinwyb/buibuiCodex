# 本机 Agent 与数字分身执行器方案

Author(s): Codex, project maintainers
Last updated: 2026-12-23
Discussion at: IAgent 远程执行与 twin-runner 本地化评审
Status: Final (已定稿)

## Abstract / 摘要

在用户电脑上新增一个可执行文件 `local-agent`，同时承担两个角色：

- **远程 agent**：按反向连接协议接入 `buibuiCodex`，作为该用户的本地执行 agent 集合（codex / claude / 自定义），可访问本机文件、本机工具，通过 `common.IAgent` 与现有 Manager 完整对接。
- **本机 runner**：数字分身需要页面执行器而用户没有在线 Web 执行器时，在本机启动一个浏览器页面作为执行器。

服务器端不再默认运行 twin-runner；只保留委派编排、反向工具调用与审批。
（2026-12-30 修订：服务端 twin-runner 恢复为 local-agent 之后的服务端兜底，见下文「补充」。）

实施上**服务端先开放接口**（协议、端点、用户级路由、`LocalRunner`、反向工具调用，并用 fake 本机 agent 验证），本机 app 再按接口实现登录、agent 设置、适配层（codex / claude / 其他）与 runner。

「本地 agent」与「数字分身」是两个独立功能：本地 agent 在线即参与普通任务路由；数字分身只是在需要时消费本机 runner。

## 补充（2026-12-30）：服务端 twin-runner 恢复为兜底

local-agent 的定位不变：本机 agent + 本机页面 runner，优先使用。但本机没装 / 没登录 / 未开数字分身时，
数字分身不能直接不可用，因此服务端 `cmd/twin-runner` 恢复为第三层兜底执行器：

- 页面执行器优先级：在线 Web 执行器 → 本机 runner（local-agent）→ 服务端 twin-runner → `ErrTwinOffline`（降级普通助手）。
- 服务端 twin-runner 仅在 `twin_runner.enabled=true` 且配置了 `base_url` / `secret` 时启用，默认关闭。
- 页面 token 由服务端 `mcp/edp.GetToken` 签发（与原 `docs/design/twin-runner.md` 一致）；本机 runner 仍用本机登录得到的 token。
- agent 选择不受兜底影响：本机 agent 在线仍优先本机 agent，否则服务端 agent 驱动兜底页面。
- 代码落点：`core/twinrunner/server_runner.go`（HTTP 控制面适配）、`core/twinrunner/chain_runner.go`（本机优先/服务端兜底）、
  `core/twinrunner/observer.go`（任务活动上报，避免忙时被 twin-runner 空闲回收）。

## Background / 背景与动机

当前 `docs/design/twin-runner.md` 定稿的形态是：

- `cmd/twin-runner` 作为独立服务部署在服务器侧，按需用无头 Chromium 打开 bodaWay 前端，并以现有 Web 执行器协议注册成数字分身；
- `buibuiCodex` 通过 HTTP 控制面 `open / close / active` 管理页面，通过 `TokenProvider`（EDP）签发 token 注入页面；
- 数字分身的 agent 仍跑在服务端（codex）。

`internal/common/agent.go` 已经把 agent 执行层完全抽象为 `common.IAgent`：`Prompt / Steer / Cancel / Approve / AnswerUserInput / Skills / Stop` 加上通过 `state.EventHandler` 回传的归一化事件。Manager 负责排队、会话路由、落库与事件补充，不依赖 codex 的 JSON-RPC 细节。这为「远程 agent」提供了天然接入点。

但现有代码里有三处隐含假设只适用于本机/容器 agent：

1. `internal/manager.go InitFromConfig` 为每个 agent 无条件创建 workspace 并 `SetPathMapper`；`agents.Manager.process` 的 `mapInputMedia` 会把上传文件 `os.Rename` 进 agent 工作区并改写成容器路径。
2. 工具（`send_file`、`ui_*`、`task_*`）注册在服务端 codex 进程内，远程 agent 无法直接使用。
3. agent 是启动期静态全局对象，`agent.list` / `chat.send` 只做全局校验；用户电脑上的 agent 是动态的、归属某个用户、随时上下线。

把执行搬到本机后，**app 端本身有大量独立工作量**：登录与 token、agent 设置（profile、模型、工作目录、默认 agent、数字分身使用哪个 agent）、以及如何对接不同执行后端——codex 可以直接复用仓库里的 `internal/agents/codex/proc` 本地进程；claude 需要单独对接；其他 agent 需要统一适配层。因此本方案明确拆分「服务端开放接口」与「app 端适配实现」两段。

## Goals / 目标

- 服务端先开放一套稳定接口：`/ws/agent` 协议、`/ws/agent/files`、用户级 agent 注册/路由、`LocalRunner` 接口、反向 `tool.call` 契约，并可用 fake 本机 agent 离线验证。
- 本机 app 支持多 agent profile（codex / claude / 自定义），有一套统一的执行后端适配层；用户可配置默认 agent、数字分身使用的 agent、模型与工作目录。
- 数字分身：agent 始终「本地 agent 在线优先本地，否则服务端」；页面执行器 Web 在线优先用 Web，不在线时由本机 runner 启动本机页面（要求本机连接在线且启用 runner，否则提示「分身不在线」）。
- 本机 app 登录一次即持有 token，不再由服务端签发数字分身 token；服务端根据 token 解析用户并绑定本机连接。
- 文件在浏览器/企微、服务端、本机 agent 之间可靠流转，不把字节塞进 WebSocket 帧。
- 数字分身的 UI 操作与审批继续复用服务端 `ui_*` 工具与 `UIActionApprovalGate`，不重复实现。
- 服务器端删除 twin-runner 的全部部署与代码。

## Non-Goals / 非目标

- ~~不在服务器保留 twin-runner 兜底（已决定整套本机运行）~~ —— 2026-12-30 修订：恢复为兜底，见下文「补充」。
- 不做本机进程重启后的在途 turn 续跑（进程退出即丢本地执行上下文，重连后靠 `thread_id` 续下一轮）；
  短时网络断线由服务端 60s 宽限期 + 本机 outbox 重投续上，见下文「断线宽限期与 outbox 重投」。
- 不做 Web 浏览/操作本机任意文件系统。
- 不做同一用户多设备并存调度（后连顶前）。
- 不为数字分身签发服务端 token。
- 不改 bodaWay 前端页面桥协议（`executor.ready` / `ui.request` / `ui.response`）。
- v1 不做第三方 agent 插件市场；外部适配协议先留接口，不强制实现。

## Design Decisions Summary / 设计决策

| 决策 | 选择 | 理由 |
| --- | --- | --- |
| 实施顺序 | 先做服务端接口与 fake 本机 agent，再做 app | app 细节多，接口稳定后两端可并行 |
| 远程 agent 接入点 | 新增 `internal/agents/remote` 实现 `common.IAgent`，注册进 `agents.Manager` | `IAgent` 已抽象完毕，Manager 与扩展无需感知传输 |
| 协议层 | 语义帧（`messages.InputMessage` / `messages.Event`），不透传 codex JSON-RPC | 本地可换 codex / claude / 自定义 agent |
| 连接方向 | 本机主动拨出 `/ws/agent` | NAT 友好，无需公网入口 |
| 鉴权 | 复用现有 `Authenticator` 校验用户 token，绑定 `userID ↔ 本机连接` | 不引入新的 token 体系 |
| 连接与 agent 关系 | 每用户一条连接，连接上承载 1..N 个本地 agent profile；ID `local:<userID>:<profile>` | 一次登录、多后端可选；与「选择可执行的 agent」一致 |
| 默认本地 agent | 本机 app 指定一个默认 profile；数字分身使用单独可配的 twin profile（缺省=默认） | 路由与数字分身选哪个后端由用户决定 |
| 委派编排位置 | 留在服务端 `core/twinrunner/executor.go`，只替换对 runner 的传输 | 单飞、抢占、空闲回收、恢复逻辑已成熟 |
| runner 传输 | 由 HTTP 控制面改为 `/ws/agent` 连接上的 `executor.*` 帧 | 服务器不再有可访问的 runner 服务 |
| 页面执行器协议 | 不变，`viewerID` 维持 `twin-<userID>` | `acceptBinding` 抢占判断零改动 |
| 数字分身执行器判定 | Web 在线优先；无 Web 时才要求本机 agent + runner | 服务端 agent + Web 页面已可完成数字分身 |
| UI 工具 | 反向 `tool.call` 调服务端 `ui_*` 工具 | 审批、审计、read/action 档位唯一实现 |
| 文件传输 | WS 只放 `fileID`，字节走 HTTP（`/ws/agent/files`） | 沿用单帧 1MB 限制的既有结论 |
| 路径映射 | 远程 agent 不建 workspace、不设 `PathMapper` | 现有 `mapInputMedia` / `mapEventMedia` 自动跳过；工作区浏览走远程 `files.*` 代理 |
| 数字分身开关 | 本机 app 独立开关，关闭时 `hello` 不声明 `runner` 能力 | 本地 agent 与数字分身功能解耦 |
| 窗口显示 | 用户可配置显示 runner 页面或无头运行 | 本机场景可让用户看到数字分身操作 |
| 本机后端适配 | app 内统一 `Driver` 接口；codex 复用 `proc` 本地进程，claude 独立实现，其他按同一接口 | 避免每个后端各写一套协议对接 |

## Architecture / 总体架构

```text
                          ┌────────────────── buibuiCodex 服务端 ──────────────────┐
                          │                                                        │
企业微信 ──▶ delegation ──▶ twinrunner.Executor（保留编排：单飞/抢占/空闲/恢复）       │
                          │        │                                               │
                          │        ├─ 有 Web 执行器 → ws.Server.Delegate            │
                          │        └─ 无 → 经 /ws/agent 连接发 executor.open        │
                          │                                                        │
                          │  ws /ws        ← 浏览器页面执行器 executor.ready        │
                          │  ws /ws/agent  ← 本机连接（按 userID 绑定，含多个 profile）│
                          │  Manager / SessionExtension / UIBridge / 审批门          │
                          │  /ws/agent/files ←→ 文件流转（复用 filestore）           │
                          └───────────────────────────▲────────────────────────────┘
                                                      │ 反向连接（用户机器主动拨出）
                          ┌───────────────────────────┴────────────────────────────┐
                          │ 本机可执行文件 local-agent                              │
                          │  ├ 登录与 token（钥匙串）                                │
                          │  ├ agent 适配层：codex / claude / 自定义（多个 profile）  │
                          │  ├ runner 角色：rod 起本机页面 → 回连 /ws 注册执行器      │
                          │  └ 托盘/桌面壳：登录态、agent 设置、数字分身开关、显示窗口  │
                          └────────────────────────────────────────────────────────┘
```

## 角色与契约

### 页面执行器

继续使用现有协议与代码：

- 页面发送 `executor.ready` / `executor.unready` 注册与注销（`core/ws/server/executor.go`）；
- 服务端通过 `ui.request` / `ui.response` 驱动页面；
- `viewerID` 保持 `twin-<userID>`（`core/twinrunner/viewer.go` 同款规则），`acceptBinding` 的「人工浏览器抢先则关闭 runner 页面」逻辑不变。

### 远程 agent

`internal/agents/remote` 为每个本地 profile 创建一个 `remote.Agent`（实现 `common.IAgent`），共用同一条连接：

- `Prompt(ctx, state)`：发送 `turn.start`，阻塞到 `turn.completed` 或上下文取消；连接断开后进入宽限期，宽限期内同 `ClientID` 重连继续收尾，过期或异客户端顶替才返回错误并由 Manager 发布 error 终态。
- 并发：连接内维护 `agentID` + `reqID → state` 与 `requestID → state`，支持同一连接多会话、多 profile 并发。
- `Approve / AnswerUserInput`：按 `approvalID / requestID` 找到发起请求的 state，回发对应帧。
- `Steer / Cancel`：按 `sessionID` 找到当前运行 `reqID`，回发 `turn.steer / turn.cancel`；profile 未声明该能力时返回明确错误。
- `Skills`：返回 `hello` 中该 profile 上报的本地技能列表。
- `SetRawEventHandler`：可上报原始事件（供全量落库扩展使用），无原始协议时可不发。
- 不实现 `InspectTurn / ReadTurnSnapshot`（`ext.TurnInspector` 为可选接口，恢复扫描自动跳过）；`WorkSpace()` 返回空串跳过服务端历史摘要。

#### 断线宽限期与 outbox 重投

- 本机 hello 携带 `clientID`（进程内生成，重连不变）。服务端连接断开后保留 `connection` 与 `remote.Agent` 60s：
  宽限期内同 `clientID` 且 profile 集合一致的重连复用原 agent 与在途 turn；期间 `agent.list` / 默认 agent / 数字分身 runner 视为离线。
- 同步新增 `turn.ack`（本轮收尾，本机释放缓存）与 `turn.abort`（服务端已无此轮，本机停止执行并释放缓存）；
  `turn.event` / `turn.completed` 信封带 `seq`（从 1 递增），服务端只接受下一序号，重复/乱序帧忽略等本机重投。
- 本机 `runtime` 在内存中为每轮保留 outbox：断线不取消在途 turn；等待中的 `tool.call` 仍立即失败（避免界面动作重复执行）；
  重连 `hello.ack` 后从首帧重投，直到收到 `turn.ack` / `turn.abort`。进程退出不做 outbox 落盘。

### 服务端编排

保留 `core/twinrunner/executor.go` 的 `Executor`（`Delegate` / `ensure` / `WaitExecutor` / 抢占处理 / `ResumeDelegation`）与 `observer.go`（空闲关闭、撤销关闭）。仅将 `*twinrunner.Client` 替换为走 `/ws/agent` 的 `LocalRunner` 接口。

## 身份、登录与连接

1. 本机 app 打开后登录 bodaWay，获得用户 token，保存在系统钥匙串。
2. 本机连接带该 token 连接 `/ws/agent`；服务端复用现有 `Authenticator`（EDP `/login/userInfo`）解析 `userID`，建立 `userID ↔ 本机连接` 关联。
3. 每个用户只保留一条本地连接，新连接顶掉旧连接。
4. 连接上可承载 1..N 个本地 agent profile；服务端为每个 profile 分配 `local:<userID>:<profile>`，界面显示 profile 名称；只允许本人选用。
5. `hello` 上报：版本、profile 列表（`profile`、名称、driver、模型、技能、能力集合、是否默认）、连接级 `runner` 配置。连接的通用能力：`turn`、`tool.remote`、`file.pull`、`file.push`；`runner` 仅在本机 app 打开「启用数字分身」时声明。
6. 默认本地 agent 由本机 app 指定；数字分身使用的 profile（twin profile）可单独配置，缺省为默认 profile。
7. token 失效：连接鉴权失败或页面停在登录页时，本机 app 提示重新登录并重连；服务端返回明确错误，不挂起。token 不写日志。

## 路由规则

### 普通对话

```text
显式指定 agent → 用指定 agent（需归属校验，可以是某本地 profile）
未指定且会话未绑定 → 用户默认本地 profile 在线 ? 它 : 全局默认 agent
指定 threadID / 会话已绑定 → 沿用 thread.Agent；绑定的本地 profile 离线则报错，不静默切换
```

- `agent.list` 按当前用户返回：服务端 agent + 本地 profile 列表（在线时），带 `kind`、`online`、`description`。
- `chat.send` 校验 agent 存在且归属当前用户（`local:<userID>:*` 属于 `userID`）。
- `remote.Agent` 不注册为 `defaultAgent`；用户级默认在 `resolveAgent` 中按 `msg.Sender.SenderID` 解析。

### 数字分身

数字分身的 agent 选择与普通对话一致：本地 agent 在线即优先本地执行（与是否启用 runner 无关）；数字分身只决定页面执行器。

| Web 执行器在线 | 本地 agent 在线 | runner | 行为 |
| --- | --- | --- | --- |
| 是 | 是 | 任意 | 本地 agent + Web 页面 |
| 是 | 否 | 任意 | 请求携带的通道默认 agent（空则服务端默认）+ Web 页面 |
| 否 | 是 | 启用 | 本机 runner 起页面 + 本地 agent |
| 否 | 是 | 未启用 | 返回 `ErrTwinOffline` → 「分身不在线」 |
| 否 | 否 | 任意 | 返回 `ErrTwinOffline` → 「分身不在线」 |

判定顺序（`twinrunner.Executor.Delegate`）：

```text
1) 数字分身总开关 / 参数校验
2) agent = 本地 agent 在线 ? 本机优先 profile（数字分身 profile 优先，缺省本机默认 profile）
                : 请求携带的通道默认 agent（空则服务端默认）
3) HasActiveExecutor(userID) == true
     → ws.Server.Delegate
4) 否则
     → 本机连接在线 && runner 已启用？
         否 → ErrTwinOffline（"分身不在线"）
         是 → executor.open → WaitExecutor → ws.Server.Delegate
```

错误文案（`internal/delegation/delegation.go digitalTwinErrorText`）：新增 `ErrTwinOffline → 「分身不在线，请打开本机助手并启用数字分身」`；`ErrRunnerReadyTimeout / ErrRunnerOpenFailed` 仍为「启动失败，请稍后再试」，区分「不在线」与「在线但起不来」。

## 远程 Agent 协议

新端点 `/ws/agent`。语义层协议，使用项目现有 `messages.InputMessage` / `messages.Event` 模型，`reqID` 复用 `AgentMessage.ReqID`。帧结构放在可被 app 复用的包（`internal/agents/remote/protocol`），`cmd/local-agent/go.mod` 通过 `replace` 指向主模块，避免双份结构漂移。

### 本机 → 服务端

| 帧 | 说明 |
| --- | --- |
| `hello` | 版本、`agents[]`（profile、名称、driver、模型、技能、能力集合、默认）、runner 开关 |
| `turn.event` | 归一化事件：`message_*` / `reasoning_*` / `tool_*` / `approval` / `user_input` / `request_resolved` / `token_usage`，携带 `agentID`、`reqID`、`thread_id` 等 metadata |
| `turn.completed` | `{agentID, reqID, error?}`，结束本轮，解除 `Prompt` 阻塞 |
| `tool.call` | `{agentID, callID, name, args}`，反向调用服务端工具 |
| `executor.sessions.result` | 恢复用本机页面清单 |
| `pong` | 心跳 |

### 服务端 → 本机

| 帧 | 说明 |
| --- | --- |
| `hello.ack` | `userID`、为各 profile 分配的 agentID、可用工具定义、配置 |
| `turn.start` | `agentID`、`reqID`、`sessionID`、`threadID`、`content`、`media`（fileID 引用）、`skills`（名称）、`metadata`（locale 等） |
| `turn.steer` / `turn.cancel` | `agentID` + 运行中附加信息 / 取消 |
| `approval.respond` / `user_input.respond` | 审批与结构化提问作答 |
| `tool.result` | `{callID, result, error?}` |
| `executor.open` / `executor.close` | 数字分身页面生命周期（open 只带 `mode`，token 用本机自己保存的） |
| `executor.sessions` | 查询本机当前页面 |
| `ping` | 心跳 |

### 语义约定

- 线程由服务端 `SessionExtension` 管理：本机首次事件回写 `thread_id`，之后服务端自动随 `turn.start` 下发；运行状态、历史、事件落库全部走现有链路。
- 审批/提问 ID 由本机生成、连接内唯一；`Approve` / `AnswerUserInput` 经 Manager 按会话路由回本机；请求被取消/超时由本机补 `request_resolved`。
- 工具：服务端在 `hello.ack` / `turn.start` 下发工具定义（`ui_observe / ui_navigate / ui_act`），本机转成本地 agent 的动态工具；调用走 `tool.call`，服务端用当前运行的 `AgentMessage` 执行 `tools.Tool.Execute(ctx, state, params)`，`UIBridge` 与 `UIActionApprovalGate` 全在服务端。
- 技能：服务端下发 skill 名称，本机在自带技能中解析；数字分身固定技能 `digital-twin-response` 随本机 app 打包。
- `turn.event` 的父子顺序、`ChunkIndex` 由服务端 Manager 统一编号，本机无需关心。

## 文件处理

### 入站（浏览器/企微 → 本机 agent）

1. 文件仍上传到服务端 filestore（`fileID + owner + TTL`），`chat.send` 只保留 `fileID / name / size / mime`。
2. 远程 agent 不建 `PathMapper`/工作区，`mapInputMedia` 自动跳过，不移动文件、不改写路径。
3. `turn.start` 带附件引用与下载地址 `GET /ws/agent/files/{fileID}`（agent token 鉴权 + 归属校验）；本机按会话下载到 `<staging>/sessions/<sessionID>/<fileID>/<name>` 后交给对应的 agent profile，同一会话后续 turn 复用。
4. 字节走 HTTP 不走 WS；下载幂等，可重试/续传；本机复用 `internal/files.RunCleanup` 清理会话暂存（与服务端 agent 临时目录一致，默认 7 天 TTL）；服务端 filestore 维持 24h TTL。

### 出站（本机 agent → 浏览器/企微）

- 本机 `POST /ws/agent/files`（agent token，流式）→ 服务端 `filestore.Save(owner, name)` → 返回 `fileID`；事件只携带 `fileID`，浏览器走现有 `/ws/files/{id}` 下载。
- 不使用 `filestore.Adopt`（服务端无该文件路径）；本机不再使用服务端 `send_file` 工具。

### 本机文件

- 本机 agent 直接在用户授权的工作根目录内读写本机文件，不经过服务端。
- 前端统一通过 `/ws/agents` 浏览工作区：服务端 agent 走本地 `AgentFS`，本机 agent 经 `/ws/agent` 的 `files.*` 帧代理只读浏览；`/workspace` 映射到 profile 工作目录，`/tmp` 映射到 app 暂存目录。本机 agent 写入能力暂不支持。

## 本机可执行文件（`cmd/local-agent`）

独立 Go 模块（参照 `cmd/twin-runner` / `cmd/app` 的做法），桌面壳可用 MyGo。

| 组件 | 职责 |
| --- | --- |
| 登录与 token | 登录 bodaWay，token 存钥匙串；供 `/ws/agent` 与页面注入共用；失效时提示重新登录 |
| 连接客户端 | `/ws/agent` 连接、hello（多 profile）、帧路由、心跳、自动重连 |
| agent 设置 | profile 列表与编辑：driver、模型、凭证、工作目录、本地技能、默认 profile、数字分身 profile |
| agent 适配层 | 统一 `Driver` 接口；codex / claude / 自定义实现，见下一节 |
| runner | 收 `executor.open` 起本机 Chromium（rod 临时 profile），注入 token + executor-enabled + viewerID，打开 bodaWay；收 `executor.close` 关闭；本机空闲/最大存活兜底 |
| 文件 | 按 fileID 拉取到本机暂存；本机产出文件上传换 fileID |
| 工具桥 | 接收服务端工具定义，转成本地 agent 的动态工具；调用走 `tool.call` |
| 桌面/托盘 | 登录状态、各 profile 在线状态、数字分身开关、页面显示/隐藏、日志、开机自启 |

本机配置：服务地址、设备名、profile 列表、`twin_enabled`、`twin_profile`、`show_window`（默认无头，可切可见窗口）、浏览器路径。

从现有 `cmd/twin-runner` 迁移：`browser.go`、`session.go` 的 open/close/janitor、`viewer.go`。删除：HTTP 监听、Bearer secret、多用户 session 表、`max_pages` 多用户容量、`close-all`。

## 本机 App 端：Agent 适配层

app 端把「如何驱动一个本地执行后端」收敛成一个 `Driver` 接口，`/ws/agent` 的帧只面向这套接口，不绑定具体 agent：

```text
Driver
  Capabilities()  -> turn / steer / cancel / approval / user_input / skills / thread_resume
  Skills(ctx)     -> []messages.Skill
  StartTurn(ctx, TurnRequest) -> (eventCh, resultCh)   // 跑一轮，事件按归一化 Event 产出
  Steer(ctx, reqID, content)
  Cancel(ctx, reqID)
  Approve(ctx, requestID, decision)
  AnswerUserInput(ctx, requestID, answers)
  Stop()
```

- **profile**：一个 `Driver` 实例 + 配置（driver 类型、模型、凭证、工作目录、环境变量、本地技能目录）。
- **线程映射**：`thread_id` 由服务端保存；本机 app 在本地持久化 `profile + thread_id → 后端原生 session id`（SQLite/JSON），重连/重启后可向后端 `resume`。
- **能力降级**：profile 在 `hello` 声明能力，服务端据此处理；例如不支持 `steer` 的 profile 收到 `/steer` 时返回明确错误，不静默丢弃。
- **本地工具**：各 driver 自带的内置工具（文件、shell、搜索等）按其原生方式工作；服务端下发的 `ui_*` 工具统一走 `tool.call`。

### Codex driver

- 直接复用仓库 `internal/agents/codex/proc` 的本地进程管理：`proc.NewLocalProcessManager(proc.LocalProcessConfig{BinPath, ListenAddr, ...})`，启动 `codex app-server --listen ...`，拿到 `WsUrl + Token`。
- 复用 codex 客户端与事件翻译（`internal/agents/codex` 的 `client / thread / turn / event` 与 `rpcitem`），把 app-server 的 item/通知映射成同一套 `messages.Event`，保证与服务端 codex 行为一致（reasoning / message / tool / approval / user_input / token_usage）。
- 动态工具：把服务端下发的 `ui_*` 定义注册为 codex dynamic tool，调用时走 `tool.call`。
- 线程：codex thread id 直接作为 `thread_id` 回写。
- 复用方式：`cmd/local-agent` 作为独立模块，先通过 `go.mod` 的 `replace github.com/kinwyb/buibuiCodex => ../..` 引用主模块中的 codex 客户端/`proc`（import 路径在 `internal` 的父树内，合法）；若后续耦合变重，再把 codex 客户端与 `proc` 抽成公共包。

### Claude driver

- 单独适配：通过 Claude Code CLI（`--output-format stream-json`，会话续跑用 `--resume <session>`）或 Anthropic Agent SDK 运行一轮对话。
- 事件翻译：把 Claude 的 message / tool_use / tool_result / 结果汇总映射到 `message_* / tool_* / token_usage / finished` 等事件；不支持的字段留空。
- 线程：Claude 的 session id 作为 `thread_id` 的本地映射。
- 权限与工具：Claude 的权限询问映射为 `approval`；服务端 `ui_*` 工具作为 Claude 自定义工具注册，调用走 `tool.call`；本地文件/shell 工具按 Claude 自身权限设置工作目录。
- 技能：复用 Claude 的技能目录或由 app 注入（含 `digital-twin-response`）。

### 其他 agent

- 先按同一个 `Driver` 接口在 app 内实现（Go 包级适配），支持任意 CLI/HTTP/SDK。
- 可选提供「外部适配器」协议（子进程 stdio JSON Lines，帧与 `/ws/agent` 语义一致），第三方无需重新编译 app 即可接入；v1 只留接口，不强制实现。
- 驱动只需实现需要的能力；`Capabilities()` 如实声明，服务端做降级提示。

### Agent 设置（app 端）

- profile 管理：新增/删除/启用/禁用，选择 driver、模型、API key/base URL（存钥匙串）、工作目录与允许访问的工作根、本地技能目录。
- 默认 profile：普通对话「本地优先」使用的 profile。
- 数字分身 profile：数字分身委派时优先选用的本机 profile，缺省跟随本地默认 profile；本机在线即优先本地执行（与 runner 开关无关）。
- 数字分身开关：连接级开关，控制 hello 是否声明 `runner`。
- 页面显示：`show_window` 控制 runner 起本地页面时是否显示窗口。

## 数字分身完整时序

### 无 Web 执行器

1. 企微消息 → `delegation.Bus` → `twinrunner.Executor.Delegate`。
2. 无在线执行器 → 校验本机连接在线、runner 已启用；不满足 → 回复「分身不在线」（agent 仍优先本机 profile）。
3. single-flight → 经连接发 `executor.open`。
4. 本机 runner 起页面 → 页面连 `/ws` → `executor.ready`。
5. 服务端 `WaitExecutor` → `ws.Server.Delegate`（`AgentName` 为本机优先 profile，附带 `digital-twin-response`）。
6. 本机 agent 执行 turn；界面操作走反向 `tool.call` → 服务端 `ui_*` 工具 → `ui.request` → 本机页面；审批仍走企微。
7. 事件经 Manager 落库、回传企业微信（`internal/delegation` 不改）。
8. 任务终态 → 空闲超时 → `Observer` 发 `executor.close` → 本机关页面。

### 有 Web 执行器

跳过 2-5，直接委派到在线页面；agent 选择同上：本地 agent 在线优先本地，否则用请求携带的通道默认 agent（空则服务端默认 agent）。

### 服务重启恢复（`ResumeDelegation`）

- 在线是 Web 执行器 → 允许服务端 agent 恢复；
- 在线是 `twin-<userID>` 本地页面 → 校验本机连接与 twin profile 在线，否则按「分身不在线」结束并回提示。

## 服务端改动清单

| 位置 | 改动 |
| --- | --- |
| `core/ws/server/` 新增 `/ws/agent` | 复用 `Authenticator` 取 `userID`；维护 `userID → 连接`，新顶旧；协议帧收发；为 hello 中的每个 profile 创建 `remote.Agent` |
| `core/ws/server/agentfiles.go` 新增 `/ws/agent/files` | `GET` 下载（归属校验）、`POST` 上传（写 filestore，owner=连接用户） |
| `internal/agents/remote/`（新） | 协议帧（可复用包）、连接注册表、`remote.Agent`（实现 `IAgent`）、反向工具宿主 |
| `internal/agents/manager.go` | 动态 `UnregisterAgent`；`resolveAgent` 按 `Sender.SenderID` 取用户级默认（本地优先）；审批/取消按 session 路由不变 |
| `internal/manager.go` | 远程 agent 不建 workspace/不设 `PathMapper`；`AttachTools` 对远程 agent 改为经工具宿主暴露 `ui_*`；接入远程 Hub |
| `core/ws/command/{command,agent_list,agent_skills,chat_send}.go` | `AgentSource` 用户维度；`agent.list` 返回 `kind/online/description`；`chat.send` 校验归属与在线 |
| `core/ws/server/agentfiles.go` | 统一 `/ws/agents`：服务端 agent 走 `AgentFS`，本机 agent 经 `files.*` 代理只读浏览 |
| `core/twinrunner/executor.go` | `*Client` 换成 `LocalRunner` 接口（走连接帧）；按数字分身路由表调整 `Delegate` 顺序；新增 `ErrTwinOffline` |
| `core/twinrunner/observer.go` | 逻辑不变（空闲/撤销关闭经连接下发） |
| `core/twinrunner/{client,token}.go` | 删除（HTTP 客户端、EDP token provider） |
| `core/wiring/delegation.go`、`main.go` | 绑定远程 Hub/LocalRunner；移除 twin-runner HTTP 配置与客户端装配 |
| `core/config` | 移除 twin_runner 的 `base_url/secret` 等 HTTP 配置，保留 `delegation` 总开关 |
| `internal/delegation/delegation.go` | `digitalTwinErrorText` 增加 `ErrTwinOffline → 「分身不在线」` |
| `internal/common/messages/metadata.go`、`internal/agents/{codex,ext}` | 事件/输入元数据去 codex 专属化：`turn_id` / `root_turn_id` / `thread_id` / `raw_event_*` / `raw_data` / `item_type` / `token_*` |
| `internal/agents/tools` | 保持不改；通过 `Manager` 提供按 session 的工具执行入口给反向 `tool.call` |
| 协议测试辅助 | 服务端提供 fake 本机 agent 连接夹具，覆盖 hello/turn/event/tool.call/executor.* |

## 分期实施

- **P1 服务端开放接口（先做）**：`/ws/agent` + 协议帧包 + `/ws/agent/files`；`remote.Agent` 与用户级注册/路由；`AgentSource` / `agent.list` / `chat.send` 用户维度；`LocalRunner` 接口与 `twinrunner.Executor` 换传输、`ErrTwinOffline`；反向 `tool.call` 服务端执行入口；删除服务端 twin-runner 相关代码与配置。验收：用 fake 本机 agent 跑通普通对话、文件上传/下载、审批往返、数字分身四格表。
- **P2 本机 App 骨架 + Codex driver**：`cmd/local-agent` 登录/钥匙串、`/ws/agent` 客户端、agent 设置（profile/默认/数字分身 profile）、`Driver` 接口与 Codex driver（复用 `proc` 本地进程 + codex 客户端/事件翻译）、文件拉取/上传。验收：普通对话由本机 codex profile 执行。
- **P3 数字分身闭环**：app 内 runner 角色（rod、窗口开关、executor.open/close）、反向 `ui_*` 工具调用、`digital-twin-response` 技能、`ResumeDelegation`、错误文案。验收：无 Web 执行器时由本机 runner + 本机 agent 完成数字分身。
- **P4 Claude 与通用适配层**：Claude driver、外部适配器协议（可选）、能力降级（无 steer/approval 等）、agent 设置界面完善。

## 测试策略（离线）

- 服务端：fake 本机 agent 夹具驱动 `/ws/agent` 全流程；`remote.Agent` 并发 turn、事件流转、审批/提问/取消路由、断线立即以 error 终止；多 profile 路由隔离。
- 路由：显式 agent、本地默认 profile、默认回退、thread 绑定、本地离线报错、越权选择他人本地 agent 被拒。
- 数字分身四格表：Web 在线（有无本地 twin profile）、Web 离线（有无本机连接/runner 开关/twin profile）各返回预期结果与文案。
- 文件：`/ws/agent/files` 归属校验、不存在/过期、上传→下载闭环、`mapInputMedia` 对远程跳过。
- 工具：反向 `tool.call` → `UIBridge` → `ui.request` → `pendingApproval` → 审批 → 重发。
- 本机 runner：open/close/窗口开关/页面撤销后关闭（可用假浏览器接口）。
- 本机 driver：Codex driver 用 fake app-server 或用例化的 rpcitem 事件做翻译测试；Claude driver 用录制事件流做翻译测试；能力降级用例。

## Security / 安全

- 用户 token 与各 driver 凭证只存在本机钥匙串与页面内存中，不落服务端日志；`/ws/agent` 与 `/ws/agent/files` 都校验 token 与文件归属。
- 本机 runner 使用独立临时 profile（rod `Incognito()`），不触碰用户日常 Chrome profile。
- 服务端只能给/收 `fileID` 对应的字节；本机文件只有本机 agent 在用户授权的工作根目录内可读，远程协议中不出现服务端/本机文件系统路径。
- 数字分身的 read/action 档位、企微审批、审计全部沿用服务端实现。
- `/ws/agent` 连接按用户隔离，本地 agent 只能被本人选用，断开即注销；provider API key 不随帧传输。

## 默认假设

1. 本地 agent 在线即按「本地 agent 优先」执行（数字分身委派同样如此，本地 agent 经反向 `ui_*` 驱动 Web 页面），与是否启用数字分身 runner 无关；本地不在线时才用请求携带的服务端 agent / 服务端默认 agent。若要固定用服务端 agent，只需改 `Delegate` 一处选择逻辑。
2. 显式选择的服务端 agent 优先于「本地优先」默认；已绑定 thread 的 agent 不因上线/下线自动切换。
3. 本机 app「启用数字分身」关闭时，本地 agent 仍可服务普通对话，只是不具备 runner 能力。
4. 默认本地 profile 与数字分身 profile 由本机 app 配置；未配置时取第一个启用的 profile。
