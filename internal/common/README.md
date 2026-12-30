# internal/common — 消息总线、调度与消息类型

`internal/common` 是各层共享的底座：消息总线、按 key 串行的 Worker 调度器、agent 消息状态、
通用接口定义，以及 `internal/common/messages` 下的消息/事件/DTO 定义。

```text
internal/common/
├── bus.go        MessageBus：inputs / events / logs 三类 Topic + 同步入口（SyncEvent / SyncInput）
├── topic.go      Topic[T] 与订阅队列：非阻塞 fanout，队列满按丢弃策略腾位
├── worker.go     Worker[T]：按 Key 串行、跨 Key 并发，支持排队上限/Remove/Close
├── agent.go      IAgent 接口、AgentMessage（SessionID/ReqID/EventHandler/NewMessage）、配置类型
├── raw_event.go  原始协议事件（RawEvent）用于全量落库
├── viewer.go     ViewerID 生成（twin-<userID>，过长取 hash）
└── messages/     InputMessage / Sender / Event / Message / MetaData / Delegation / ThreadKey / UIEvent 等
```

---

## 1. 消息总线：`MessageBus`

```go
type MessageBus struct {
    inputs *InputMessageTopic   // channel → agents
    events *EventTopic          // agents → ws bridge / channels / delegation
    logs   *LogMessageTopic
    syncEventHandler map[string]messages.SyncEventHandler // channel 名 → HandleRequest
    syncInputHandler messages.InputEventHandler           // 渠道审批回执入口
}
```

### 1.1 三条 Topic

| Topic | 生产 | 消费 |
| --- | --- | --- |
| `inputs` | `PushInptMessage`（渠道入站、内部触发、定时任务、ws `chat.send`） | `agents.Manager.consume` |
| `events` | `PushEvent`（agent 事件、busy 通知、finished/error） | ws bridge、`channel.Manager.dispatchEvent`、`delegation.Manager.Run` |
| `logs` | `PushLog` | 日志消费方（可选） |

- `PushInptMessage` 为空补 `ID`（UUID）与 `Timestamp`；`PushEvent` 为空补 `EventID` 与 `Timestamp`。
- 订阅者队列是切片而不是 channel：**fanout 非阻塞**。队列满时先按丢弃策略丢（`EventTopic` 优先丢
  `Message.IsDetla` 的流式增量帧），没有可丢的就丢最旧的一条——宁可丢历史，不让总线停摆。
- 订阅者 `Consume(ctx)` 阻塞等待（`signal` 唤醒 + ctx 取消）返回 `(msg, ok)`；`Close()` 从 Topic 移除并唤醒。
- `Close()` 取消内部 ctx 并拒绝后续 Push（返回 `ErrBusClosed`）。

### 1.2 同步入口

- `RegisterSyncEventHandler(channel, HandleRequest)` / `SyncEvent(ctx, tp, event)`：渠道管理器在
  `Register(ch)` 时注册；`send_file` 等同步请求按 `event.Sender.Channel` 路由回渠道 `HandleRequest`。
- `RegisterSyncInput(handler)` / `SyncInput(ctx, event)`：`internal.Manager` 注册 `handleSyncInput`，
  渠道（wxcom 模板卡片审批回执）通过它把决定送回 `UIActionApprovalGate`。

---

## 2. 调度器：`Worker[T]`

`internal/common/worker.go`；所有"按会话串行"的调度都靠它（agents 的 inputWorker / worker、
channel 的 outWorker、事件落库的 writer）。

```text
Push(item): key = item.Key()
  · closed 或超过 MaxPendingPerKey / MaxPendingTotal → false
  · 入队 queues[key]；key 未 running 且不在 ready 时加入 ready 并唤醒
loop（threads 个）：
  nextKey：取 ready 中的一个 key，标 running
  processKey：最多连续处理 maxBurst 条（防止热点会话占死线程），再 requeue
  popItem：取队首；队列空则清理 running
Remove(key, match): 只移除排队项（运行中的不在队列里），返回移除数量并扣 pending
Close(flush): flush=true 排空后退出；false 丢弃未开始任务
```

- 同 key 严格 FIFO 串行；不同 key 并发。
- `WithWorkerLimits` 用于限流（`MaxPendingPerKey/MaxPendingTotal`）；`Remove` 供数字分身 `CancelThread` 移除排队中的同 thread 消息。
- 使用方：`agents.Manager`（`worker`/`inputWorker`）、`channel.Manager.outWorker`、`ext.SessionExtension` 的落库 writer。

---

## 3. Agent 消息与接口

- `IAgent`（`agent.go`）：`AgentID / Init / Skills / Prompt / Approve / AnswerUserInput / Steer / Cancel / Stop /
  SetRawEventHandler`。实现：`internal/agents/codex.Agent`、`internal/agents/remote.Agent`。
- `AgentMessage`：一轮执行的上下文（`Input *messages.InputMessage`、`SessionID`、`ReqID`、
  `NewMessage`、`Interrupted`、`EventHandler func(*messages.Event)`）。
  - `NewAgentMessage(input)`：`SessionID = input.Sender.SessionID()`、`ReqID = input.ID`（为空补 UUID）。
  - `Key()` = `SessionID`（Worker 调度键）。
  - `BuildEvent()`：复制 `Sender/Metadata/Delegation`，`ReqID = state.ReqID`。
  - `LastMessage()`：最后一条 `NewMessage` 的正文（`AfterPrompt` 落 Answer 用）。
- `RawEvent`：agent 原始协议事件（method/raw/ids），由 `RecordRawEvent` 分发给实现 `RawEventRecorder` 的扩展落库。
- `AgentInfo{ID, Description, Owner}`：`Owner` 为空=共享 agent，非空=该用户的动态 agent（本机 profile）。
- `TurnState` / `TurnSnapshot`：恢复判定（InspectTurn）与事件对账（ReadTurnSnapshot）的返回结构。

---

## 4. messages 子包要点

### 4.1 SessionID 与 Sender

`Sender.SessionID()`：`Session` 非空直接用；否则 `Channel_AccountID_ChatID[_SenderID]`
（群聊 `ChatID != SenderID` 时追加 SenderID；私聊不重复）。结果 trim 后为空则随机 UUID。
会话键规则是全系统一致粒度：**渠道 + 账号 + 聊天 + 发送者**。

### 4.2 InputMessage / Event

- `InputMessage`：`ID`(reqID) / `Sender` / `Content` / `Media` / `Metadata` / `AgentName` / `Skills` /
  `Delegation *DelegationContext` / `DelegationPolicy *DigitalTwinPolicy`。
  `Key()` = `Sender.SessionID()`。
- `Event`：`EventID` / `ChunkIndex` / `ReqID` / `Type` / `Sender` / `Message` / `Usage` / `Metadata` /
  `Delegation`（内部，不序列化）/ `Terminal`（内部，不序列化）/ `Timestamp`。
  `Key() = SessionID()`；`SessionID()` 取 `Sender.SessionID()`。
- `EventType`：`user_message_start/completed`、`reasoning_start/delta/completed`、`message_start/delta/completed`、
  `tool_start/completed`、`error`、`approval`、`user_input`、`request_resolved`、`finished`、`token_usage`。
- `Terminal`：区分可继续等待的排队 busy 通知与真正结束任务的错误（`delegation.Manager` 只认 terminal error）。
- `MetaData` 常用键：`req_id`、`thread_id`、`auto_thread`、`no_history`、`task_id`、`recovery_turn_id`、
  `turn_id`、`root_turn_id`、`raw_event_*`、`item_type`、`token_total/last`、`delegation_fallback`、`locale`。

### 4.3 数字分身 DTO 与 ThreadKey

- `DelegationOrigin{Channel, AccountID, ChatID, SenderID, MessageID}`；
  `DelegationContext{TaskID, Executor, TargetID, Mode, Origin}`；
  `DelegationRequest{UserID, Executor, Mode, Content, Media, AgentName, Origin}`；
  `DelegationResult{TaskID, SessionID, AckText}`；
  `DigitalTwinPolicy{Enabled, Mode, PrivateChatOnly, AllowedSenders, UserMap, FixedUser, FallbackToAgent}`。
- `ThreadKey`（`thread_key.go`）：
  - `(*DelegationOrigin).ThreadKey(sessionID)`：origin 为 nil → `sessionID`；否则
    `"delegation:" + hex(sha256(sessionID \x00 Channel \x00 AccountID \x00 ChatID \x00 SenderID)[:16])`。
  - `messages.ThreadKey(sessionID, input)`：`input.Delegation == nil` → `sessionID`，否则取 origin 的键。
  - 用途：thread 选取/保存（`SessionExtension`/`HistoryExtension`）与按线程停止（`agents.Manager.CancelThread`）。
- UI 事件：`HasUIEventContent` / `ParseUIEventContent` / `UIEventToolParams`（把 `<ui_events>` 批次转成 `ui_event` 工具参数）。

### 4.4 ViewerID

`common.ViewerID(userID)` = `twin-<userID>`，超过 64 字符取 `sha256` 前 16 位十六进制；
用作数字分身执行器标识（`executor.ready.targetID`）与执行会话键的一部分。

---

## 5. 关键分支点与约定

| 位置 | 约定 |
| --- | --- |
| `subscription.push` | 队列满：可丢消息直接丢；否则丢最旧的一条；绝不阻塞发布方 |
| `EventTopic` | 队列满优先丢 `Message.IsDetla` 增量帧，终态帧不丢 |
| `Worker.Push` | `closed` 或达到 `MaxPendingPerKey/MaxPendingTotal` 返回 false（调用方决定提示/拒绝） |
| `Worker.Remove` | 只移除排队中的匹配项，运行中的任务不受影响 |
| `Sender.SessionID()` | 私聊 `ChatID==SenderID` 不重复拼接，兼容旧私聊会话数据 |
| `ThreadKey` | 普通消息用 `sessionID`；委派按来源派生，保证多来源同执行会话不串 thread |
| `Event.Terminal` | 仅内部流程，不参与 JSON 序列化；`false` 的 error 不结束任务 |
| `MessageBus.Close` | 关闭后所有 Push 返回 `ErrBusClosed`，订阅者被唤醒退出 |

测试：`topic_test.go` 覆盖订阅队列与丢弃策略；`worker_test.go` 覆盖串行、并发、burst、限流、`Remove`；
`messages/*_test.go` 覆盖会话键、ThreadKey、UI 事件解析等。
