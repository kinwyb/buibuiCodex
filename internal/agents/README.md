# internal/agents — agent 编排与扩展

`internal/agents` 是运行时的编排核心：订阅消息总线上的入站消息、按会话串行调度、解析目标 agent、
执行 `Prompt`、把事件发布回总线，并通过「扩展窗口（Extension）」把会话落库、历史注入、恢复、对账等
能力外挂在核心之外。

```text
internal/agents/
├── manager.go       Manager：入站调度、Worker、扩展窗口、事件发布、控制（Cancel/Approve/Steer）
├── extension.go     Extension 窗口接口 + BaseExtension / ExtensionFuncs / Background
├── config.go        ManagerConfig：provider/model 继承、MCP 合并、agent 配置解析
├── codex/           服务端 Codex agent（app-server 进程、thread/turn、动态工具）
├── ext/             扩展实现：会话/历史/元数据/事件补充/事件恢复/事件对账/会话恢复/UI 事件
├── remote/          本机 agent 反向连接（Hub + remote.Agent + protocol）
└── tools/           动态工具：Tool/ToolGroup/Registry、UIBridge、ui_* 工具、审批门、send_file
```

---

## 1. Manager 的数据结构

| 字段 | 含义 |
| --- | --- |
| `agents map[string]common.IAgent` / `defaultAgent` | 已注册 agent 与全局默认 agent |
| `userDefaultAgent(userID)` | 用户级默认 agent 解析（`main.go` 注入 `remoteHub.DefaultAgentID`，用于本机 profile 优先） |
| `exts []Extension` | 扩展链，顺序即调用顺序（在 `internal.New` 注册） |
| `running map[string]*turnRun` | sessionID → 正在运行的轮次（含 agent 与 `state`） |
| `pending map[string]int` | sessionID → 排队中的消息数 |
| `sessionTurns map[string]trackedTurn` | 非 Worker 入口（恢复续跑、未知 turn）当前 turn 的 `{agent, threadKey}`，供审批/取消/Steer 路由与按线程取消 |
| `worker *common.Worker[*AgentMessage]` | 主调度 Worker：按 **SessionID** 串行、跨会话并发 |
| `inputWorker *common.Worker[*InputMessage]` | 入站分发 Worker（8 并发）：按**源会话**串行，避免扩展里等执行器上线阻塞总消费 |
| `cancelPending / cancelNotify` | 取消请求集合 + 唤醒信号（session 级去重） |
| `pathMappers map[agentID]*files.PathMapper` | 入站/出站媒体路径映射（宿主机 ↔ 容器） |

默认调度参数：`workers=5`、`maxBurstPerKey=10`、排队上限由 `internal.New` 传入（默认单会话 32 / 全局 1024）。

---

## 2. 入站调度链路（核心）

```text
MessageBus.inputs ──consume──> inputWorker.Push(msg)            // key = msg.Key() = 源 Sender.SessionID()
   │
   ▼ processInput(ctx, msg)
   1. handleInput：按注册顺序调用扩展 HandleInput
        · 扩展返回 true  → 消息被消费（如数字分身 Layer.Handle：委派/拒绝/停止），结束
   2. parseSteerCommand（"/steer xxx"）→ steerInbound（直接注入当前运行 turn，不进队列）
   3. messages.HasUIEventContent(msg.Content) && IsSessionRunning(session)
        → steerUIEvent（Steer 进当前 turn，失败回退 enqueue）
   4. enqueue(state)
        · busy = running[session] != nil || pending[session] > 0
        · worker.Push(state)
        · Push 失败（排队上限）→ publishBusyRejected：terminal EventError「请求繁忙,请稍后再试」
        · Push 成功且 busy 且非 UI 事件 → publishBusyNotice：非 terminal EventError
          EventID=busy_<reqID>「上一任务处理中,本次请求已进入队列等待后续执行...」
   ▼ worker（同 SessionID 串行）→ process(state)
   1. leavePending(session)
   2. resolveAgent(msg)                      // 见 §3 分支
   3. mapInputMedia(agentID, msg)            // 宿主机路径 → 容器路径（MoveFileToContainer）
   4. markRunning(run) + EventHandler = handleEvent
   5. beforePrompt(run)                      // 扩展链；返回错误 → afterPrompt(err) + finishTurn(err)
   6. err = agent.Prompt(ctx, state)         // 阻塞到 turn 完成 / 被取消 / ctx 取消 / Stop
   7. afterPrompt(run, err)                  // 扩展收尾（落 turn/thread、补发丢失事件）
   8. finishTurn(run, err)                   // err → terminal EventError；否则 EventFinished
```

`AgentMessage` 的 `Key()` 就是 `SessionID`，所以同一会话严格串行（先进先出），不同会话并行。
`maxBurstPerKey` 防止热点会话长期占住 worker 线程：同一 key 连续处理 N 条后让出，重新入队。

### 2.1 `resolveAgent` 分支

```text
userID := msg.Sender.SenderID
1. msg.AgentName 非空且已注册、归属校验通过（agentUsableBy：共享 agent Owner 为空，或 Owner==userID）
2. 否则：userID 非空 且 m.userDefaultAgent 有值 → 该 agent（同样校验归属）
3. 否则：m.defaultAgent
4. 都为空 → 返回 error "no agent available"（process 里发 terminal EventError：失败：no agent available）
最后回填 msg.AgentName = 选中 agent 的 ID
```

### 2.2 事件链路

```text
agent 内部事件 → state.EventHandler(event) → handleEvent(run, event)
   · event.Type != "" 时 ChunkIndex = run.seq.Add(1)
   → EmitEvent(ctx, state, agent, event)
        · mapEventMedia：出站媒体 容器路径 → 宿主机路径
        · 按注册顺序调用每个扩展 SupplementEvent（元数据/UI 事件/恢复跟踪/落库/对账）
        · event.Type == ""（仅供落库的内部原始事件）到此结束，不发布
        → publishEvent → MessageBus.PushEvent
```

- 原始协议事件（codex JSON-RPC 通知等）走另一条旁路：`Agent.SetRawEventHandler(m.RecordRawEvent)`
  → 依次分发给实现 `RawEventRecorder` 的扩展（`SessionExtension.RecordRawEvent` 落 `turn_events`），
  不发布到总线。
- 无法路由到运行中 turn 的历史事件（迟到/恢复后重放）：`codex.Agent` 调
  `Manager.resolveUnknownTurnState` → 扩展链里实现 `UnknownTurnStateProvider` 的（`SessionExtension`）
  从历史重建 `state` 并接上统一事件出口，同时 `TrackSessionTurn` 供审批/提问路由。

---

## 3. 扩展窗口（Extension）

接口见 `internal/agents/extension.go`；所有方法可选，嵌入 `BaseExtension` 或使用 `ExtensionFuncs`。

| 窗口 | 时机 | 说明 |
| --- | --- | --- |
| `HandleInput(ctx, msg) bool` | 入站消息进入调度前 | 返回 true 表示消费（数字分身分流）；可改写 `msg.AgentName` 等后返回 false |
| `BeforePrompt(ctx, state, agent) error` | 调 `agent.Prompt` 之前 | 恢复等待、落库、读取/绑定 thread、注入历史；返回错误中止本轮并发 terminal error |
| `SupplementEvent(ctx, state, agent, event)` | 每个事件发布前 | 原地补充/改写事件；不要在这里同步触发 `state.EventHandler`（避免递归） |
| `AfterPrompt(ctx, state, agent, err)` | `agent.Prompt` 返回后 | 落 turn/thread、清理、补发缺失事件（通过 `state.EventHandler` 走完整链路） |
| `OnCancel(ctx, state, agent)` | `CancelSession` 成功、且该 session 有运行 turn 时 | 标记 interrupted 等 |

可选能力接口：

- `RawEventRecorder`：接收原始协议事件落库；
- `UnknownTurnStateProvider`：从历史重建未知 turn 的 state；
- `Background`：`Start` / `BeginStop` / `Wait`，用于恢复扫描、事件对账等后台任务。

### 3.1 注册顺序（`internal.New`）

| # | 扩展 | 窗口 | 职责 |
| --- | --- | --- | --- |
| 1 | `ext.UIEventExtension` | SupplementEvent | 把 `userMessage` 里携带的 `<ui_events>` 批次改写成 `ui_event` 工具调用事件（`EventToolStart/Completed`） |
| 2 | `ExtensionFuncs{HandleInputFn: delegation.Layer.Handle}` | HandleInput | 数字分身分流/拒绝/停止，命中即消费 |
| 3 | `ext.SessionRecoveryExtension` | Background + BeforePrompt | 启动恢复扫描；`BeforePrompt` 等同一 session 的恢复完成，避免争用 thread |
| 4 | `ext.SessionExtension` | BeforePrompt / SupplementEvent / AfterPrompt / OnCancel / RawEventRecorder / UnknownTurnStateProvider | 会话+请求+thread+turn+事件落库、thread 绑定、token 用量 |
| 5 | `ext.HistoryExtension` | BeforePrompt | 新 thread 首轮按 `messages.ThreadKey` 取该作用域最近 thread 的 jsonl，注入 `<history>`（最大轮数默认 5） |
| 6 | `ext.MetadataExtension` | SupplementEvent | 补 `agent`、`thread_id`、token 用量元数据 |
| 7 | `ext.EventSupplementExtension` | SupplementEvent + AfterPrompt | 非交互渠道（未 `MarkInteractive`）收到 `user_input` 时自动以空答案落掉，避免挂死 |
| 8 | `ext.EventRecoveryExtension` | SupplementEvent + AfterPrompt | 跟踪未收敛 item；轮次结束回读 app-server 补发 `completed`，失败用增量文本兜底 |
| 9 | `ext.EventReconcileExtension` | Background + RecordRawEvent + AfterPrompt | 启动后扫描「started 缺 completed」的事件，回读快照补写；线程级合并 + 退避重试 |

### 3.2 SessionExtension（最关键）

- `BeforePrompt`
  1. `SessionSave` 写会话（sessionID / channel / account / chat / user）；
  2. `RequestSave` 写轮次（reqID、问题/媒体、agent、委派的 `SourceChannel/SourceAccountID/Delegation` JSON，状态 running）；
  3. `/new ` 前缀 → 清空 thread + `NoHistory`；否则若无显式 thread：
     `LastThread(messages.ThreadKey(state.SessionID, input), agent)`，1 小时 TTL 内复用并标 `auto_thread`；
  4. 若 thread 已知 → `TurnSave` 立即写 `ThreadID`（崩溃后可恢复）。
- `SupplementEvent` / `RawEventRecorder`：事件落库（按会话串行后台队列）、token 用量更新；
  收尾帧等本会话队列排空，保证历史可读。
- `AfterPrompt`：`ThreadSave(ThreadID, SessionID, ThreadKey, Agent)` → `TurnSave`（TurnID/RunTurnID/Answer/完成时间）
  → `TurnRecoveryUpdate`（completed/failed/interrupted）。
- `OnCancel`：把取消的轮次标 `interrupted`。
- `ResolveUnknownTurnState`：按 `turn_id` 从 `SessionTurn`/`TurnEvent` 重建 state（见 `session.go` 末尾）。

`ThreadKey` 规则（`internal/common/messages/thread_key.go`）：

```text
普通消息：     threadKey = sessionID
数字分身委派： threadKey = "delegation:" + hex(sha256(sessionID \0 channel \0 accountID \0 chatID \0 senderID)[:16])
```

因此同一执行器 session（`ws_<U>_twin_<viewer>`）下，不同来源账户各自一条 Codex thread；
同来源 1 小时内复用；`HistoryExtension` 的历史注入、`CancelThread` 的停止都按同一 key。

### 3.3 SessionRecoveryExtension

状态机（启动后、`recoveryGate` 打开后扫描，默认 7 天内、每 agent 最多 3 次）：

```text
TurnListRecoverableByAgent → latestPerThread（同一 thread 只取最新一条）→ recoverOne：
  attempts >= max          → failRecovery（回发失败原因）
  InspectTurn(thread, run) → completed  → reconcileTurn → finalizeCompleted（补答案，委派任务补回发）
                           → failed     → reconcileTurn → failRecovery
                           → inProgress && Active → 跳过（别处仍在跑）
                           → interrupted / 残留 → reconcileTurn → continueTurn（恢复提示词续跑）
continueTurn:
  buildState（保留 Delegation、ThreadID、原逻辑 TurnID）
  TrackSessionTurn(session, agent, ThreadKey)
  resumeDelegation（数字分身任务：确保执行器在线并重新 Track）
  agent.Prompt（恢复提示词，挂回原逻辑 turn）
  落 TurnID/RunTurnID/Answer；成功发 EventFinished，失败发 terminal EventError
```

同一 session 恢复期间，普通消息在 `BeforePrompt` 的 `WaitSession` 等待（`ready` 门 + session 通道）。

### 3.4 EventRecoveryExtension / EventReconcileExtension

- 事件恢复（单轮内）：`SupplementEvent` 记录开始事件与增量文本；`AfterPrompt` 时仍未收到 completed 的
  item：先 `ReadTurnEvents` 回读真实 completed，再以累计文本兜底，经 `state.EventHandler` 补发。
- 事件对账（跨重启）：`Start` 后扫描 `TurnEventOpenTurns`（started 无 completed），按 thread 合并调度；
  `ReconcileTurn` / 读取 `ReadTurnSnapshot` 补写 `item/completed` 原始事件；失败按退避表重试，
  超过 `maxAge`（默认 1h）放弃。`SessionRecoveryExtension` 在恢复收尾/续跑前也会调用它。

---

## 4. 控制链路

| 方法 | 说明 |
| --- | --- |
| `Cancel(sessionID)` | 异步：写入 `cancelPending` 并唤醒 `processCancel`（去重），由协程调用 `CancelSession` |
| `CancelSession(sessionID) bool` | 同步：`agentForSession` → `agent.Cancel(ctx, sessionID)`；成功且该 session 正在运行 → 调扩展 `OnCancel` |
| `CancelThread(sessionID, threadKey) bool` | 数字分身按 thread 停止：① `worker.Remove` 移除队列中 threadKey 匹配的消息并扣 `pending`；② `running` 的 threadKey 匹配 → `Cancel`；③ `sessionTurns` 里恢复续跑登记的 threadKey 匹配 → `Cancel`；同一 session 其它 thread 不动 |
| `Approve(sessionID, approvalID, decision)` | 校验 accept/reject → `agentForSession` → 若 agent 实现 `sessionScopedRequest` 则校验 `RequestBelongsTo`（防串号）→ `agent.Approve` |
| `AnswerUserInput(sessionID, requestID, answers)` | 同上，`answers` 为空表示跳过 |
| `Steer(ctx, state)` | `agentForSession(state.SessionID)` → `agent.Steer` |
| `SessionStatus(sessionID)` / `IsSessionRunning` | 运行/排队快照（`running` 的 reqID 与 `pending` 数） |
| `TrackSessionTurn(sessionID, agent, threadKey)` | 恢复续跑/未知 turn 的登记；`agent=nil` 清除 |

`agentForSession` 顺序：`running[sessionID].agent`（Worker 轮次）→ `sessionTurns[sessionID].agent`
（恢复续跑/未知 turn）→ `defaultAgent`。

---

## 5. 子包

### 5.1 codex/ — 服务端 Codex agent

- `Agent`（`internal/agents/codex/agent.go`）：实现 `common.IAgent`；持有 `proc.Process`（本地进程或 docker）、
  已初始化的 `client`、工具注册表 `tools.Registry`；`turns map[sessionID]*localTurn` 定位运行中的 turn。
- `Init`：初始 app-server 进程与客户端（`initProcess`）；`Prompt`（§2）：
  `beginTurn` → `openThread`（有 `thread_id` 则 resume，无则 `startThread` 并把新 threadID 写回
  `Input.Metadata`）→ `turn.Start`（写入 `turn_id` / `root_turn_id`，恢复时带 `recovery_turn_id`）
  → `registerTurn` → 等 `completed` / `ctx.Done` / `stopSignal`。
- 动态工具：`RegisterTool/RegisterToolGroup` → `dynamicTools()` 随 `thread/start` 下发；
  执行在 `toolSem`（默认并发 4）下进行，避免占住 RPC 读循环。
- 控制：`Approve` / `AnswerUserInput` / `Steer`（按 session 找到 turn）/ `Cancel`（`turn.Interrupt`）/
  `RequestBelongsTo`（按 session 校验请求归属）/ `Stop`（drain 30s，超时中断并强制释放）。
- 回读能力：`InspectTurn`（恢复状态）、`ReadTurnSnapshot`（对账快照）、`ReadTurnEvents`（补事件）、`Skills`。
- 其它文件：`client.go` / `thread.go` / `turn.go` / `eventHandler.go` / `agent_local.go`（本机 codex 模式）、
  `proc/`（子进程与 docker 启动）、`rpcitem/`（app-server 协议类型）。
- **不管理会话生命周期**：thread 复用/绑定/历史/恢复都在 `agents/ext`；`Agent` 只执行本轮。

### 5.2 ext/ — 扩展实现

见 §3.1 表格与 §3.2–3.4。文件对应：

| 文件 | 扩展 |
| --- | --- |
| `ui_event.go` | `UIEventExtension` |
| `session.go` / `history.go` | `SessionExtension` / `HistoryExtension` |
| `metadata.go` / `supplement.go` | `MetadataExtension` / `EventSupplementExtension` |
| `event_recovery.go` / `event_reconcile.go` | `EventRecoveryExtension` / `EventReconcileExtension` |
| `session_recovery.go` | `SessionRecoveryExtension` |
| `turn_ids.go` | 从 metadata 读逻辑 TurnID/RunTurnID |

### 5.3 remote/ — 本机 agent 反向连接

- `Hub`：每个用户最多一条本机连接；一条连接承载多个 profile，每个 profile 包装成 `remote.Agent`；
  同用户新连接顶掉旧连接；断线宽限期 60s，同 `ClientID` 重连复用原连接状态并重投帧去重（`seq`）。
  握手流程：`hello` → 服务端分配 `local:<userID>:<profile>` → 注册进 `agents.Manager` → `hello.ack`。
- `Agent`：实现 `common.IAgent`（`Prompt` 发 `turn.start`，上行 `turn.event`/`turn.completed` 归一化为
  `messages.Event`；`Steer`/`Cancel`/`Approve`/`AnswerUserInput` 发对应下行帧）；按
  `reqID / sessionID / approvalID / requestID` 四张表路由；只挂 `uiGroup` 工具（本机文件通过
  `/ws/agent/files` 上传换 fileID），不挂 `send_file` 与 `task_*`。
- `protocol/`：`Envelope`、`Hello`、`TurnStart`、`TurnEvent`、`ApprovalRespond` 等帧定义。
- 默认 agent 解析：`Hub.DefaultAgentID(userID)` 经 `Manager.SetUserDefaultAgentResolver` 注入。

### 5.4 tools/ — 动态工具

- `Tool` / `ToolGroup` / `Registry`：工具声明（Name/Description/Parameters/Execute）与按命名空间分组的注册表。
- `UIBridge`：工具与 ws 传输层解耦的中转（工具在 agent 创建时注册，ws 启动后才 `SetTransport`）；
  `UITransport` 提供 `RequestChannel / Request / RequestTarget`。
- `ui_observe / ui_act / ui_navigate`（`UIGroup`）：向浏览器下发界面请求并等回执；`ui_act` 遇到
  `pendingApproval` 时阻塞走 `UIActionApprovalGate.Wait`，经来源渠道（或当前 Web 会话）确认后再执行。
- `UIActionApprovalGate`：审批 ID `ui-<nanos>-<seq>`，TTL 5 分钟；`Resolve`（Web 会话回执）、
  `ResolveUIApproval`（渠道回执）、`Wait`（阻塞等待）；内部未命中时回退到 agent 自带审批
  （`wiring.UIAwareApprover`）。
- `SendFileTool`：按容器路径转宿主机路径，经 `bus.SyncEvent(SyncEventTypeSendFile, ...)` 调来源渠道
  `HandleRequest` 发送；数字分身场景额外回源 `state.Input.Delegation.Origin`（先给 Web 旁路观测）。

---

## 6. 关键分支点速查

| 场景 | 行为 | 位置 |
| --- | --- | --- |
| 入站扩展返回 true | 消息被消费，不再走常规流程（数字分身委派/拒绝/停止） | `processInput` |
| 同会话忙 | 新消息入队 + 非终态 busy 事件（不结束任务）；超限则 terminal「请求繁忙」 | `enqueue` |
| `/steer` 命令 | 直接注入当前运行 turn；失败发错误事件 | `parseSteerCommand` / `steerInbound` |
| `<ui_events>` 且会话运行中 | `agent.Steer` 注入当前 turn；失败回退入队 | `processInput` / `steerUIEvent` |
| `AgentName` 不在或不属于该用户 | 记 warn，回退用户默认/全局 default | `resolveAgent` |
| 无可用 agent | terminal EventError「失败：no agent available」 | `process` / `publishError` |
| `BeforePrompt` 出错 | 跳过 `Prompt`，`AfterPrompt(err)` + terminal EventError | `process` |
| `Prompt` 出错 | `finishTurn` 发 terminal EventError「失败：…」 | `finishTurn` |
| `Prompt` 返回 nil | `finishTurn` 发 `finished` | `finishTurn` |
| 取消运行中的 turn | `Cancel` → `CancelSession` → `agent.Cancel`；`OnCancel` 扩展把轮次标 interrupted | `CancelSession` |
| 取消排队中的消息（数字分身按 thread） | `CancelThread` → `Worker.Remove`，不触发 agent 取消 | `CancelThread` |
| 审批/提问 requestID 不属于该 session | 拒绝并报错（防多会话共用 agent 串号） | `Approve` / `AnswerUserInput` |
| 未知 turn 事件 | `resolveUnknownTurnState` 重建 state 并接事件出口 | `resolveUnknownTurnState` |
| 非交互渠道 user_input | `EventSupplementExtension` 自动空答落掉 | `ext/supplement.go` |
| 新 thread 无历史文件 | `HistoryExtension` 返回空，不注入 | `ext/history.go` |

---

## 7. 测试与扩展提示

- 单元测试：`internal/agents/manager_test.go`（调度/事件/取消/审批/CancelThread）、`helper_test.go`
  （`fakeAgent`、`newDelegatedTestInput`、`waitFor`）；`ext/*_test.go` 用临时 SQLite 覆盖会话/历史/恢复/对账；
  `remote/*_test.go` 覆盖握手/宽限期/去重。
- 新增扩展：实现 `Extension`（嵌入 `BaseExtension`），在 `internal.New` 的 `exts` 列表中按语义位置插入；
  同一扩展会被多个会话并发调用，内部状态需自行加锁。
- 新增 agent 实现：实现 `common.IAgent`（可另实现 `AgentInfoProvider` 供用户过滤、`TurnInspector` /
  `TurnSnapshotReader` / `TurnEventReader` 接入恢复与对账），注册进 `agents.Manager` 即可复用整套扩展开销。
- 线程隔离：所有"选/存 thread"的代码必须经 `messages.ThreadKey(sessionID, input)`，不要直接拿
  `SessionID` 查 `LastThread`，否则多来源委派会串上下文。
