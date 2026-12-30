# internal/channel — 通道管理与渠道接入

通道层负责三件事：把各渠道协议归一化成 `messages.InputMessage` 投递到消息总线；把总线上的事件
按会话分发回对应渠道；以及数字分身策略（白名单、私聊、映射、模式）的配置与热更新。

```text
internal/channel/
├── manager.go         Manager：注册、启停、出站分发 Worker、会话绑定、热更新、内部触发回流
├── config.go          ChannelsConfig / ThreadBindingConfig
├── factory.go         IFactory 全局注册表（各渠道 init() 注册）
├── thread_binding.go  ThreadBindingService：sessionKey → 目标通道/agent
├── base/              base.Channel（通用入站/策略/白名单）、IChannel 与能力接口
├── config/            WxComChannelConfig / WxComAccountConfig / DigitalTwinConfig
└── wxcom/             企业微信渠道（WebSocket SDK、消息转换、流式回复、卡片审批、文件发送）
```

---

## 1. `Manager`

字段：`channels map[name]base.IChannel`、`bindings *ThreadBindingService`、`bus`、`outWorker`
（出站分发 Worker：按事件会话串行）、`events`（事件订阅）。

### 1.1 注册与启动

- `Register(ch)`：重名报错；同时把渠道的 `HandleRequest` 注册到 `bus.RegisterSyncEventHandler(ch.Name(), ...)`
  （用于 `send_file` 等同步请求回源）。
- `InitializeFromConfig(ctx, ChannelsConfig)`（`internal.Manager.InitializeChannels` 调用）：
  遍历 `ListFactories()` → `factory.CreateFromConfig` → `Register` → 最后 `applyThreadBindings`。
  每个工厂自己判断是否启用、从 `ChannelsConfig` 取自己的字段（`wxcom` 支持多账号，每账号一个实例）。
- `StartAll`：先逐个 `ch.Start(ctx)`，再 `startDispatchers`（`bus.SubEvent` + 出站 Worker + 分发协程）。
- `StopAll`：先关事件订阅与 `outWorker.Close(false)`（解锁后再等 worker 退出，避免回调里 `Get` 死锁），
  再停各渠道。

### 1.2 出站分发（总线事件 → 渠道）

```text
bus.events ──SubEvent──> dispatchEvent（协程）──Push(event)──> outWorker（key = event.SessionID()）
   ▼ deliverEvent(event)
   · 目标渠道：bindings.ResolveChannel(event)（显式 thread_bindings 优先，否则 event.Sender.Channel）
   · messages.EventReasoningDelta / EventReasoningCompleted / EventMessageDelta /
     EventMessageCompleted / EventFinished  → ch.SendMessage(ctx, event)   // 流式/最终文本
   · 其它事件类型（Start/Approval/RequestResolved/Error…） → ch.HandleEvent(ctx, event) // 状态/卡片等
```

同一会话（`event.Key() = Sender.SessionID()`）严格保序，跨会话并行，慢渠道只拖住自己的会话。

### 1.3 会话绑定（ThreadBindingService）

- 绑定键：`SessionKey = Channel:ChatID`（`thread_binding.go: sessionKeyOf`）。
- `ThreadBinding{SessionKey, TargetChan, AgentName, Priority, Metadata}`；
  `ResolveChannel`：显式绑定目标通道优先，否则来源通道；`ResolveAgent`：绑定的 agent 名。
- 来源配置 `thread_bindings` 经 `ReplaceThreadBindings` 原子替换（热更新入口）。
- `ThreadBinding.AgentName` 目前只做存储（`ResolveAgent` / `GetAgentForSession` 暂无调用方）；实际 agent 由入站 `AgentName` 与 `agents.Manager.resolveAgent` 决定。如需按绑定指定 agent，在扩展 `HandleInput` 里按 `ResolveAgent` 改写 `msg.AgentName` 即可。

### 1.4 热更新与主动发送

| 方法 | 说明 |
| --- | --- |
| `SetDigitalTwinEnabled(channel, enabled)` | 仅切换该通道的数字分身开关（`base.DigitalTwinSwitch`） |
| `ApplyDigitalTwinPolicy(channel, policy)` | 整体替换策略（含 `UserMap` / `FixedUser`，热更新用户映射用） |
| `ReplaceThreadBindings(list)` | 原子替换全部会话绑定 |
| `SendText(ctx, channel, chatID, content)` | 调渠道 `base.TextSender.SendText`（数字分身回执/结果用） |
| `PushInputMessage(ctx, msg)` | **内部触发回流**（定时任务等）：按 `msg.Sender.Channel` 找已注册渠道 → 走 `base.Pusher.PushInputMessage`（白名单/默认 agent/数字分身策略照常生效）；找不到渠道或渠道不支持时直接 `bus.PushInptMessage`；白名单拒绝由管理器补发提示文本 |

---

## 2. `base` — 通用通道与能力接口

`base.Channel`（嵌入模式）：

- 字段：`name`（实例唯一名，如 `wxcom:account`）、`accountID`（多账号场景，wxcom 为 BotID）、
  `allowedIDs`（白名单）、`defaultAgent`、`policy *messages.DigitalTwinPolicy`、`msgPusher`。
- `PushInputMessage(ctx, msg)`：
  1. `prepareInbound`：校验白名单（`ErrSenderNotAllowed`）、以通道自身信息回填
     `msg.Sender.Channel = c.name`、`msg.Sender.AccountID = c.accountID`、应用 `defaultAgent`；
  2. 附带 `DelegationPolicy` 快照（`policySnapshot`：策略启用才带，副本避免运行期切换影响在途消息）；
  3. `msgPusher.PushInptMessage` → 消息总线。
- `PushInputEvent`：同 `prepareInbound`，但**不带**策略（模板卡片/反馈等事件不参与数字分身分流）。
- `SetPolicy` / `SetDigitalTwinEnabled`：加锁替换/开关，给热更新用。
- `SyncInput`：转发 `msgPusher.SyncInput`（渠道审批回执走总线同步入口）。

接口（`channel.go` / `pusher.go`）：

| 接口 | 方法 | 实现方 |
| --- | --- | --- |
| `IChannel` | `Name/TypeName/AccountID/Start/Stop/IsRunning/IsAllowed/SendMessage/HandleEvent/HandleRequest` | 各渠道 |
| `InputMessagePusher` | `PushInptMessage` / `SyncInput` | `common.MessageBus` |
| `Pusher` | `PushInputMessage` | `base.Channel` |
| `TextSender` | `SendText(chatID, content)` | `wxcom.Channel` |
| `DigitalTwinSwitch` / `DigitalTwinPolicySwitch` | 运行时开关/替换策略 | `base.Channel` |

---

## 3. 配置与工厂

- `ChannelsConfig`：`WxCom *WxComChannelConfig` + `ThreadBindings []ThreadBindingConfig`。
- `WxComChannelConfig`：`Enabled` + `Accounts map[accountID]WxComAccountConfig`。
- `WxComAccountConfig`：`Enabled / BotID / Secret / WSURL / AllowedIDs / DefaultAgent / DigitalTwin`。
- `DigitalTwinConfig`：`Enabled / Mode(read|action) / PrivateChatOnly(默认 true) / AllowedSenders /
  UserMap / OfflineFallback(agent 默认 | fail)`。
- `IFactory` 注册表（`factory.go`）：各渠道包 `init()` 调 `channel.RegisterFactory(...)`；
  `CreateFromConfig(ctx, cfg, &base.CommonConfig{Pusher: bus})` 返回该类型的多个实例（多账号）。
  `wxcom` 在 `internal/channel/wxcom/factory.go` 的 `init()` 注册，按 `accounts` 逐账号创建
  `wxcom.Channel`（`NewWxComChannelWithAccount`），未启用账号跳过。

---

## 4. `wxcom`（企业微信渠道）

`wxcom.Channel` 嵌入 `base.Channel`，另持：`wsManager`（SDK 连接/重连）、`handler`（帧路由/回复）、
`convert`（协议转换）、`streamBuf`（流式缓冲）、`streamIDMap`（同一 req_id 多次流式回复的 streamID 计数）。

### 4.1 入站链路

```text
sdk 收帧 → handler.OnMessage → go handleMessage(frame)
  → convert.ToWsMessage（解析内容/chattype/媒体）
  → 去 @前缀 → convert.ToInputMessage（Sender: Channel=wxcom:<account>, AccountID=BotID, SenderID, ChatID, ChatType）
  → 有媒体：ws.ProcessMedia（下载/解密到临时文件）
  → c.PushInputMessage（base：白名单 → 回填 → 策略快照 → 总线）
      └─ 白名单拒绝 → handler.ReplyMarkdown 回 SenderNotAllowedText
```

`sdk.WsManager` 的回调在独立 goroutine 执行（`OnMessage` / `OnEvent`），不阻塞 ws 读循环（心跳与回执依赖它）。

### 4.2 渠道事件

```text
handler.OnEvent → handleEvent(frame) → convert.ToWsEvent
  · EventTypeTemplateCardEvent：
       先尝试 resolveUIApproval（数字分身界面动作审批卡片：accept/decline → bus.SyncInput → 审批门）
       审批已失效（task_id 以 ui- 开头）→ 更新卡片「审批已失效」
       其它模板卡片事件 → PushInputEvent（不带数字分身策略）
  · EventTypeFeedbackEvent → PushInputEvent
```

### 4.3 出站回复

- 文本事件（`SendMessage`）：有 `streamBuf` 先入缓冲，再 `sendStream`：
  - `reqID` 为空或 `task_` 前缀 → 走主动消息（`WsCmdSendMsg`，新生成 req_id）；
  - 同一 `reqID` 多次流式回复用 `streamIDMap` 追加 `_N` 区分；
  - 增量帧 `IsDetla=true` 不结束流；`EventFinished`（`!IsDetla`）结束流。
- 其它事件（`HandleEvent`）：
  - `EventApproval` 且为界面动作审批（`isUIActionApproval`）→ 发模板交互卡片（允许/拒绝）；
  - `EventRequestResolved` → 回「审批已失效，操作未执行」；
  - `EventError` → 走 `sendStream` 文本；其余类型仅记日志。
- `SendText`：不走流式缓冲的直接文本发送（数字分身回执/结果、白名单提示、HITL 提示）。
- `HandleRequest`：处理 `SyncEventTypeSendFile` → `handleSendFileRequest`（本地文件/远程 URL → 上传临时素材发送）。

### 4.4 生命周期

`Start`：校验 `Enabled` → `base.Channel.Start` → `wsManager.Connect`（连接失败返回错误，Manager.StartAll 中断）。
`Stop`：`base.Channel.Stop` → 停流式缓冲 → `wsManager.Disconnect`。

### 4.5 多账号与会话键

- 实例名（Channel 名）：`wxcom:<accountID>`（配置里 accounts 的 key）；`AccountID` 字段是 BotID。
- `Sender.SessionID()` 未显式指定时按 `Channel_AccountID_ChatID[_SenderID]` 拼接：
  群聊里不同发送者独立会话；私聊 `ChatID == SenderID` 不重复拼。
- 数字分身来源 `DelegationOrigin{Channel: "wxcom:<account>", AccountID: BotID, ChatID, SenderID}`，
  两个企微账号映射到同一 Web 用户时，来源不同 → 各自独立 Codex thread（`messages.ThreadKey`）。

---

## 5. 关键分支点速查

| 位置 | 分支 | 行为 |
| --- | --- | --- |
| `Manager.Register` | 名称重复 | 报错 |
| `Manager.deliverEvent` | 绑定目标通道不存在 | 跳过（不报错） |
| `Manager.deliverEvent` | 事件类型是文本流/终态 | `SendMessage`；其余 `HandleEvent` |
| `Manager.PushInputMessage` | 来源渠道未注册 / 不支持 `Pusher` | 直接投递消息总线（跳过白名单/策略） |
| `base.prepareInbound` | 发送者不在白名单 | 返回 `ErrSenderNotAllowed`（wxcom 回提示；内部触发由 Manager 补发提示） |
| `base.PushInputMessage` | 数字分身策略未启用 | `DelegationPolicy = nil`，坐实不走委派 |
| `wxcom.handleMessage` | 内容以 `@` 开头 | 去掉 @ 提及后归一化 |
| `wxcom.handleEvent` | 模板卡片是界面动作审批 | 走 `resolveUIApproval`（`bus.SyncInput`）而不是普通消息 |
| `wxcom.SendMessage` | reqID 为空或 `task_` 前缀 | 走主动 `WsCmdSendMsg` 新 req_id |
| `wxcom.HandleEvent` | `EventApproval` 非界面动作 | 仅记日志（由 agent 审批通道处理） |
| `wxcomFactory.CreateFromConfig` | 账号缺 `bot_id`/`secret` | 初始化报错 |

---

## 6. 新增渠道 checklist

1. 在 `internal/channel/config` 加渠道配置结构，在 `internal/channel/config.go` 的 `ChannelsConfig` 加字段；
2. 新包实现 `base.IChannel`（建议嵌入 `base.Channel`）与 `channel.IFactory`，`init()` 中 `RegisterFactory`；
3. 入站统一走 `base.Channel.PushInputMessage`（保留白名单/账号回填/策略快照）或 `PushInputEvent`（事件不带策略）；
4. 出站实现 `SendMessage`（文本流+终态）与 `HandleEvent`（状态/审批/错误）；需要主动文本实现 `SendText`；
5. `core/config` 加同名配置并可在 `core/wiring/channel.go` 做转换（或直接复用 `internal/channel/config` 结构）；
6. 需要热更新的开关实现 `DigitalTwinSwitch` / `DigitalTwinPolicySwitch`，并在 `RuntimeHotApplier` 里接入；
7. 测试放包内：入站归一化、白名单、策略快照、出站文本/事件、`SendText`。
