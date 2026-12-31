# internal/delegation — 数字分身接入层

把「外部渠道（如企业微信）」的消息按策略分流到「数字分身执行器（在线 Web 页面 / 本机 runner）」，
并负责任务登记、结果收敛回发、按来源（thread 作用域）停止与重启恢复。

```text
internal/delegation/
├── delegation.go   Layer：入站分流层（停止命令 / 尝试委派 / 降级 / 回执）
├── bus.go          Bus：按 ExecutorType 注册与路由执行器（默认 web）
└── manager.go      Manager：任务表、事件收敛、结果回发、停止、恢复
```

它**不依赖具体渠道和执行器**：渠道只把策略快照（`DigitalTwinPolicy`）挂在入站消息上；
执行器只实现 `Executor` / `Resumer`。

---

## 1. 接口

```go
// 执行器（ws.Server / twinrunner.Executor / 未来 RPA 等）
type Executor interface {
    Delegate(ctx, *messages.DelegationRequest) (*messages.DelegationResult, error)
    CancelLatest(ctx, executor messages.ExecutorType, origin messages.DelegationOrigin) (bool, error)
}

// 取消常规 agent 会话处理（*agents.Manager 实现）
type Canceler interface {
    Cancel(sessionID string)
    CancelThread(sessionID, threadKey string) bool   // 只取消该 thread 的运行/排队/恢复 turn
}

type TextSender interface {   // channel.Manager 实现
    SendText(ctx context.Context, channelName, chatID, content string) error
}

// 重启恢复（*delegation.Manager 同时实现 Recovery；执行器适配层实现 Resumer）
type Recovery interface {
    ResumeDelegation(ctx, ResumeRequest) (messages.DelegationContext, error)
    ReplyDelegation(ctx, origin messages.DelegationOrigin, content string) error
}
type Resumer interface {
    ResumeDelegation(ctx, ResumeRequest) (messages.DelegationContext, error)
}

// 任务起止观察者（如 twinrunner.Observer 的空闲回收）
type TaskObserver interface {
    TaskStarted(userID string)
    TaskEnded(userID string)
}
```

接线关系（`internal.New` / `main.go`）：

```text
Layer.executor = delegation.Bus（内部注册 ExecutorWeb → ws.Server 或 twinrunner.Executor）
Layer.canceler = agents.Manager
Layer.text     = channel.Manager
Layer.tasks    = delegation.Manager
Manager.canceler = agents.Manager
Manager.observer = twinrunner.Observer（main.go SetDelegationTaskObserver）
Resumer          = wiring.RegisterWebDelegation 返回，main.go SetDelegationResumer 注入
```

---

## 2. 入站分流：`Layer.Handle`

入口：`agents.Manager.processInput → 扩展 HandleInput → Layer.Handle(ctx, msg)`。

```text
Handle(msg):
  policy := msg.DelegationPolicy
  if policy == nil || !policy.Enabled:      return false          // 走常规 agent 流程
  if 非定时任务 && isStopCommand(content):  return handleStop()    // "停止"/"stop"/"/stop"
  return tryDelegate(msg, policy)
```

`tryDelegate` 分支顺序（顺序即优先级）：

| # | 条件 | 结果 |
| --- | --- | --- |
| 1 | `executor == nil` | 回「数字分身服务当前不可用」，消费 |
| 2 | `policy.PrivateChatOnly && ChatType != Direct` | 回「数字分身当前仅支持私聊」，消费 |
| 3 | 正文为空（纯媒体等） | 返回 false，交回常规流程继续 |
| 4 | `AllowedSenders` 非空且不含 `SenderID` | 回「你当前没有数字分身使用权限」，消费 |
| 5 | `FixedUser`（优先）；为空时 `UserMap[SenderID]`（未配置则用 SenderID）；结果为空 | 回「未找到你的 Web 账号绑定，请联系管理员」，消费 |
| 6 | `executor.Delegate` 出错 | 见下方「离线降级」 |
| 7 | 成功 | 以流式消息占位受理文案（`AckText`，默认「已转给在线数字分身，正在执行」）；`tasks.Track(...)`；消费 |

`DelegationRequest` 字段：`UserID(=webUserID) / Executor(web) / Mode(policy.Mode) / Content / Media /
AgentName / Origin(=delegationOrigin(msg))`。

`delegationOrigin(msg)` = `{Channel, AccountID, ChatID, SenderID, MessageID}`，是后续结果回发与停止的
唯一来源标识。

**受理气泡原地覆盖**：通道实现 `StreamReplySender`（企业微信智能机器人）时，受理文案以流式消息
（原消息 `MessageID` 即 `req_id`、`streamID = <req_id>_dt`、`finish=false`）占位；结果、失败、人工确认、
停止到达时用同一 `streamID` + `finish=true` 覆盖同一条气泡，不再另发消息。通道不支持流式、发送失败或
超过企业微信 10 分钟更新窗口时，退回 `SendText` 补发一条文本（原气泡无法撤回）。

### 2.1 离线降级（关键分支）

只有「分身当前不可用」类错误才允许降级为普通助手（`policy.FallbackToAgent` 且有 `OfflineFallback=agent`），
其余（配置/权限/模式）直接失败：

| 错误 | 文案 | 可降级 |
| --- | --- | --- |
| `ErrTwinOffline` | 分身不在线，请打开本机助手并启用数字分身 | 是 |
| `ErrTargetUnavailable` / `ErrExecutorUnavailable` | 当前没有在线数字分身，请先登录 Web 系统并开启分身模式 | 是 |
| `ErrRunnerUnavailable` / `ErrRunnerOpenFailed` / `ErrRunnerCapacityExhausted` / `ErrRunnerReadyTimeout` | 对应 runner 文案 | 是 |
| `ErrDelegationDisabled` | 数字分身未启用 | 否 |
| `ErrIdentityInvalid` | 未找到你的 Web 账号绑定，请联系管理员 | 否 |
| `ErrExecutorModeUnsupported` | 当前在线数字分身不支持可操作模式，请刷新 Web 系统后重试 | 否 |
| 其它 | 数字分身暂时不可用，请稍后再试 | 否 |

可降级时：回一条 `delegationFallbackNotice(reason)`，把原因写入 `msg.Metadata[delegation_fallback]`，
返回 **false** 让消息继续走常规 agent（定时任务不降级）。

---

## 3. 停止：`handleStop`

```text
handleStop(msg):
  origin = delegationOrigin(msg)
  1. tasks.CancelLatest(origin)            // 见 §4.3：按来源（threadKey）停全部活动任务
     handled → 各任务受理气泡覆盖为「已停止当前数字分身任务」（无气泡可覆盖时补发一条文本），消费
  2. executor.CancelLatest(web, origin)    // 兜底：执行器侧转回 Manager.CancelLatest
     handled → 回「已停止当前数字分身任务」，消费
  3. canceler.Cancel(msg.Sender.SessionID())  // 普通会话取消（来源渠道自己的会话）
     回「已停止当前处理」，消费
```

- 定时任务消息带 `metadata.task_id`，内容为「停止」时不会被当成停止命令（照常委派）。
- `CancelLatest` 只匹配来源相同的任务（`sameDelegationOrigin`：Channel/AccountID/ChatID/SenderID），
  逐个 `canceler.CancelThread(task.SessionID, task.Origin.ThreadKey(task.SessionID))`：
  - 该来源 thread 正在运行 → 中断 turn；
  - 该来源 thread 排在队列中 → 从会话队列移除，不再执行；
  - 重启恢复续跑中的同 thread turn → 同样中断；
  - 同一执行器 session 下其它来源的 thread 不受影响。
- 方法名 `CancelLatest` 是历史兼容名（`ws.Server.DelegationTasks` 接口未改），语义已是"停该来源 thread 的全部活动任务"。

---

## 4. `Manager`：任务生命周期

```go
type Task struct {
    ReqID     string                       // = InputMessage.ID = Event.ReqID
    UserID    string                       // Web 用户
    SessionID string                       // 执行器会话（ws_<U>_twin_<viewer>）
    Origin    messages.DelegationOrigin    // 来源渠道会话
    LastText  string                       // 最近一条非空 message_completed
    CreatedAt time.Time
}
```

`tasks map[reqID]*Task` 由 `mu` 保护；任务只在内存中，进程重启后由 `SessionRecoveryExtension` +
`ResumeDelegation` 重新登记。

### 4.1 登记与查询

- `Track(task)`：登记，`CreatedAt` 缺省 `now`，通知 `observer.TaskStarted(userID)`；
  由 `Layer.tryDelegate`（委派成功后）与 `ResumeDelegation`（重启恢复）调用。
- `Drop(reqID)`：发布失败时丢弃（不触发 `TaskStarted/TaskEnded`）。
- `HasActiveTask(userID)`：是否有未终态任务（执行器 `executor_busy` 判断用）。

### 4.2 事件收敛：`Run` / `HandleEvent`

`main.go` 经 `internal.Manager.Start` 起协程 `tasks.Run(ctx, bus)`，订阅 `bus.SubEvent()`：

```text
HandleEvent(event):
  if event.ReqID == "" or 不在 tasks: return
  EventMessageCompleted → 内容非空则 task.LastText = content
  EventError:
      !event.Terminal → 忽略（如排队 busy 通知）
      Terminal        → take(reqID) → 回「分身执行失败：<content>」（无内容则「分身执行失败」）
  EventUserInput / EventApproval:
      take(reqID) → canceler.Cancel(task.SessionID) →
      回「当前任务需要人工确认，请在 Web 页面处理后重新发起」
      （HITL 事件必来自当前运行 turn，不会跨来源；第一阶段不把提问/审批转发到渠道）
  EventFinished:
      take(reqID) → 回 task.LastText；为空回「任务已完成，但系统未返回文本结果」
```

`take(reqID)`：从 map 取出并删除，通知 `observer.TaskEnded(userID)`；`sendResult` 用独立 goroutine
（超时 `delegatedReplyTimeout=10s`）调用 `Reply(origin, content)`：先以流式消息（同一 `streamID` +
`finish=true`）覆盖受理气泡，不支持或过期失败时退回 `text.SendText(origin.Channel, origin.ChatID,
content)`。`origin.Channel` 为空时静默忽略。

### 4.3 停止：`CancelLatest`

```text
CancelLatest(ctx, origin):
  在 tasks 中找出 sameDelegationOrigin 的全部任务 → 全部删除（不删其它来源）
  len == 0 → return false
  对每个 task:
      observer.TaskEnded(task.UserID)
      受理气泡覆盖为「已停止当前数字分身任务」（无法覆盖则标记补发文本）
      canceler.CancelThread(task.SessionID, task.Origin.ThreadKey(task.SessionID))
  有任务无法覆盖气泡 → 补发一条「已停止当前数字分身任务」文本
  return true
```

`ThreadKey` 与 agent 选取/保存 thread 用的是同一套派生（`messages.DelegationOrigin.ThreadKey` / `messages.ThreadKey`）：
数字分身来源 → `"delegation:" + sha256(sessionID, channel, accountID, chatID, senderID)[:16]`；
因此"按来源停"= "按 threadKey 停该 thread"。

### 4.4 重启恢复

```text
SessionRecoveryExtension.continueTurn
  → Manager.ResumeDelegation(ctx, ResumeRequest{ReqID, SessionID, UserID, CreatedAt, Delegation})
      1. resumer.ResumeDelegation（ws: 等执行器重连；twinrunner: 复用/打开本机页面；更新 TargetID）
      2. origin := 优先 updated.Origin → 原 Delegation.Origin
      3. Track(Task{ReqID, UserID, SessionID, Origin, CreatedAt})   // 重新进入结果回发跟踪
      4. 返回更新后的 DelegationContext
  → 原 turn 续跑（或已 completed 时：finalizeCompleted → replyDelegation 补发结果）
```

`ReplyDelegation(ctx, origin, content)`：恢复期间无需继续执行时的结果/失败原因回发（走同一个 `Reply`）。

---

## 5. `Bus`：执行器路由

```text
Register(kind, executor)     // 同类型只能注册一次；web 由 wiring.RegisterWebDelegation 注册
Delegate(req)                // req.Executor 为空 → web；查不到执行器 → ErrExecutorUnavailable
CancelLatest(kind, origin)   // 同上路由 → executor.CancelLatest
```

`ExecutorWeb` 的实现有两种（`core/wiring/delegation.go`）：

- 未配置 twin-runner：直接注册 `ws.Server`（只复用在线浏览器执行器）；
- 配置了 twin-runner：注册 `twinrunner.Executor`（有在线执行器直通；否则让本机 runner 起页面，
  等待 `executor.ready` 后再委托，并实现 `Resumer`）。

---

## 6. 关键分支点速查

| 位置 | 分支 | 行为 |
| --- | --- | --- |
| `Layer.Handle` | 无 `DelegationPolicy` 或未启用 | 返回 false → 常规流程 |
| `Layer.Handle` | 内容为停止命令且非定时任务 | `handleStop` |
| `Layer.tryDelegate` | 群聊 + `PrivateChatOnly` | 拒绝（支持私聊限制） |
| `Layer.tryDelegate` | 白名单不通过 / 无 FixedUser 且无 UserMap | 明确拒绝文案 |
| `Layer.tryDelegate` | `Delegate` 返回可降级错误且允许降级 | 回降级提示 + 写 `delegation_fallback` + 返回 false（走普通助手） |
| `Layer.tryDelegate` | `Delegate` 返回不可降级错误 | 回错误文案，消费（不重试） |
| `Manager.HandleEvent` | `EventError` 非 Terminal | 忽略（排队 busy 提示不结束任务） |
| `Manager.HandleEvent` | `user_input` / `approval` | 取消运行 turn + 回人工介入文案 + 移除任务 |
| `Manager.HandleEvent` | `finished` 但 `LastText` 为空 | 回「任务已完成，但系统未返回文本结果」 |
| `Manager.CancelLatest` | 无匹配来源任务 | 返回 false → `Layer` 继续兜底（执行器/常规会话） |
| `Manager.CancelLatest` | 同来源多条（运行中 + 排队中） | 一并停止（`CancelThread` 各处理） |
| `ResumeDelegation` | 执行器非 web | 报错「不支持的委派执行器」 |
| `ResumeDelegation` | resumer 为空 | 报错「数字分身恢复未启用」 |

---

## 7. 测试

- `delegation_test.go`：`Layer` 分流/拒绝/停止/降级；`fakeExecutor` / `fakeCanceler`。
- `manager_test.go`：任务登记与事件收敛（completed/finished/error/human）、`CancelLatest` 按 threadKey 停
  全部来源任务并通知 observer、恢复；`TestLayerTracksDelegatedTask`、`TestLayerStopStopsTrackedThreadByThreadKey`。
- `bus_test.go`：执行器注册/路由/默认 web。
- 联调测试见 `internal/agents/ext/session_recovery_delegation_test.go`、`core/ws/server/web_executor_test.go`、
  `core/twinrunner/executor_test.go`、`core/wiring/delegation_test.go`。
