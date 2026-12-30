# internal — 运行时总装与调用链路

`internal` 目录是整个服务的业务核心：消息总线、agent 编排、渠道接入、数字分身、定时任务、
持久化与文件能力都在这层。根包 `internal`（`internal/manager.go`）只做**装配**：按依赖顺序把
各功能包串成完整运行时，对外提供统一的访问点与 `Start` / `Stop` 生命周期；组件行为留在各自包里。

各主包文档：

| 包 | 文档 | 一句话职责 |
| --- | --- | --- |
| `internal`（根包） | 本文件 | 总装、生命周期、路径映射、工具挂载 |
| `internal/agents` | [agents/README.md](agents/README.md) | agent 编排、扩展窗口、Codex / 本机 agent、动态工具 |
| `internal/delegation` | [delegation/README.md](delegation/README.md) | 数字分身入站分流、任务跟踪、结果回发、按 threadKey 停止 |
| `internal/channel` | [channel/README.md](channel/README.md) | 通道管理、入站归一化、出站分发、企业微信渠道 |
| `internal/common` | [common/README.md](common/README.md) | 消息总线、调度 Worker、消息类型、ThreadKey |
| `internal/cron` | [cron/README.md](cron/README.md) | 定时任务持久化调度、触发回流、`task_*` 工具 |
| `internal/db` | [db/README.md](db/README.md) | 会话 / 线程 / 轮次 / 事件 / 任务 / 配置持久化 |
| `internal/files` | [files/README.md](files/README.md) | 容器路径映射、工作区安全文件视图、临时文件回收 |
| `internal/decision` | [decision/README.md](decision/README.md) | 百炼决策模型 API 封装（独立工具包） |

依赖方向（箭头 = import，无环）：

```text
                    internal (root Manager)
        ┌───────────┬───────┬──────────┬───────────┬─────────┐
        ▼           ▼       ▼          ▼           ▼         ▼
      agents     channel  delegation   cron     files      db
        │           │        │          │         │         │
        ├── ext ────┘        │          │         │         │
        │    │               │          │         │         │
        ├── codex            │          │         │         │
        ├── remote           │          │         │         │
        └── tools            │          │         │         │
                 basis: common (+ common/messages)
```

`core/`（ws 服务、adminapi、config、twinrunner、wiring）不属于 `internal`，它通过 `internal.Manager`
暴露的 `Bus() / Agents() / Channels() / Delegation() / DelegationTasks() / UIBridge() / UIApproval()`
等句柄把 WebSocket / 管理面 / runner 接进来。

---

## 1. 总装入口

### 1.1 `internal.New(Options)` 装配内容

`internal/manager.go` 的 `New` 按固定顺序创建组件（顺序有语义，别随意调换）：

```text
New(opts):
  db.Data                         // 会话/任务/配置存储；无 Storage 时全部退化为空实现
  MessageBus(BusBuffer)           // 默认缓冲 100
  channel.Manager(bus)            // 通道注册/出站分发/会话绑定
  cron.Manager(taskStore, bus) + SetInboundRouter(channels)   // 定时任务回流渠道路径
  UIActionApprovalGate(bus); UIBridge(); UIGroup(uiBridge)    // 界面工具与审批门
  bus.RegisterSyncInput(handleSyncInput)                      // 渠道审批回执 → 审批门
  delegation.Bus()                                            // 执行器路由（Web/本机等）
  agents.Manager(bus, workers/maxBurst/limits)                // 调度核心
  delegation.Manager(channels, agents, taskObserver)          // 任务登记/结果/停止/恢复
  delegation.Layer(delegationBus, agents, channels, tasks)    // 入站分流层
  ext: reconcile, sessionRecovery(tasks/reconciler/gate), supplement
  agents.RegisterExtension( 固定顺序 ):
      1. UIEventExtension           // <ui_events> → ui_event 工具调用
      2. delegated Layer.Handle     // 数字分身分流（HandleInput）
      3. SessionRecoveryExtension   // 恢复门闩 + 同 session 等待
      4. SessionExtension           // 会话/请求/thread/turn/事件落库
      5. HistoryExtension           // 新 thread 首轮注入历史摘要（可关）
      6. MetadataExtension          // agent/thread/token 元数据
      7. EventSupplementExtension   // 非交互渠道自动落空 user_input
      8. EventRecoveryExtension     // 补发丢失的 completed 事件
      9. EventReconcileExtension    // 启动后跨重启对账（Background）
```

**扩展顺序即调用顺序**，例如 `HandleInput` 先经过数字分身分流再进常规调度；
`BeforePrompt` 先等会话恢复完成，再落库/绑 thread、注入历史；`SupplementEvent` 先补元数据，
再走事件生命周期与对账。新增扩展只能插在合适的位置。

### 1.2 `main.go` + `core/wiring` 的外部装配顺序

`main.go` 是唯一 composition root，顺序如下：

```text
1. config.Load(buibui.json) → wiring.LoadRuntimeConfig
     打开 db.Data（file / db 两种配置源），按需构建 config.Service 与 adminapi
2. recoveryGate := make(chan struct{})            // 恢复扫描门闩（等 ws/界面传输就绪）
3. manager := internal.New(Options{Data, RecoveryGate})
4. remoteHub := remote.NewHub(manager, ...); manager.BindRemoteAgents(remoteHub)
     本机 agent 反向连接：握手鉴权、profile 注册、runner 控制
5. runner := twinrunner.NewRemoteRunner(remoteHub); runnerObserver := twinrunner.NewObserver(...)
     manager.SetDelegationTaskObserver(runnerObserver)   // 任务起止 → runner 空闲回收
6. manager.InitFromConfig(wiring.AgentConfigFromCore(&runtimeCfg.ManagerConfig))
     创建 codex.Agent → AttachTools(send_file + ui 工具组 + task_* 工具)
     → SetPathMapper(workspace/tmp) → RegisterAgent(defaultName)
7. mcp.NewMcp(...).Start(...)                    // 独立 MCP 服务（读 db.Session 做用户映射）
8. wsServer := ws.New(ws.Options{
       Bus: manager.Bus(), Canceller: manager.Agents(),
       Approver: wiring.NewUIAwareApprover(manager.Agents(), manager.UIApproval()),
       Agents: manager.Agents(), Turns: dataStorage.Session(),
       DelegationTasks: manager.DelegationTasks(), AgentFiles: manager, AgentHub: remoteHub,
       DelegationObserver: runnerObserver, ...
   })
9. wiring.RegisterWebDelegation(manager.Delegation(), wsServer, TwinRunner, runner, ...)
     → delegation.Bus.Register(ExecutorWeb, wsServer | twinrunner.Executor)
     → manager.SetDelegationResumer(resumer)
10. manager.InitializeChannels(ctx, wiring.ChannelConfigFromCore(runtimeCfg.Channels))
      → channel.Manager.InitializeFromConfig：创建 wxcom 多账号实例 + 应用 thread_bindings
11. adminServer.SetHotApplier(wiring.NewRuntimeHotApplier(...))   // 热更新：数字分身开关/绑定/用户映射
12. manager.Start(ctx)
      agents.Start → tasks.Run → files.RunCleanup → channels.StartAll → cron.Start
13. wsServer.Start(ctx); manager.MarkInteractive(wsServer.Channel());
      manager.UIBridge().SetTransport(wsServer.ToolsUITransport())
14. close(recoveryGate)                          // 放行会话恢复扫描
15. 监听 SIGINT/SIGTERM/SIGHUP（file 配置模式下 SIGHUP 只热更 wxcom 数字分身开关）
```

### 1.3 启动与停止顺序

| 阶段 | 顺序 | 说明 |
| --- | --- | --- |
| `Manager.Start` | `agents.Start` → 协程 `tasks.Run` → 协程 `files.RunCleanup` → `channels.StartAll` → `cron.Start` | 先初始化 agent（保证恢复/对账拿得到 app-server），再起结果收敛与清理协程，渠道就绪后才启动定时任务（到点消息能走渠道入站链路） |
| `Manager.Stop` | `cron.Stop` → `cancel(ctx)` → `channels.StopAll` → `agents.Stop` → `wg.Wait` → `bus.Close` → `data.Close` | 先停定时任务避免关闭过程再触发消息；再停渠道出站队列；agent 负责 drain/中断在途 turn |
| `agents.Start` | `agent.Init()` → `bus.SubInputMessage` → 启动 `worker` + `inputWorker` → 启动 Background 扩展（SessionRecovery / EventReconcile） | 初始化 agent 在订阅之前，恢复扫描与事件对账开始时客户端已就绪 |
| `agents.Stop` | `stopping=true` → 关订阅/停 worker → `agent.Stop()`（drain 30s 后强制中断）→ 等 Background 收口 | `BeginStop` 先停新任务，`Wait` 等排空 |

`recoveryGate` 关着时，`SessionRecoveryExtension` 不扫描待恢复轮次；`close(recoveryGate)` 放在
ws 启动、`UIBridge.SetTransport` 之后，确保恢复 turn 调用界面工具时传输层存在。

---

## 2. 端到端链路总览

### 2.1 普通入站消息（WebSocket / 企业微信 / 定时任务）

```text
浏览器 chat.send ───→ ws.Server ──────────────→ MessageBus.PushInptMessage
wxcom 私聊 ─────────→ convert + 媒体下载 ─────→ base.Channel.PushInputMessage
wxcom 卡片/反馈 ────→ handler ───────────────→ base.Channel.PushInputEvent（不带策略）
cron 到点触发 ──────→ channel.Manager.PushInputMessage → 来源渠道（未注册渠道直接进总线）
                               ▼
                  base.Channel.PushInputMessage
                    · prepareInbound：白名单校验、回填 Channel/AccountID/defaultAgent
                    · 附带 DelegationPolicy 快照（启用数字分身时）
                               ▼
                  MessageBus.PushInptMessage  (inputs topic)
                               ▼
                  agents.Manager.consume → inputWorker(按源会话串行)
                               ▼
                  processInput → extensions.HandleInput
                    ├─ delegation.Layer.Handle 命中 → 委派/拒绝/停止（消费消息，见 2.2）
                    └─ 返回 false → steer 命令 / UI 事件 / enqueue
                               ▼
                  worker(按 SessionID 串行) → process
                    · resolveAgent（AgentName → 用户默认 agent → default）
                    · mapInputMedia（宿主机 → 容器路径）
                    · beforePrompt：扩展链（恢复等待 → 落库 + 绑 thread → 历史注入）
                    ▼
                  agent.Prompt（codex app-server / 本机 remote agent）
                    └─ 事件 → Manager.handleEvent → EmitEvent → 扩展补充 → MessageBus.PushEvent
                               ▼
                  afterPrompt（落 turn/thread/事件） → finishTurn（finished / terminal error）
```

### 2.2 数字分身入站

```text
wxcom「私聊」→ base.Channel 带 DigitalTwinPolicy → agents.Manager.HandleInput
  → delegation.Layer.Handle
      ├─ 停止命令 → handleStop → tasks.CancelLatest（按 threadKey 停来源 thread）
      └─ tryDelegate → FixedUser / UserMap 得 webUserID → delegation.Bus.Delegate
            → ws.Server.Delegate（或 twinrunner.Executor：无执行器时拉本机页面）
            → Hub.ActiveExecutor(userID) → 生成 taskID/InputMessage（Session=执行会话）
            → MessageBus.PushInptMessage → agents.Manager（同 2.1 常规流程）
            → tasks.Track(task)
  ← 受理回执「已转给在线数字分身，正在执行」
后续：delegation.Manager.Run 订阅事件 → 按 ReqID 收敛 → 终态 Reply 回来源渠道
```

### 2.3 出站事件

```text
agent 事件 → agents.Manager.EmitEvent（路径回写 → 扩展补充）
   → MessageBus.PushEvent (events topic, 非阻塞 fanout)
       ├─ core/ws bridge → conn.Hub → 浏览器（订阅了该 session 的连接）
       ├─ channel.Manager outWorker（按事件会话串行）→ deliverEvent → 渠道 SendMessage / HandleEvent
       └─ delegation.Manager.Run → 数字分身任务 LastText / 终态回发
```

### 2.4 控制链路

| 操作 | 入口 | 传递路径 |
| --- | --- | --- |
| 审批 | ws `chat.approval` / wxcom 模板卡片 | `UIAwareApprover.Approve` → 先 `UIActionApprovalGate.Resolve`（界面动作审批），否则 `agents.Manager.Approve` → `agentForSession` → `agent.Approve` |
| 结构化提问作答 | ws `chat.answer` / wxcom 卡片 | `agents.Manager.AnswerUserInput`（校验请求归属会话）→ `agent.AnswerUserInput` |
| Steer | `/steer` 或运行中的 UI 事件 | `agents.Manager.Steer` / `steerUIEvent` → `agent.Steer` |
| 取消普通会话 | ws `chat.cancel`、wxcom 停止回退 | `agents.Manager.Cancel(sessionID)`（异步）→ `processCancel` → `CancelSession` → `agent.Cancel` |
| 停止数字分身 | 渠道「停止」 | `delegation.Layer.handleStop` → `delegation.Manager.CancelLatest` → `agents.Manager.CancelThread(sessionID, threadKey)` |
| 审批回执回源 | wxcom 卡片按钮 | `channel.Manager.SendText`/`bus.SyncInput` → `internal.Manager.handleSyncInput` → `UIActionApprovalGate.ResolveUIApproval` |

### 2.5 启动恢复与对账

```text
manager.Start → agents.Start → 启动 Background 扩展
  SessionRecoveryExtension.loop（等 recoveryGate 打开）
    → 扫描 TurnListRecoverableByAgent（默认 7 天内）
    → 每个会话串行：InspectTurn 回读状态
         completed        → 补写答案/回发（含数字分身结果）→ 结束
         failed           → 标记失败/回发失败
         inProgress+Active→ 跳过（别处仍在跑）
         interrupted/残留 → reconcileTurn 补事件 → continueTurn 续跑（挂原 thread/逻辑 turn）
    → 恢复期间普通消息在 BeforePrompt 等同 session 恢复完成
  EventReconcileExtension（Background）：启动扫描「started 缺 completed」的事件，回读 app-server 补写；
       之后每轮 AfterPrompt 也有 Enqueue 入口，按 thread 合并、退避重试
```

---

## 3. 关键分支点速查

| 位置 | 分支 | 去哪看 |
| --- | --- | --- |
| `agents.Manager.processInput` | 入站扩展先过：数字分身分流（`Layer.Handle` 返回 true 即消费）；`/steer` 走 `Steer`；`<ui_events>` 且会话运行中 → `agent.Steer`；其余 `enqueue` | `internal/agents/manager.go`、`internal/delegation/delegation.go` |
| `agents.Manager.enqueue` | 同会话已有运行/排队 → 发非终态 busy 事件；超排队上限 → terminal「请求繁忙」 | `internal/agents/manager.go` |
| `agents.Manager.resolveAgent` | `AgentName` 命中且归属匹配 → 用户默认 agent（如本机 profile）→ 全局 default；都不行报错 | `internal/agents/manager.go` |
| `agents.Manager.beforePrompt` | 任一扩展返回错误 → 跳过 Prompt，`AfterPrompt(err)` + `finishTurn(err)` 发 terminal error | `internal/agents/manager.go` |
| `agents.Manager.finishTurn` | `err != nil` → terminal error；否则 `finished` | `internal/agents/manager.go` |
| `agents.Manager.CancelThread` | 队列里 threadKey 匹配 → `Worker.Remove`；运行中匹配 → `Cancel`；恢复续跑登记匹配 → `Cancel`；其它 thread 不动 | `internal/agents/manager.go` |
| `delegation.Layer.Handle` | 策略空/未启用 → false；停止命令（定时任务除外）→ 取消；否则 `tryDelegate` | `internal/delegation/delegation.go` |
| `delegation.tryDelegate` | 私聊限制 / 白名单 / 空正文 / FixedUser 与 UserMap 缺失 / 执行器错误分类：可降级错误在 `FallbackToAgent` 时回普通助手并写 `delegation_fallback`，其余直接失败 | `internal/delegation/delegation.go` |
| `delegation.Manager.HandleEvent` | 只认 `event.ReqID` 命中任务；`message_completed` 累积、`error` 仅 terminal 生效、`user_input`/`approval` 走人工介入、`finished` 回发 | `internal/delegation/manager.go` |
| `SessionExtension.BeforePrompt` | `/new` 强制新 thread；否则按 `messages.ThreadKey(sessionID, input)` 取 TTL 内最近 thread；无则新 thread | `internal/agents/ext/session.go` |
| `SessionRecoveryExtension.recoverOne` | completed / failed / inProgress+Active / 其它 → 续跑 | `internal/agents/ext/session_recovery.go` |
| `channel.Manager.deliverEvent` | 显式 `thread_bindings` 优先，否则来源 Channel；消息类事件 `SendMessage`，其余 `HandleEvent` | `internal/channel/manager.go` |
| `base.Channel.prepareInbound` | 白名单拒绝（`ErrSenderNotAllowed`）；回填 Channel/AccountID；应用 default agent | `internal/channel/base/base.go` |
| `wxcom.handleMessage` | 白名单拒绝 → 回 Markdown 提示；正常 → `PushInputMessage` | `internal/channel/wxcom/handler.go` |
| `internal.Manager.InitFromConfig` | agent 名重复/默认 agent 不存在/配置解析失败 → 报错退出；成功创建 workspace/tmp 与 PathMapper | `internal/manager.go` |
| `internal.Manager.handleSyncInput` | 审批类事件 → `UIActionApprovalGate.ResolveUIApproval`，其余忽略 | `internal/manager.go` |

---

## 4. 配置与热更新

- 配置源：`buibui.json`（file）或 DB active revision（`runtime_config_source=db`），由
  `core/wiring.LoadRuntimeConfig` 统一加载；DB 模式下 `config.Service` 管理 revision / 激活 / 审计。
- 热更新（`core/wiring/hot_apply.go` 的 `RuntimeHotApplier`，仅 DB 模式 + admin API）：
  - `delegation.enabled` → `wsServer.SetDelegationEnabled`；
  - `channels.thread_bindings` → `channel.Manager.ReplaceThreadBindings`；
  - wxcom 各账号 `digital_twin` → `channel.Manager.ApplyDigitalTwinPolicy`；
  - `mcp_server.user_map` → `mcp.SetUserMap`；
  - 其余字段（agent/ws/端口等）重启生效，`PendingRestart` 标记。
- File 模式下 `SIGHUP` 仅重读 wxcom 数字分身开关（`wiring.ReloadWxComDigitalTwinSwitches`），
  不重建账号、不热更其它配置。

---

## 5. 扩展指引

| 需求 | 落点 |
| --- | --- |
| 新增渠道 | 实现 `channel/base.IChannel` + `IFactory` 并在 `init()` 注册；`channel/config` 加配置；`core/config` 与 `core/wiring/channel.go` 做配置转换；入站统一走 `base.Channel.PushInputMessage` |
| 新增数字分身执行器 | 实现 `delegation.Executor`（`Delegate`/`CancelLatest`），在 `wiring.RegisterWebDelegation` 或启动处 `delegation.Bus.Register(kind, exec)`；恢复实现 `delegation.Resumer` 并 `manager.SetDelegationResumer` |
| 新增 agent 实现 | 实现 `common.IAgent`（参考 `codex.Agent` / `remote.Agent`）；注册进 `agents.Manager`；如需历史/对账能力实现 `TurnInspector` / `TurnSnapshotReader` / `TurnEventReader` |
| 新增扩展 | 实现 `agents.Extension`（可嵌 `BaseExtension`、`ExtensionFuncs`），在 `internal.New` 的 `exts` 列表按顺序插入；注意扩展被多个会话并发调用 |
| 新增动态工具 | 实现 `tools.Tool` 并 `agent.RegisterTool(namespace, desc, t)` / `RegisterToolGroup`；工具通过 `state *common.AgentMessage` 获取会话与委派来源 |
| 新增入站消息类型 | 优先通过 `messages` 加字段 + `channel` 归一化，沿现有 `PushInputMessage` 链路走，不绕过总线/扩展 |

---

## 6. 代码索引

| 文件 | 作用 |
| --- | --- |
| `internal/manager.go` | 根 Manager：New 总装、InitFromConfig、AttachTools、Start/Stop、路径映射、`handleSyncInput` |
| `core/wiring/startup.go` | 运行时配置加载（file/db）、admin server 启动 |
| `core/wiring/agent.go` / `channel.go` | core 配置 → internal 配置转换；`UIAwareApprover` |
| `core/wiring/delegation.go` | 数字分身执行器注册（ws / twinrunner）与 Resumer |
| `core/wiring/hot_apply.go` | DB 模式热更新（数字分身开关、绑定、用户映射） |
| `internal/agents/manager.go` | 入站调度、Worker、扩展窗口、事件发布、取消/审批/Steer |
| `internal/delegation/delegation.go` | 入站分流层（委派/拒绝/停止/降级） |
| `internal/delegation/manager.go` | 任务跟踪、结果收敛、按 threadKey 停止、恢复 |
| `internal/channel/manager.go` | 通道注册、出站 worker、绑定、内部触发出站 |
| `internal/common/bus.go` | 消息总线（inputs/events/logs、同步入口） |
| `internal/db/session.go` | 会话存储接口与自动迁移/回填 |
