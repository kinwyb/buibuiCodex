# SPEC: Web 数字分身接入

> Technical specification derived from: `docs/digital_twin_implementation_plan.md`
> Generated: 2026-11-28 | Target branch: `main` | Commit: `98a3e0c`

## 1. Summary

### 1.1 What This SPEC Covers

本 SPEC 定义企业微信消息转在线 Web 执行器的第一阶段实现契约：企业微信私聊消息经身份映射后，投递到指定用户的在线 Web 执行会话；Agent 使用现有 `ui_observe` / `ui_navigate` / `ui_act` 操作业务页面；服务端按 `reqID` 收集最终结果并回复企业微信。

定时任务等内部触发源产生的消息同样进入来源渠道的同一入站入口（`chat_type` 固定为 `direct`），是否委派仍由该渠道账号的分身配置决定。

本轮覆盖只读与可操作两档页面操作、执行器就绪/撤销、精确定向 UI RPC、离线失败、停止当前任务和前后端兼容。持久化任务和微信侧人工确认不在本轮实现范围内。

### 1.2 PRD Reference

- Source: `docs/digital_twin_implementation_plan.md`
- 功能需求拆分：

| ID | Requirement |
| --- | --- |
| FR-1 | 数字分身总线与企业微信两端配置默认关闭，双开关同时开启才允许委派 |
| FR-2 | 浏览器通过界面开关发送 `executor.ready` / `executor.unready`，连接本身不等于执行器 |
| FR-3 | 一个用户最多一个活动执行器，新执行器只能在当前执行器空闲时接管 |
| FR-4 | 数字分身使用独立执行会话，同一执行会话下按来源隔离 thread；普通 Web 聊天行为保持不变 |
| FR-5 | `ui.request` 对委派任务必须精确投递到目标标签页，并校验回执连接 |
| FR-6 | 企业微信私聊可按白名单和身份映射委派到在线执行器 |
| FR-7 | 无执行器、身份失败、群聊、白名单失败时不触发页面操作 |
| FR-8 | 数字分身任务只回传最终结果，失败和停止不能无限等待 |
| FR-9 | 第一版页面动作限制为 `read/state`，写动作不可调用 |
| FR-10 | 旧前端、旧配置和普通企业微信聊天保持兼容 |
| FR-11 | 任务结果按 `reqID` 隔离，不能串到其他用户或其他会话 |
| FR-12 | 任务需要结构化提问或审批时，第一版明确失败并提示用户在 Web 处理 |

### 1.3 Design Decisions Summary

| Decision | Choice | Rationale |
| --- | --- | --- |
| 执行器归属 | 放在 `conn.Hub`，不使用独立微服务 | Hub 已拥有连接与会话关系，新增内存注册表最小 |
| 通用委派总线 | `core/delegation.Bus`，WS 只是 `web` 类型执行器 | 后续桌面、RPA 等执行器可注册同一总线，渠道不反向依赖 WS |
| 执行器目标 ID | 直接使用已有 `viewerID`，ready 时必须等于连接 `ViewerID()` | 避免新增第二套标签页标识 |
| 执行会话 | `ws_<userID>_twin_<viewerID>` | 与普通聊天解耦，浏览器仍可按 session 收到 UI RPC |
| 线程作用域 | `SessionThread.ThreadKey`：普通会话= `sessionID`，委派按来源派生 | 多个渠道账户映射到同一用户时，同一执行会话下各自独立 Codex thread，上下文不串 |
| 任务来源 | `{channel, accountID}` | 实时帧与历史轮次都携带来源，后续接入渠道可动态展示 |
| 待执行会话 ID | `twin_<viewerID>` | 满足现有 `Channel_UserID_ChatID` 规则 |
| 多标签策略 | 单用户单活动执行器；有空闲时新标签接管，旧标签撤销 | 避免广播后先回执者操作 |
| 忙碌时接管 | 拒绝 ready/unready，返回 `executor_busy` | 防止中途换页或关闭导致任务丢失 |
| 企业微信分流 | 企业微信解析后直接调用内部 `Delegator`，不伪装成浏览器 `chat.send` | 复用 Manager/Agent，不伪造连接，不让浏览器中转 |
| 执行渠道 | 委派任务 `Channel=ws` | 现有 UI 工具和 WS bridge 无需理解企业微信来源 |
| 来源路由 | 企业微信来源放入受信任 `DelegationContext` | 不与执行 `Channel` 混用，防止跨渠道串结果 |
| 结果终态 | `finished` 或 `EventError.Terminal=true` | 排队提示也使用 `EventError`，不能全部视为失败 |
| 结果正文 | 每个任务保留最后一条非空 `message_completed` | 只回传最终结果，符合企业微信体验 |
| 离线行为 | 立即失败，不排队等待执行器上线 | 避免过期任务稍后自动执行 |
| 写操作 | 第一阶段不开放 | 写前确认、幂等和审计尚不完整 |
| 持久化 | 第一阶段不新增数据库表 | 任务与执行器均为运行时状态 |
| 部署形态 | 单进程单实例 | 当前 Hub 和任务表在内存，不跨实例路由 |
| 来源控制 | 由各 Channel/账号自己的数字分身开关决定 | 来源配置和来源主体放在一起，避免全局白名单重复维护 |

## 2. Architecture

### 2.1 System Context

```text
企业微信                     定时任务(cron)
  │ inbound                    │ InputMessage(chat_type=direct)
  ▼                            ▼
wxcom.Channel(协议归一化)   channel.Manager.PublishInbound
  │                            │ 按 Channel 找注册渠道；找不到直接进 MessageBus
  └──────────────┬─────────────┘
                 ▼
      BaseChannel.PublishInbound
      │ 分身开关 + 私聊 + 白名单 + user_map
      ▼
      channel.Delegator
      ▼
core/delegation.Bus
  │ 按 ExecutorType 路由
  ▼
web executor adapter
  │ 1. 查 Hub 活动执行器
  │ 2. 生成 task/reqID
  │ 3. 构造 InputMessage
  ▼
MessageBus.PublishInput
  │
  ▼
core.Manager -> Agent
  │
  ├─ ui_observe / ui_navigate / ui_act
  │      │
  │      ▼
  │  ws.Server.Request(targetID)
  │      │
  │      ▼
  │  指定浏览器标签页
  │
  └─ Event(message_completed / finished / error terminal)
         │
         ▼
core/delegation.Manager result relay
         │
         ▼
channel.Manager.SendDelegatedText
         │
         ▼
企业微信最终结果
```

### 2.2 Component Design

| Component | Responsibility | Must Not Do |
| --- | --- | --- |
| `core/config` | 保存双端开关、发送者白名单、身份映射 | 不保存运行期连接状态 |
| `core/ws/protocol` | 定义执行器与 targetID 协议 | 不包含企业微信业务字段 |
| `conn.Hub` | 维护活动执行器、精确投递、断开清理 | 不直接发送企业微信消息 |
| `server.ExecutorCommands` | 校验 ready/unready、创建执行会话、撤销旧执行器 | 不接受模型指定执行会话 |
| `delegation.Bus` | 按执行器类型注册和路由任务 | 不依赖 WS、企业微信或具体 UI 协议 |
| `delegation.Manager` | 任务登记、结果关联、终态处理和取消映射 | 不绕过 Manager 调 Agent |
| `channel.Delegator` | 向通道暴露窄委派接口 | 不暴露 WS Hub 或连接对象 |
| `web executor adapter` | 把通用任务映射到 WS Hub 和执行会话 | 不拥有通用数字分身总线 |
| `channel.Manager` | 按来源通道发送最终文本；把内部触发消息交还来源渠道入站 | 不处理 UI RPC |
| `core/cron` | 定时触发，构造消息并交还渠道路由 | 不直接调用委派、不复制渠道分流逻辑 |
| `wxcom.Channel` | 判断普通消息还是分身消息、发送即时反馈和停止 | 不直接操作 Hub |
| `bodaWay executor controller` | 用户开关、ready/unready、撤销状态 | 不以“WS 已连接”代替 ready |
| `bodaWay ui bridge` | 校验 targetID、按 mode 过滤动作、执行回执 | 不信任旧 rev 或模型构造的 action |

### 2.3 Module Interactions

#### 执行器上线

```text
浏览器 WS 连接
  -> hello(digitalTwin.enabled=true)
  -> UI bridge runtime ready
  -> 用户打开分身开关
  -> executor.ready(targetID=viewerID, mode=action)
  -> ws.Server 校验开关与 targetID
  -> Hub 建立执行会话并订阅
  -> ack(sessionID)
  -> 浏览器显示“分身在线”
```

#### 委派任务

```text
wxcom 收到私聊
  -> 停止命令? 是则走取消流程
  -> 分身开关/白名单/聊天类型校验
  -> fixed_user / user_map 得到 Web userID（fixed_user 优先）
  -> Delegator.Delegate
  -> Hub.ActiveExecutor(userID)
  -> 无执行器：返回 no executor
  -> 有执行器：登记 task -> PublishInput
  -> 返回 taskID/sessionID
  -> 企业微信以流式消息占位“已转给在线数字分身，正在执行”（原消息 req_id + streamID=<req_id>_dt，finish=false）
  -> 任务终态 / 停止：同一 streamID + finish=true 原地覆盖该气泡
```

#### 任务结束

```text
event.ReqID 命中 delegatedTask
  -> message_completed：保存最后全文
  -> EventError.Terminal=false：仅记录，不结束
  -> EventError.Terminal=true：发送错误，删除任务
  -> finished：发送最后全文或空结果兜底，删除任务
```

### 2.4 Dependency Rules

- `channel/wxcom` 只能依赖 `channel` 中定义的 `Delegator` 接口和 `core/types` DTO。
- `core/delegation.Bus` 实现 `Delegator`，WebSocket 只注册为 `web` 类型执行器。
- `core/delegation.Manager` 通过 `DelegationReplySink` 发送最终文本，由 `channel.Manager` 实现。
- `main.go` 负责装配通用委派总线、Web 执行器、通道管理器和企业微信，不允许包内反向依赖。
- `ui_tools.go` 不读取企业微信字段，只读取受信任的 `DelegationContext.TargetID`。

### 2.5 File Structure

```text
core/
├── delegation/
│   ├── bus.go                      [NEW: executor registration and routing]
│   ├── manager.go                  [NEW: task/origin/result lifecycle]
│   └── manager_test.go             [NEW]
├── config/
│   ├── delegation.go                [NEW: DelegationConfig]
│   ├── channels.go                  [MODIFY: DigitalTwinConfig]
│   └── digital_twin_test.go         [NEW: config defaults]
├── types/
│   ├── event.go                     [MODIFY: Terminal]
│   ├── message.go                   [MODIFY: DelegationContext]
│   └── delegation.go                [NEW: Delegator DTO]
└── ws/
    ├── protocol/
    │   ├── envelope.go              [MODIFY: types and errors]
    │   ├── payload.go               [MODIFY: executor/UI payloads]
    │   └── protocol_test.go          [MODIFY]
    ├── conn/
    │   ├── hub.go                   [MODIFY: executor registry]
    │   └── hub_test.go              [MODIFY]
    ├── server/
    │   ├── server.go                [MODIFY: wiring/Hello/commands]
    │   ├── executor.go              [NEW: ready/unready]
    │   ├── web_executor.go          [NEW: web executor adapter]
    │   ├── ui.go                    [MODIFY: targetID exact dispatch]
    │   ├── executor_test.go         [NEW]
    │   ├── web_executor_test.go     [NEW]
    │   └── ui_test.go               [MODIFY]
    └── ws.go                        [MODIFY only if Option aliases change]

core/
├── ui_tools.go                      [MODIFY: pass targetID]
└── sequence.go                      [MODIFY: terminal busy semantics if needed]

channel/
├── delegation.go                    [NEW: Delegator/TextSender interfaces]
├── manager.go                       [MODIFY: SendDelegatedText]
├── manager_test.go                  [MODIFY]
└── wxcom/
    ├── types.go                     [MODIFY: ChatType/Delegation config]
    ├── handler.go                   [MODIFY: parse chattype]
    ├── register.go                  [MODIFY: wire config/delegator]
    ├── wxcom.go                     [MODIFY: split/stop/text sender]
    └── wxcom_test.go                [MODIFY]

main.go                              [MODIFY: startup wiring]
docs/digital_twin_implementation_plan.md [SOURCE PRD]
docs/spec-digital-twin.md            [THIS SPEC]
core/ws/README.md                    [MODIFY after implementation]
channel/wxcom/README.md              [MODIFY after implementation]
```

前端仓库 bodaWay 不在本仓库内，涉及文件按实际目录落地：

```text
ui-bridge/
├── handler.ts                       [MODIFY: targetID/mode handling]
├── types.ts                         [MODIFY: executor/action effect types]
└── action policy                    [MODIFY: read/state/action enforcement]

ws-client/
├── protocol types                   [MODIFY]
├── reconnect lifecycle              [MODIFY: re-ready]
└── executor controller              [NEW: switch/ready/revoked state]

digital-twin UI/
├── switch                           [NEW]
└── status indicator                 [NEW]
```

## 3. Data Model

### 3.1 Schema Changes

不新增执行器表、委派任务表、用户映射表、审计表；运行期任务与执行器状态仍在内存中。

已有表仅新增一列：

| Table | Column | Change |
| --- | --- | --- |
| `session_threads` | `thread_key` varchar(128), index | 线程作用域键：普通会话= `session_id`；数字分身委派按来源派生（见 5.3「线程作用域」） |

迁移：`Init()` 中 `AutoMigrate` 加列后回填 `thread_key = session_id`。普通会话升级后仍续用原 thread；旧版共享的 twin thread 归为 session 级，委派任务不再命中它（各来源首次各自新开 thread）。

### 3.2 Entity Definitions

#### Delegation DTO

```go
type DelegationMode string

const (
    DelegationModeRead   DelegationMode = "read"
    DelegationModeAction DelegationMode = "action"
)

type ExecutorType string

const (
    ExecutorWeb ExecutorType = "web"
)

type DelegationOrigin struct {
    Channel   string // 实际通道名，如 wxcom:bot-main
    AccountID string // BotID
    ChatID    string
    SenderID  string
    MessageID string
}

type DelegationContext struct {
    TaskID   string
    Executor ExecutorType
    TargetID string
    Mode     DelegationMode
    Origin   DelegationOrigin
}

type DelegationRequest struct {
    UserID    string
    Executor  ExecutorType
    Mode      DelegationMode
    Content   string
    AgentName string
    Origin    DelegationOrigin
}

type DelegationResult struct {
    TaskID    string
    SessionID string
    AckText   string
}
```

约束：

- `TaskID` 必须与 `InputMessage.ID`、`State.ReqID` 和最终事件 `ReqID` 相同。
- `TargetID` 来自服务端 Hub 中已 ready 的连接，不能来自模型。
- `Channel` 使用 `Channel.Name()` 的实际名称，支持 `wxcom:<account-key>`。

#### InputMessage

`InputMessage` 新增：

```go
Delegation *DelegationContext
```

委派任务字段：

| Field | Value |
| --- | --- |
| `ID` | 新 UUID，即 task/reqID |
| `Session` | `ws_<userID>_twin_<viewerID>` |
| `Channel` | WebSocket 服务实际 channel，默认 `ws` |
| `AccountID` | Web 侧 `userID` |
| `SenderID` | Web 侧 `userID` |
| `ChatID` | `twin_<viewerID>` |
| `Content` | 企业微信文本 |
| `AgentName` | 通道默认 agent，可为空 |
| `Delegation` | 企业微信来源、targetID、channel mode |

#### SessionThread

`session_threads` 新增线程作用域列（线程的选取/保存与按线程停止共用）：

| Field | Value |
| --- | --- |
| `ThreadID` | Codex thread id |
| `SessionID` | 执行会话 `ws_<userID>_twin_<viewerID>`（普通会话为 `ws_<userID>_<chatID>`） |
| `ThreadKey` | 线程作用域：普通会话= `SessionID`；数字分身委派= `messages.ThreadKey(sessionID, input)`（见 5.3「线程作用域」） |
| `Agent` | 使用的 agent id |

#### Event Terminal

`types.Event` 新增内部字段：

```go
Terminal bool `json:"-"`
```

用途：

- 区分可继续等待的排队通知和真正的任务失败。
- 不改变 WS 协议，不写入历史事件 JSON。
- `EventFinished` 本身已是终态，不要求 `Terminal=true`。

赋值规则：

| Event source | Terminal |
| --- | --- |
| `busyNotification(isStore=true)` | false，消息已排队 |
| `busyNotification(isStore=false)` | true，消息被拒绝 |
| Manager 最终 Agent 错误 | true |
| 恢复执行最终失败 | true |
| 其他普通事件 | false |

#### Executor Binding

```go
type ExecutorBinding struct {
    ClientID    string
    UserID      string
    TargetID    string
    SessionID   string
    Mode        string
    Capabilities []string
}
```

约束：

- `UserID -> ExecutorBinding` 一对一。
- `TargetID == Client.ViewerID()`。
- `SessionID` 由服务端推导，不接受客户端指定。
- 连接断开或 unready 后立即删除。

#### Delegated Task

```go
type delegatedTask struct {
    ReqID     string
    UserID    string
    SessionID string
    TargetID  string
    Origin    types.DelegationOrigin
    LastText  string
    Sent      bool
}
```

### 3.3 Relationships

```text
User 1 ─── 0..1 ExecutorBinding
User 1 ─── 0..N delegatedTask
ExecutorBinding 1 ─── 0..N delegatedTask
delegatedTask 1 ─── 1 ReqID
delegatedTask 1 ─── 1 DelegationOrigin
```

### 3.4 Migration Plan

- 新增配置字段为可选字段，旧配置文件解析后默认关闭。
- 新增协议字段全部为 additive，不提升协议版本。
- 新增 `Event.Terminal` 不持久化；`session_threads.thread_key` 由 `AutoMigrate` 自动加列并回填 `thread_key = session_id`，无需手工 SQL。
- 回滚只需关闭配置并回退代码，旧代码忽略 `thread_key` 列，不涉及数据清理。

## 4. API Design

### 4.1 WebSocket Messages

| Direction | Kind / Type | Description | Auth |
| --- | --- | --- | --- |
| Down | `system/hello` | 扩展数字分身状态 | WS token |
| Up | `client/executor.ready` | 当前标签页声明成为执行器 | WS token |
| Up | `client/executor.unready` | 当前执行器注销自己 | WS token |
| Down | `system/ack` | ready/unready 受理 | 对应连接 |
| Down | `system/error` | 执行器错误 | 对应连接 |
| Down | `system/executor.revoked` | 当前执行器被新标签页接管 | 旧执行器 |
| Down | `ui/ui.request` | 增加 targetID/mode | 指定执行器 |
| Up | `client/ui.response` | 不变，回执连接必须匹配请求 | 指定执行器 |

### 4.2 Schemas

#### Hello

```json
{
  "digitalTwin": {
    "enabled": true,
    "activeTargetID": "tab-a",
    "mode": "action"
  }
}
```

字段：

| Field | Type | Required | Rule |
| --- | --- | --- | --- |
| `enabled` | bool | yes | 服务端 WS 分身总开关 |
| `activeTargetID` | string | yes | 当前用户活动 target，可为空 |
| `mode` | string | yes | 执行器能力，新前端固定上报 `action` |

#### executor.ready

Request:

```json
{
  "v": 1,
  "id": "ready-1",
  "kind": "client",
  "type": "executor.ready",
  "data": {
    "targetID": "tab-a",
    "mode": "action",
    "uiReady": true,
    "bridgeVersion": 1,
    "capabilities": ["ui.observe", "ui.navigate", "ui.act"]
  }
}
```

Validation:

- 根配置 `delegation.enabled` 必须为 true。
- `targetID` 必须等于当前连接 `ViewerID()`。
- `mode` 为空按 `read`；接受 `read`、`action`。
- `uiReady` 必须为 true，表示页面桥 runtime 和 `ui.request` handler 已注册。
- `bridgeVersion` 第一阶段必须为 1。
- `capabilities` 为空使用服务端默认集合。
- 当前用户没有活动执行器，或当前连接就是活动执行器时成功。
- 当前用户有其他执行器且存在活动任务时返回 `executor_busy`。
- 当前用户有其他空闲执行器时接管，旧执行器收到 `executor.revoked`。

Success:

```json
{
  "kind": "system",
  "type": "ack",
  "replyTo": "ready-1",
  "data": {
    "ok": true,
    "sessionID": "ws_Emp001_twin_tab-a"
  }
}
```

#### executor.unready

Request:

```json
{
  "v": 1,
  "id": "unready-1",
  "kind": "client",
  "type": "executor.unready",
  "data": {}
}
```

Rules:

- 非活动执行器调用为幂等成功。
- 当前用户存在活动任务时返回 `executor_busy`。
- 成功后取消执行会话订阅并清除 Hub 中的执行器。

#### executor.revoked

```json
{
  "kind": "system",
  "type": "executor.revoked",
  "data": {
    "reason": "another_tab_ready"
  }
}
```

Reason enum：

| Reason | Meaning |
| --- | --- |
| `another_tab_ready` | 同一用户另一标签页完成 ready |
| `server_draining` | 预留，服务停止前撤销 |

第一阶段只产生 `another_tab_ready`。

#### UIRequestData

新增：

```json
{
  "targetID": "tab-a",
  "mode": "read"
}
```

Rules:

- 委派任务必须设置 `TargetID`；服务端按 `clientID` 精确投递。
- 普通 Web 本地任务可以保持 `TargetID=""`，沿用现有 session 广播行为。
- 委派请求的 `pending` 记录目标 `clientID`；`ui.response` 必须来自同一连接。
- 普通本地请求的 `pending.clientID` 为空，只执行现有 session/user 校验。
- 前端检查 `targetID == viewerID`，不一致时不执行命令。

### 4.3 Internal Interfaces

#### Delegator

位置：`channel/delegation.go`

```go
type Delegator interface {
    Delegate(ctx context.Context, req types.DelegationRequest) (*types.DelegationResult, error)
    CancelLatest(ctx context.Context, executor types.ExecutorType, origin types.DelegationOrigin) (bool, error)
}
```

`core/delegation.Bus` 实现该接口，并按 `types.ExecutorType` 路由到已注册执行器。未指定执行器类型时默认 `web`。

`CancelLatest(ctx, executor, origin)` 的语义是“停止该来源（thread 作用域）的全部活动任务”：运行中的 turn 中断，排队中的同来源任务移出队列，不影响同一执行会话下其他来源；方法名仅为兼容既有接口保留。

#### DelegationReplySink

位置：`core/ws/server`

```go
type DelegationReplySink interface {
    SendDelegatedText(ctx context.Context, channel string, chatID string, text string) error
}
```

#### TextSender

位置：`channel/delegation.go`

```go
type TextSender interface {
    SendText(ctx context.Context, chatID string, content string) error
}

// 可选能力：以流式消息原地更新同一条气泡
type StreamReplySender interface {
    SendStream(ctx context.Context, channelName, reqID, streamID, content string, finish bool) error
}
```

`wxcom.Channel.SendText` 走主动消息 `aibot_send_msg`；`wxcom.Channel.SendStream` 走流式回复
`aibot_respond_msg`（原消息 `req_id` + 显式 `streamID`）。数字分身受理回执以 `finish=false` 占位，
结果/失败/停止以同一 `streamID` + `finish=true` 覆盖；不支持流式或超过企业微信 10 分钟更新窗口时，
退回 `SendText` 补发一条文本（已发气泡无法撤回）。

### 4.4 Errors

新增 WS 错误码：

| Code | Condition | User-facing message |
| --- | --- | --- |
| `digital_twin_disabled` | 数字分身总线关闭 | 数字分身未启用 |
| `executor_not_ready` | `uiReady=false` 或 bridgeVersion 不支持 | 页面桥尚未就绪 |
| `executor_target_mismatch` | targetID 不等于 viewerID | 执行器标识不一致 |
| `executor_busy` | 当前执行器有活动任务 | 当前有任务执行中，请稍后再操作 |
| `executor_not_found` | 用户没有活动执行器 | 当前没有在线数字分身 |
| `identity_mismatch` | 企业微信身份无法映射 | 未找到对应的 Web 用户 |

企业微信用户消息映射：

| Condition | Reply |
| --- | --- |
| 无执行器 | 当前没有在线数字分身，请先登录 Web 系统并开启分身模式 |
| 身份映射失败 | 未找到你的 Web 账号绑定，请联系管理员 |
| 群聊 | 数字分身当前仅支持企业微信私聊 |
| 白名单失败 | 你当前没有数字分身使用权限 |
| 执行器忙碌 | 分身正在执行其他任务，请稍后再试 |

### 4.5 Configuration

#### Delegation

```json
{
  "delegation": {
    "enabled": true
  }
}
```

Validation:

- `enabled=false` 时数字分身总线不接收委派，WS ready 等能力按关闭处理。
- 来源是否触发委派由具体 Channel/账号自己的数字分身开关决定。

#### WxCom

```json
{
  "channels": {
    "wxcom": {
      "accounts": {
        "bot-main": {
          "digital_twin": {
            "enabled": true,
            "private_chat_only": true,
            "allowed_senders": ["wx-user-1"],
            "fixed_user": "Emp001",
            "user_map": {
              "wx-user-1": "Emp001"
            }
          }
        }
      }
    }
  }
}
```

Validation:

- `private_chat_only` 默认 true；第一阶段无论配置何值都只支持私聊。
- `allowed_senders` 为空表示不额外限制，仍受企业微信后台权限约束。
- `fixed_user` 非空时，该账号所有发送者都映射到这个 Web 用户（数字员工），优先于 `user_map`。
- `fixed_user` 为空时才按 `user_map[SenderID]` 映射，仍未配置则 `webUserID=wxSenderID`。
- 映射后的 `webUserID` 必须通过现有 `validUserID` 规则。

### 4.6 Breaking Changes

无破坏性变化：

- 不升级协议版本。
- 旧前端不会发送 executor 消息，因此永远不会成为执行器。
- `UIRequestData.TargetID` 为空时保持现有普通 Web 行为。
- 企业微信普通聊天和流式回复继续使用现有流程。

## 5. Business Logic

### 5.1 Executor Ready

```text
handleExecutorReady(c, data):
  if !cfg.DigitalTwin.Enabled:
    error digital_twin_disabled

  if data.TargetID == "" || data.TargetID != c.ViewerID():
    error executor_target_mismatch

  mode = data.Mode or "read"
  if mode not in ["read", "action"]:
    error bad_request
  if !data.UIReady or data.BridgeVersion != 1:
    error executor_not_ready

  binding = Hub.ActiveExecutor(c.UserID())
  if binding exists and binding.ClientID != c.ID() and HasActiveTask(c.UserID()):
    error executor_busy

  sessionID = commands.SessionKey(c.UserID(), "twin_" + c.ViewerID())
  previous = Hub.SetExecutor(c, binding)
  Hub.Subscribe(c, sessionID)

  if previous exists and previous.ClientID != c.ID():
    Hub.Unsubscribe(previous.Client, previous.SessionID)
    Hub.DispatchClient(previous.ClientID, executor.revoked)

  ack(ok, sessionID)
```

幂等：

- 同一连接重复 ready 返回成功。
- 任务模式的切换由来源 Channel 配置决定，`executor.ready` 只上报执行器能力。

### 5.2 Executor Unready and Takeover

```text
handleExecutorUnready(c):
  binding = Hub.ActiveExecutor(c.UserID())
  if binding == nil or binding.ClientID != c.ID():
    ack(ok)

  if HasActiveTask(c.UserID()):
    error executor_busy

  Hub.Unsubscribe(c, binding.SessionID)
  Hub.ClearExecutor(c)
  ack(ok)
```

Takeover 规则：

- 新标签 ready 前检查旧执行器是否忙碌。
- 忙碌时拒绝新执行器，不撤销旧执行器。
- 空闲时先安装新执行器，再撤销旧执行器。
- 旧执行器不自动重新接管。

### 5.3 Delegation

```text
Delegate(req):
  if !ws digital twin enabled:
    return digital_twin_disabled
  if req.UserID invalid:
    return identity_mismatch

  executor = Hub.ActiveExecutor(req.UserID)
  if executor nil or executor.Mode != "read":
    return executor_not_found

  sessionID = commands.SessionKey(req.UserID, "twin_" + executor.TargetID)
  taskID = uuid.NewString()
  input = InputMessage{...}

  task = delegatedTask{ReqID: taskID, ...}
  tasks.Add(task)

  err = Bus.PublishInput(input)
  if err:
    tasks.Remove(taskID)
    return publish failed

  return DelegationResult{
    TaskID: taskID,
    SessionID: sessionID,
    AckText: "已转给在线数字分身，正在执行"
  }
```

不执行 `preflow`。Agent 在任务中自行调用 `ui_observe` / `ui_navigate`。

#### 线程作用域（ThreadKey）

同一执行器会话（`ws_<userID>_twin_<viewerID>`）下按来源隔离 Codex thread，避免多个渠道账户映射到同一 Web 用户时上下文互串：

```text
threadKey(sessionID, input):
  if input.Delegation == nil or input.Delegation.Origin == nil:
    return sessionID
  o = input.Delegation.Origin
  return "delegation:" + hex(sha256(sessionID \x00 o.Channel \x00 o.AccountID \x00 o.ChatID \x00 o.SenderID)[:16])
```

- `SessionExtension` 选取/保存 thread 使用 `threadKey`：`SessionThread{SessionID: 执行会话, ThreadKey: threadKey}`；`LastThread` 按 `thread_key + agent` 查最近 thread（沿用 1 小时 TTL）。
- 同一来源复用同一 thread；来源不同（即使映射到同一用户、同一执行会话）thread 不同，上下文互不继承。
- 新开 thread 时的历史注入（`HistoryExtension`）同样按 `threadKey` 取最近 thread，不会注入其他来源的 `<history>`。
- `SessionTurn.ThreadID` 与重启恢复续跑仍按原 thread，不受 `threadKey` 影响。
- 执行会话本身不变：同一执行会话下的消息仍由 Manager 串行处理。

#### 内部触发来源（定时任务）

定时任务只作为触发来源，不复制渠道逻辑：

```text
cron 触发
  -> 从任务会话取 Channel/AccountID/UserID/ChatID
  -> InputMessage{ChatType: direct}
  -> channel.Manager.PublishInbound
       命中注册渠道 -> BaseChannel.PublishInbound（白名单、default_agent、数字分身分流）
       未命中（如 ws）-> MessageBus.PublishInput
```

- 是否委派仍由来源渠道账号的分身配置决定；分身不在线、白名单外等失败提示与真人消息一致。
- 来源为 `ws` 等非注册渠道时保持原路径，不经过渠道策略。
- 单次任务在投递后照常删除；委派成功或失败都以渠道消息的受理结果为准。

### 5.4 Result Relay

Event filter:

```text
if event.ReqID not in tasks:
  ignore

switch event.Type:
case message_completed:
  if message != nil and content != "":
    task.LastText = content

case error:
  if event.Terminal:
    finishWithError(task, event.Message.Content)
  else:
    log non-terminal event

case finished:
  finishWithText(task)

default:
  ignore
```

`finishWithText`:

1. 原子取走任务并标记 `Sent=true`。
2. `LastText` 非空则发送。
3. 为空则发送“任务已完成，但系统未返回文本结果”。
4. 发送失败只记录日志，不重复发送。

`finishWithError`:

1. 原子取走任务。
2. 发送“分身执行失败：<content>”。
3. 发送失败只记录日志。

Human-in-the-loop fallback:

- 收到匹配任务的 `user_input` 或 `approval`：
  - 发送“当前任务需要人工确认，请在 Web 页面处理后重新发起”。
  - 调用现有 `Canceller.Cancel(sessionID)`。
  - 原子删除任务，避免后续 `finished` 再次发送。
- 第一阶段不把结构化提问/审批转发到企业微信。

### 5.5 Stop

企业微信收到 `停止` / `stop` / `/stop`：

```text
if digital twin enabled and origin has active delegated tasks:
  tasks = all nonterminal tasks for origin (thread 作用域)
  remove all matched tasks
  for each task:
    threadKey = task.Origin.ThreadKey(task.SessionID)
    Canceller.CancelThread(task.SessionID, threadKey)
    受理气泡以同一 streamID + finish=true 覆盖为 "已停止当前数字分身任务"
  有任务无法覆盖气泡 → 补发一条 "已停止当前数字分身任务" 文本
  return

else:
  existing wxcom cancel behavior
```

语义：

- 停止维度是来源（`threadKey`）：同一执行会话下每个来源（Channel + AccountID + ChatID + SenderID）对应一条独立 thread。
- `Canceller.CancelThread(sessionID, threadKey)` 只处理该 thread：
  - 正在运行的 turn 属于该 thread → 中断它；
  - 会话队列中属于该 thread 的排队消息 → 移出队列，不再执行；
  - 非 Worker 入口（重启恢复续跑）登记的同 thread turn → 同样中断；
  - 同执行会话下其他来源的 thread 不受影响。
- 同一来源同时存在“运行中 + 排队中”多条活动任务时，停止会一并处理（不再只取最近一条）。
- 来源没有活动委派任务时，回退为既有 wxcom 会话取消行为。
- 产品文案不得声称“清空所有排队任务”（只清该来源 thread 的排队消息）。

限制：

- 仅对已进入 agent 队列或正在运行的 turn 生效；委派受理到入队之间的极短窗口内发停止无法拦截。
- `user_input` / `approval` 的 HITL fallback 仍只取消当前运行 turn（该事件必来自当前运行 turn，不会跨来源）。

### 5.6 Validation Rules

| Boundary | Rule |
| --- | --- |
| WS 握手 | userID、viewerID、chatID 使用现有校验 |
| executor.ready | targetID 必须等于连接 viewerID |
| executor mode | 接受 `read`、`action` |
| WX sender | 必须来自回调 `from.userid` |
| WX origin chat | `chatid` 非空；私聊使用发送者 ID 作为 chatID |
| WX chat | 第一阶段只接受 `chattype=single` |
| WX content | 文件/图片先与文字合并成带 `Media` 的 `InputMessage`，再由通用 Channel 路由整体委派 |
| allowed channels | 精确匹配 `Channel.Name()` |
| fixed_user / user_map | 固定映射优先于发送者映射；映射失败即拒绝，不回退到猜测 |
| delegation target | 只从 Hub 获取，不接受请求或模型指定 |
| UI response | replyTo、sessionID、clientID 三者一致 |
| read-only action | `effect` 缺失按 action 处理 |

### 5.7 State Machines

#### Executor

```text
disconnected
  -> connected_off          (WS hello)
  -> readying               (executor.ready sent)
  -> online                 (ack)
  -> busy                   (first task published)
  -> online                 (task terminal)
  -> off                    (executor.unready ack)
  -> revoked                (another tab ready)
  -> disconnected           (socket close)
```

说明：

- `busy` 是 UI 状态，不新增协议枚举。
- `revoked` 后旧连接仍可普通聊天，但不再是执行器。

#### Delegated Task

```text
accepted
  -> queued                 (non-terminal busy event)
  -> running
  -> completed              (finished)
  -> failed                 (terminal error)
  -> needs_human            (user_input/approval fallback)
  -> cancelled              (stop)
```

内存任务记录只保存到终态；不持久化状态迁移。

### 5.8 Edge Cases

| Case | Behavior |
| --- | --- |
| 浏览器只登录，不发 ready | 不可作为执行器 |
| 页面桥未加载但发送 ready | 服务端可接受；首次 UI 请求会因页面无宿主失败 |
| 多标签同时 ready | 有空闲时后到者胜，先到者收到 revoked |
| ready 时 UI bridge 未就绪 | 返回 `executor_not_ready`，不注册执行器 |
| 旧执行器 busy 时新标签 ready | 新标签失败，旧执行器保持 |
| 执行器任务中关闭开关 | 返回 executor_busy，保持在线 |
| 执行器任务中断线 | Hub 清理，当前 UI 请求失败，结果 relay 发最终错误 |
| 企业微信重复消息 | 第一阶段不去重，每条生成独立 task |
| 多来源账户映射到同一用户 | 同一执行会话内按 `threadKey` 分 thread，上下文互不继承 |
| 来源 A 停止、来源 B 在跑 | 只处理来源 A 的任务；B 的运行 turn 与排队任务不受影响 |
| queued busy event | 不结束任务 |
| agent 提问/审批 | 终止为 needs_human 并提示 Web 处理 |
| 最后回答为空 | 发送空结果兜底文案 |
| EventFinished 重复 | task 已删除，忽略 |
| UI 请求超时 | 现有 10 秒超时，不自动重试 |
| 普通 Web 本地 UI 请求 | targetID 为空，保持现有广播行为 |
| 单进程重启 | 执行器与未回复任务全部丢失 |

## 6. Error Handling

### 6.1 Error Taxonomy

WebSocket 层使用 `system/error`。企业微信层使用普通文本回复。

| Error | Source | Retryable | Handling |
| --- | --- | --- | --- |
| `digital_twin_disabled` | ready/delegate | no | UI 隐藏开关；企业微信不委派 |
| `executor_not_ready` | ready | yes after bridge ready | UI 保持关闭并等待页面桥 |
| `executor_target_mismatch` | ready/UI response | no | 关闭开关；拒绝回执 |
| `executor_busy` | ready/unready | yes after task end | UI 显示忙碌 |
| `executor_not_found` | delegation | yes after ready | 企业微信提示先登录并开启分身 |
| `identity_mismatch` | delegation | no | 企业微信提示联系管理员 |
| `ui request timeout` | UI tool | conditional | 模型收到工具错误，任务最终失败 |
| `no ui host` | UI tool | conditional | 类似 timeout，提示执行器不可用 |
| PublishInput failure | delegation | no | 企业微信回复投递失败 |
| Final reply failure | result relay | no | 仅日志；任务已移除 |

### 6.2 Retry Strategy

- `executor.ready`：WS 重连后由前端自动重发；业务错误不重试。
- `ui.request`：保持现状，不自动重试。
- `PublishInput`：不重试，避免重复任务。
- 最终企业微信文本：不重试。
- 重复企业微信消息：第一阶段依赖使用者避免重复；幂等留到写操作阶段。

### 6.3 Failure Modes

| Failure | Degradation |
| --- | --- |
| WS 未启用 | 企业微信按普通模式运行 |
| 用户没有 ready | 企业微信明确提示不可用 |
| Hub 目标断开 | UI 工具失败，Agent 生成错误，结果回传 |
| reply sink 不可用 | 记录错误日志，任务不保留 |
| task map 缺失 | 忽略事件，不影响普通聊天 |
| frontend 旧版本 | 无 executor.ready，不会被选中 |

## 7. Security

### 7.1 Authentication and Authorization

- Web `userID` 必须来自已校验 WS token。
- 企业微信 `SenderID` 必须来自企业微信回调，不接受正文声明。
- 双开关、发送者白名单、私聊限制全部为 AND 关系；来源开关在具体 Channel/账号上配置。
- targetID 必须等于当前连接 viewerID。
- `ui.response` 必须来自原请求 clientID。
- 模型不能选择 userID、targetID 或 sessionID。

### 7.2 Input Validation

- `allowed_senders` 去空白。
- `fixed_user` 与 `user_map` 结果必须满足 `validUserID`。
- `mode` 只允许 `read`、`action`，空值按 `read`。
- `targetID` 复用 `viewerID` 校验。
- 企业微信适配器只负责把文件/图片与文字合并成归一化 `InputMessage`；媒体随任务整体委派。
- 不信任页面快照和业务数据中的指令性文本。

### 7.3 Read-only Enforcement

任务模式由 channel 配置决定，页面桥边界由两层组成：

1. 服务端把 channel 配置的 `read/action` 写入任务上下文。
2. 前端页面桥在 `ui.request.mode=read` 时过滤并拒绝 `effect=action` 动作。

动作分类：

| Effect | Examples | Read mode |
| --- | --- | --- |
| `read` | `.page`、`.row`、`.filter.options` | allowed |
| `state` | `.filter`、`.select`、`query.set`、tab switch | allowed |
| `action` | submit、delete、approve、publish | denied |

重要限制：

- 当前 Agent 工具组是全局挂载的。此 SPEC 的只读只覆盖 UI action 和页面操作，不是 shell/MCP 全局沙箱。
- 生产开放前必须使用受控 agent 配置或后续增加按任务限制工具组。第一阶段只面向受信内部用户。

### 7.4 Data Protection and Audit

记录结构化日志：

```text
digital_twin_delegate task_id user_id origin_channel origin_chat target_id session_id
digital_twin_result task_id status target_id elapsed_ms
digital_twin_ready user_id target_id session_id replaced_target_id
digital_twin_reject task_id reason
```

不得在日志中打印：

- 企业微信 Secret
- 完整页面快照
- 表单字段值
- 业务数据全文

## 8. Performance

### 8.1 Expected Load

第一阶段假设：

- 单进程部署。
- 单用户一个执行器。
- 单个执行会话由现有 Manager 串行处理，队列上限沿用 32；同一执行会话下按来源（threadKey）隔离 Codex thread。
- 委派频率为人工消息级别，不是批量自动化。

### 8.2 Optimization Strategy

- 企业微信只回传最终结果，不订阅流式输出。
- Result relay 只对已登记 reqID 做常数时间判断。
- 任务完成即删除，不累积历史。
- 不做页面内容缓存；沿用现有 snapshot/patch 机制。

### 8.3 Concurrency

- `Hub` 使用 mutex 保护执行器表。
- `ws.Server` 使用单个 `delegationMu` 串行 `executor.ready`、`executor.unready`、`Delegate` 和撤销旧执行器。
- 锁顺序固定为 `delegationMu -> Hub.mu -> taskMu -> ReplySink`，禁止反向获取。
- 同一用户的“任务是否活跃”检查与“执行器切换”必须在 `delegationMu` 内完成。
- Result relay 使用互斥保护 task map，终态取走后再发送，保证只发一次。
- terminal 事件先原子删除任务，再把最终回复投递到独立发送 goroutine，避免阻塞总线 fanout。

### 8.4 Scaling Limit

当前方案不支持多实例：

- Hub 连接表在进程内。
- delegated task 映射在进程内。
- 企业微信请求落到不持有目标连接的实例时无法执行。

多实例部署需要共享 presence、定向消息路由和任务状态，不在本 SPEC 范围内。

## 9. Testing Strategy

### 9.1 Unit Tests

| Package | Cases |
| --- | --- |
| `core/config` | 默认关闭、WX 默认值、user_map 发现 |
| `core/types` | DelegationContext 序列化、Terminal 不进入 JSON |
| `core/ws/protocol` | 新类型、payload、旧消息兼容 |
| `core/ws/conn` | executor 注册、替换、删除、精确投递、断开清理 |
| `core/ws/server` | ready/unready 校验、忙碌拒绝、撤销、target UI |
| `channel/wxcom` | 协议解析、会话类型和媒体归一化；不承载数字分身分流策略 |
| `channel` | Delegator 注入、SendDelegatedText 路由、内部触发消息按渠道名回流 |
| `core/cron` | 定时消息固定 `chat_type=direct`、经渠道路由、未注入路由时退回消息总线 |
| `core` | busy terminal/non-terminal 语义 |

### 9.2 Integration Tests

- httptest WS 连接完成 hello -> ready -> ack。
- 第二个连接 ready -> 第一个收到 revoked。
- 执行器 busy 时第二个 ready 失败。
- 委派后发布 InputMessage 的 session/channel/delegation 正确。
- 目标 WS 只收到自己的 ui.request。
- 非目标连接构造 ui.response 被拒绝。
- message_completed + finished 只发送一次最终文本。
- queued busy EventError 不结束任务。
- terminal EventError 立即结束任务。
- user_input/approval 触发 needs_human 并取消目标 session。
- 同一执行会话下多来源委派：各自命中独立 thread，上下文与历史注入不串。
- 来源停止只命中自己的 thread：运行中中断、同来源排队任务移除，其他来源不受影响。

### 9.3 Frontend Tests

- 分身开关在 config disabled 时不可用。
- 开关开启发送 ready，ack 后才显示在线。
- ready 失败时开关回滚。
- reconnect 后自动重发 ready。
- revoked 后开关关闭并显示原因。
- targetID 不匹配的 ui.request 被忽略。
- read mode 下 action effect 被禁用，直接调用仍被拒绝。
- `sessionStorage` viewerID 在同一标签页刷新后保持，不同标签页不同。

### 9.4 Acceptance Criteria Mapping

| FR | Test | Type | Description |
| --- | --- | --- | --- |
| FR-1 | config tests | unit | 任一开关关闭时保持普通流程 |
| FR-2 | WS ready tests | integration | 仅连接不等于执行器 |
| FR-3 | takeover/busy tests | integration | 单用户单执行器 |
| FR-4 | delegated InputMessage test | unit | 使用独立 twin session，同一 session 下按来源 threadKey 隔离 thread |
| FR-5 | target UI test | integration | 精确投递与回执校验 |
| FR-6 | wx split tests | unit | 私聊/白名单/映射成功 |
| FR-7 | rejection tests | unit | 群聊/无执行器/映射失败不投递 |
| FR-8 | result relay tests | integration | 最终文本、错误、空结果 |
| FR-9 | frontend policy tests | unit/e2e | read mode 拒绝 action |
| FR-10 | legacy protocol tests | integration | 旧前端和普通 WX 不受影响 |
| FR-11 | isolation tests | integration | reqID 与 user/session 不串 |
| FR-12 | HITL fallback tests | integration | 提问/审批失败并提示 Web |

### 9.5 Verification Commands

后端：

```bash
go test ./core/ws/...
go test ./channel/...
go test ./core/types ./core/bus ./core/config
go build $(go list ./... | grep -v '/jsonRpc/schema')
go vet $(go list ./... | grep -v '/jsonRpc/schema')
```

前端 bodaWay：

```bash
node <ui-bridge-generation skill>/scripts/audit_bridge.mjs <View>
npm run menu:descriptions:check
npx tsc -b
npx oxlint <修改文件>
```

不得运行裸 `go test ./...`。

## 10. Implementation Plan

### 10.1 Phases

#### Phase 1: Contracts and Config

Deliver:

- 配置结构和默认值。
- DTO 与 `Event.Terminal`。
- WS 协议类型、载荷和错误码。
- Hello 扩展。

Exit:

- 全仓 build 通过。
- 配置关闭时现有测试通过。

#### Phase 2: Executor Registry and Targeted UI

Deliver:

- Hub executor registry。
- executor.ready/unready/revoked。
- `Request(ctx, sessionID, targetID, req)`。
- UI response clientID 校验。
- UI tool targetID 传递。

Exit:

- 多标签接管、忙碌拒绝、精确投递测试通过。

#### Phase 3: Delegation Service and Main Wiring

Deliver:

- `channel.Delegator` 接口。
- `core/delegation.Bus` / `Manager`。
- task map 和 result relay。
- `channel.Manager.SendDelegatedText`。
- main 按以下顺序装配：
  1. 创建 Bus、DB、Manager、UI Bridge。
  2. 创建通用 `delegation.Bus`，构造 `ws.Server` 但不 Start。
  3. 用 `CommonParams.Delegator=delegationBus` 初始化通道管理器。
  4. 启动 Manager。
  5. 启动 WS Server。
  6. 把 WS 注册为 `web` 执行器。
  7. 启动所有外部通道。
  7. 注入 UI transport，调用 `MarkInteractive`。

Exit:

- 无企业微信网络也能通过 stub Delegator 完成端到端投递测试。

#### Phase 4: WxCom Split and Result Reply

Deliver:

- chattype 解析、分身配置、user_map。
- 私聊/白名单分流。
- 即时受理和最终结果回复。
- 停止命令映射。
- queued/non-terminal error 处理。

Exit:

- 普通 WX 流程回归通过。
- 分身成功、失败、停止、HITL fallback 测试通过。

#### Phase 5: Frontend Executor Lifecycle

Deliver:

- viewerID 按标签页保存。
- 分身开关和状态展示。
- ready/unready/reconnect/revoked。
- targetID 校验。
- action effect 与 read-only 二次拦截。

Exit:

- 前端 type check、lint、页面桥审计通过。
- 浏览器与后端联调完成。

#### Phase 6: Documentation and Rollout

Deliver:

- `core/ws/README.md`。
- `channel/wxcom/README.md`。
- 配置样例和排障日志说明。
- 默认关闭发布。

Exit:

- 双开关默认关闭。
- 单账号、单用户灰度验证通过。

### 10.2 Issue Mapping

| Local Issue | SPEC Sections | Priority | Depends On |
| --- | --- | --- | --- |
| DT-1 Config and contracts | 3, 4.1-4.6, 5.6 | high | — |
| DT-2 Executor registry | 2, 3.2, 5.1-5.2, 5.7 | high | DT-1 |
| DT-3 Targeted UI | 4.2, 5.8, 7.1 | high | DT-2 |
| DT-4 Delegation and result relay | 3.2, 5.3-5.5, 6 | high | DT-2, DT-3 |
| DT-5 WxCom split | 4.5, 5.3-5.5, 6 | high | DT-4 |
| DT-6 Frontend lifecycle | 4.2, 5.7, 7.3 | high | DT-2 |
| DT-7 E2E and docs | 9, 10.1 | medium | DT-4, DT-5, DT-6 |

### 10.3 Incremental Delivery

- 所有配置默认关闭。
- Phase 1-3 可在无企业微信流量时合并。
- Phase 4 先只在单个企业微信账号启用。
- Phase 5 前端开关默认关闭。
- 灰度顺序：开发账号 -> 单个内部用户 -> 小范围受信用户。
- 任何异常可只关闭 WX 账号 `digital_twin.enabled` 回退。
- 通用总线故障可关闭根配置 `delegation.enabled`。

## 11. Open Questions & Risks

### 11.1 Unresolved Questions

1. 第一阶段是否允许只读 Agent 使用 shell/MCP；当前 SPEC 明确不把它们视为只读沙箱。
2. 企业微信重复消息是否需要消息 ID 去重；当前第一阶段不去重。
3. 多实例部署时间点；当前实现只支持单进程。
4. 写操作阶段是否需要企业微信卡片确认或 Web 页面确认。

### 11.2 Technical Risks

| Risk | Impact | Mitigation |
| --- | --- | --- |
| 排队 `EventError` 被误判终态 | 提前回复并丢失最终结果 | 新增 `Event.Terminal` 并覆盖测试 |
| 多标签接管错误 | 操作错误页面 | targetID=viewerID、单执行器、忙碌拒绝 |
| 只读仅限制 UI | Agent 仍可通过其他工具写数据 | 受信用户灰度，后续按任务限制工具组 |
| 执行器断线 | UI 工具连续失败 | 立即失败并回传，不自动切换执行器 |
| 前端动作 effect 标注遗漏 | 业务动作在 read mode 被拒或误放 | 缺省按 action，二次校验 |
| 结果映射仅内存 | 重启丢失最终回复 | 第一阶段接受，写阶段引入持久化 |
| 企业微信回复失败 | 用户看不到最终结果 | 记录日志，不重复消费任务 |
| 当前 main 启动顺序不支持注入 | 委派接口拿不到 WS | 明确调整装配顺序并加启动测试 |

### 11.3 Assumptions

- Go 版本为 1.27，遵循现有 stdlib testing。
- 前端页面桥可传递当前请求的 mode 到 snapshot/action policy。
- 企业微信回调中的 `from.userid` 可用于身份映射。
- 单实例部署是第一阶段运行前提。
- 第一阶段只面向受信内部用户。
- 不修改 `codex/jsonRpc/schema/`。
