# 企业微信智能机器人通道（wxcom）

`internal/channel/wxcom` 是运行在企业微信智能机器人 WebSocket 长连接上的通道实现：
负责协议适配、消息归一化、媒体下载/解密、流式回复、模板卡片，以及企业微信侧的
`send_file`。数字分身分流、任务收敛和审批回执不在本包内完成，分别由
`internal/delegation` 与 `internal/common.MessageBus` 承接。

## 包结构与职责

```
internal/channel
├── manager.go            通道管理器：工厂装配、入站/出站分发、数字分身策略热更新
├── factory.go            通道工厂注册表（按类型创建实例）
├── thread_binding.go     会话到通道/Agent 的显式绑定
├── config/               通道配置结构（wxcom、thread_bindings、digital_twin）
├── base/                 通用通道基座：白名单、默认 Agent、策略快照、StreamBuffer
└── wxcom/
    ├── factory.go        向 channel 注册 wxcom 工厂
    ├── wxcom.go          Channel 实现：Start/Stop/SendMessage/HandleEvent/SendText/HandleRequest
    ├── handler.go        sdk.IWsHandler：入站消息、事件、审批卡片、回复
    ├── convert.go        协议帧 <-> messages 结构转换、回复体与卡片构造
    └── sdk/              底层协议：WebSocket 连接、认证、心跳、重连、回复队列/回执、加解密、上传下载
```

职责边界：

| 层 | 负责 | 不负责 |
|----|------|--------|
| `wxcom` | 协议解析、消息归一化、媒体处理、流式/卡片回复、`send_file` | 数字分身是否启用、白名单、审批路由 |
| `base.Channel` | 白名单校验、`Sender` 回填、默认 Agent、附带 `DelegationPolicy` 快照、`SyncInput` 转发 | 具体协议、任务跟踪 |
| `channel.Manager` | 工厂装配、通道注册、出站按通道分发、会话绑定、策略热更新 | 具体平台协议 |
| `internal/delegation` | 按 `DelegationPolicy` 决定是否委派/拒绝/停止；任务跟踪、结果回发、恢复 | 企业微信协议细节 |
| `internal/common` | 消息总线、`messages` 结构、业务事件分发、同步请求/审批入口 | 平台适配 |

## 核心流程

### 入站消息

```
企业微信 WebSocket 回调（aibot_msg_callback）
  └─ sdk.WsManager.receiveLoop → handleFrame → handler.OnMessage(frame)
       └─ wsHandler.handleMessage(frame)                  // 独立 goroutine
            ├─ messageConvert.ToWsMessage(frame)          解析 text/image/mixed/voice/file
            ├─ messageConvert.ToInputMessage(msg)         归一化为 messages.InputMessage
            │    ├─ single: ChatID = userid；group: ChatID = chatid
            │    ├─ ChatType 映射为 direct/group
            │    ├─ 媒体写入 Media（保留 URL/aeskey）
            │    ├─ 纯媒体消息暂存 mediaMsgStore，等下一条用户消息合并
            │    └─ Metadata: req_id、wx_msgtype
            ├─ sdk.WsManager.ProcessMedia(ctx, inbound)   下载并解密媒体
            │    ├─ 图片/音频：Base64 + MimeType + filename（清空临时 URL）
            │    └─ 文件：落盘 ./tmp（files.TempFile）+ filename
            └─ base.Channel.PushInputMessage(ctx, inbound)
                 ├─ 白名单校验（ErrSenderNotAllowed）
                 ├─ 回填 Sender.Channel / AccountID，写入默认 Agent
                 ├─ 启用数字分身时附带 DelegationPolicy 快照
                 └─ common.MessageBus.PushInptMessage
                      └─ Agent 入站消费 → delegation.Layer.Handle
                           ├─ 未启用分身：返回 false，继续常规 agent 流程
                           └─ 启用分身：委派 / 拒绝 / 停止，返回 true 消费消息
```

说明：

- 单聊（`chattype=single`）的 `ChatID` 使用 `userid`；群聊（`chattype=group`）使用 `chatid`。
- 文本开头的 `@机器人` 会被去掉。
- 只有媒体没有文本的消息不会立刻投递，会按
  `channel_account_chat_sender` 暂存，等该来源的下一条文本消息合并后一起投递；
  `mixed` 消息则直接合并文本与图片。
- 语音消息取企业微信转写后的文本作为 `Content`。
- 频道实例名形如 `wxcom:<accountID>`；`Sender.AccountID` 使用企业微信 `bot_id`。

### 出站消息与流式回复

```
Agent 事件（*messages.Event）
  └─ common.MessageBus.PushEvent
       └─ channel.Manager.dispatchOutbound
            ├─ ThreadBinding 优先，否则按 msg.Sender.Channel 路由
            ├─ reasoning/message/finished：ch.SendMessage(ctx, event)
            └─ 其他事件：ch.HandleEvent(ctx, event)
                 └─ wxcom.Channel
                      ├─ SendMessage → base.StreamBuffer（accumulate 模式）→ sendStream
                      └─ sendStream → sdk.WsManager.SendReply(reqID, body, cmd)
                           ├─ 按 req_id 入 Worker 队列（3 workers）
                           ├─ 同 req_id 串行，不同 req_id 并行
                           └─ 等待企业微信回执（10s 超时）
```

流式回复约定：

- `event.ReqID` 作为企业微信回复的 `req_id`；同一 `req_id` 的更新串行发送。
- `Message.IsDetla == true` 为中间帧，`false` 为最终帧；流式 ID 默认取 `req_id`，
  每结束一轮递增 `reqID_<n>`，避免新回答复用已结束的流。
- `req_id` 为空或以 `task_` 开头（定时任务等主动触发）时走 `aibot_send_msg`
  主动发送，只在最终帧发送 Markdown。
- 流式更新返回 `stream message update expired` 时，会递增流式 ID 重试一次，
  并用 metadata `is_retry` 防止重复重试。
- `base.StreamBuffer` 使用累积模式：上游给增量，缓冲内累积成完整内容再发送；
  每个 `ReqID` 独立缓冲与 worker，最终帧（`EventFinished`）等当前内容发完再退出。

`HandleEvent` 处理：

| 事件 | 行为 |
|------|------|
| `EventMessageStart` / `EventReasoningStart` | 记录日志 |
| `EventToolStart` / `EventToolCompleted` | 记录日志（工具名/参数） |
| `EventApproval` | 仅当 `Message.Approval.Method == "uiActApproval"` 时发送审批按钮卡片 |
| `EventRequestResolved` | 向来源会话发送“审批已失效，操作未执行” |
| `EventError` | 记录错误并尝试将错误文本发回会话 |

### 事件回调与审批

```
模板卡片点击（aibot_event_callback / template_card_event）
  └─ wsHandler.handleEvent
       ├─ 构造 Sender：Channel=wxcom:<account>，AccountID=bot_id
       ├─ decision = lower(trim(event_key))
       └─ resolveUIApproval(sender, task_id, decision)
            └─ base.Channel.SyncInput → common.MessageBus.SyncInput
                 └─ UIActionApprovalGate.HandleSyncInput → ResolveUIApproval
                      ├─ 命中等待中的 ui_act 审批：更新卡片（已允许/已拒绝/处理失败）
                      ├─ task_id 以 ui- 开头但未命中：更新卡片“审批已失效”
                      └─ 未命中且不是 ui- 任务：作为普通模板卡片事件投递到入站流程
```

- 审批卡片的 `task_id` 使用审批事件 ID（`ui-...`）；卡片按钮 ID 为 `accept` / `decline`。
- 数字分身审批通过 `channel.SyncInput` 回到注册在总线上的审批入口
  （`MessageBus.RegisterSyncInput`），不再由通道直接持有审批回调。
- 普通模板卡片事件通过 `base.Channel.PushInputEvent` 进入流程，附带 metadata：
  `event_type`、`event_key`、`event_task`，以及 `req_id`。
- 反馈事件 `feedback_event` 同样通过 `PushInputEvent` 投递。
- `enter_chat` 事件当前只解析，不自动投递/回复（保留扩展位）。

### 定时任务等内部触发

`internal/cron` 产生的消息通过
`channel.Manager.PushInputMessage(ctx, msg)` 回到来源渠道：

- 来源不是已注册渠道（如 `ws`）时，直接投递消息总线。
- 来源是已注册渠道时，经 `base.Channel.PushInputMessage` 做白名单、默认 Agent
  和数字分身策略快照后再进入总线。
- 白名单拒绝时，由 `Manager` 通过 `TextSender` 回复
  `base.SenderNotAllowedText`；错误类型为 `base.ErrSenderNotAllowed`。
- 定时任务消息带 `task_id` metadata，不会被 `delegation.Layer` 当作人工“停止”命令。

### 企业微信 `send_file`

`SendFileTool` 通过总线同步请求 `SyncEventTypeSendFile` 调用通道的
`HandleRequest`：

```
internal/agents/tools.SendFileTool
  └─ common.MessageBus.SyncEvent(SyncEventTypeSendFile, event)
       └─ 按 event.Sender.Channel 路由到 wxcom.Channel.HandleRequest
            ├─ 读取本地文件或下载 http URL
            ├─ sdk.WsManager.UploadMedia（init/chunk/finish + MD5）
            ├─ 使用 aibot_send_msg 发送文件（避免与进行中的流式回复冲突）
            └─ 返回 InputMessage{Content: "✅ 文件已成功发送"}
```

数字分身场景下，`SendFileTool` 还会根据 `Delegation.Origin` 额外投递 Web 侧，
企业微信侧发送成功才算成功。

## 数字分身分流

企业微信只负责把协议归一化成 `InputMessage`，并把账号级策略快照附在
`InputMessage.DelegationPolicy` 上。是否委派、拒绝提示、停止命令、任务收敛由
`internal/delegation` 统一处理。

```json
{
  "channels": {
    "wxcom": {
      "accounts": {
        "work": {
          "enabled": true,
          "bot_id": "your-bot-id",
          "secret": "your-bot-secret",
          "default_agent": "codex",
          "allowed_ids": ["wx-user-1"],
          "digital_twin": {
            "enabled": true,
            "mode": "action",
            "private_chat_only": true,
            "allowed_senders": ["wx-user-1"],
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

规则：

- `digital_twin.enabled` 默认关闭；`mode` 可选 `read`（默认）或 `action`。
- `private_chat_only` 默认 `true`，群聊不会触发委派。
- `allowed_senders` 为空表示不额外限制（仍受企业微信后台权限约束）。
- `user_map` 为空时直接用企业微信 `userid` 作为 Web userID；映射为空值时拒绝。
- 内容为空的消息（纯媒体在合并前）不委派，继续走常规流程。
- 「停止 / stop / /stop」停止该来源（thread 作用域）的全部活动数字分身任务：
  中断运行中的 turn、移除排队中的同来源任务；没有匹配任务时回退取消常规会话并回复“已停止当前处理”。
  同一执行会话下其他来源不受影响。
- 委派成功以流式消息占位受理文案（`DelegationResult.AckText`，默认“已转给在线数字分身，正在执行”）：
  绑定原消息 `req_id`、`streamID=<req_id>_dt`、`finish=false`；任务终态/停止时用同一 `streamID` +
  `finish=true` 原地覆盖同一条气泡。流式失败或超过 10 分钟更新窗口时退回 `SendText` 补发一条文本。
- 数字分身任务需要人工确认（`user_input` / `approval` 事件）时，取消执行会话并提示
  用户到 Web 页面处理。
- 任务跟踪、结果回发、取消和重启恢复由 `internal/delegation.Manager` 负责；
  通道通过 `channel.Manager.SendText`（文本兜底）与 `channel.Manager.SendStream`（流式占位/覆盖）提供回发能力。
- 运行时热更新：
  - `channel.Manager.ApplyDigitalTwinPolicy(name, policy)` 替换完整策略；
  - `channel.Manager.SetDigitalTwinEnabled(name, enabled)` 单独切换开关；
  - 每次入站会取一份策略快照，运行中切换不会影响已经进入流程的消息。

当前运行时装配（`main.go`）：

```
common.MessageBus
  ├─ delegation.Bus（注册 ws / twinrunner 执行器）
  ├─ delegation.Manager（任务跟踪、结果回发、恢复；实现 Recovery）
  ├─ delegation.Layer（入站策略分流）→ 注册为 agents Extension 的 HandleInput
  ├─ internal/channel.Manager（通道工厂与分发；实现 TextSender）
  └─ internal.Manager.handleSyncInput（注册在 MessageBus.RegisterSyncInput）
```

## 配置

配置类型在 `internal/channel/config`：

```go
type ChannelsConfig struct {
    WxCom          *WxComChannelConfig   `json:"wxcom"`
    ThreadBindings []ThreadBindingConfig `json:"thread_bindings"`
}

type WxComChannelConfig struct {
    Enabled  bool                          `json:"enabled"`
    Accounts map[string]WxComAccountConfig `json:"accounts"`
}

type WxComAccountConfig struct {
    Enabled           bool     `json:"enabled"`
    BotID             string   `json:"bot_id"`
    Secret            string   `json:"secret"`
    WSURL             string   `json:"ws_url,omitempty"`
    HeartbeatInterval int      `json:"heartbeat_interval,omitempty"`
    ReconnectInterval int      `json:"reconnect_interval,omitempty"`
    MaxReconnect      int      `json:"max_reconnect,omitempty"`
    RequestTimeout    int      `json:"request_timeout,omitempty"`
    AllowedIDs        []string `json:"allowed_ids"`
    DefaultAgent      string   `json:"default_agent"`
    DigitalTwin       *DigitalTwinConfig `json:"digital_twin,omitempty"`
}
```

账号配置与默认值（`sdk.WxComConfig.SetDefaults`）：

| 字段 | 默认值 | 说明 |
|------|--------|------|
| `bot_id` / `secret` | 必填 | `Validate` 缺失时报 `ErrBotIDRequired` / `ErrSecretRequired` |
| `ws_url` | `wss://openws.work.weixin.qq.com` | 自定义 WebSocket 地址 |
| `heartbeat_interval` | `30000` ms | 心跳间隔 |
| `reconnect_interval` | `1000` ms | 重连基础延迟，指数退避，最大 30s |
| `max_reconnect` | `10` | `-1` 表示无限重连 |
| `request_timeout` | `10000` ms | 普通命令请求超时 |
| `allowed_ids` | 空 | 空表示不限制发送者 |
| `default_agent` | 空 | 入站消息未指定 Agent 时使用 |
| `digital_twin` | 关闭 | 数字分身策略，见上文 |

说明：

- 通道实例名为 `wxcom:<accountID>`；`accountID` 为空时名称为 `wxcom`。
- 未启用（`enabled=false`）的账号/通道会被工厂跳过；`bot_id`/`secret` 为空时初始化失败。
- 运行时 `main.go` 会把 `core/config.ChannelsConfig` 转换为
  `internal/channel.ChannelsConfig`（`channelConfigFromCore`）；其余历史通道配置不进入
  `internal/channel`。
- `thread_bindings` 用于把某个来源会话（`Channel:ChatID`）的出站事件路由到指定通道/Agent。

## 快速开始

```go
package main

import (
    "context"
    "log"

    "github.com/kinwyb/buibuiCodex/internal/channel"
    channelconfig "github.com/kinwyb/buibuiCodex/internal/channel/config"
    _ "github.com/kinwyb/buibuiCodex/internal/channel/wxcom"
    "github.com/kinwyb/buibuiCodex/internal/common"
)

func main() {
    msgBus := common.NewMessageBus(100)
    channelManager := channel.NewManager(msgBus)

    cfg := &channel.ChannelsConfig{
        WxCom: &channelconfig.WxComChannelConfig{
            Enabled: true,
            Accounts: map[string]channelconfig.WxComAccountConfig{
                "work": {
                    Enabled: true,
                    BotID:   "your-bot-id",
                    Secret:  "your-bot-secret",
                },
            },
        },
    }
    if err := channelManager.InitializeFromConfig(context.Background(), cfg); err != nil {
        log.Fatal(err)
    }
    if err := channelManager.StartAll(context.Background()); err != nil {
        log.Fatal(err)
    }
    defer channelManager.StopAll()

    select {}
}
```

接入数字分身时，还需要创建 `delegation.Bus / Manager / Layer` 并把
`layer.Handle` 设到 Agent 入站入口；接入审批时，需要把
`UIActionApprovalGate.HandleSyncInput` 注册到 `MessageBus.RegisterSyncInput`。
完整装配见根 `main.go`。

## 消息类型

### 入站消息（`sdk.MsgType*`）

| 类型 | 常量 | 转换为 `InputMessage` |
|------|------|------------------------|
| 文本 | `MsgTypeText` | `Content` |
| 图片 | `MsgTypeImage` | `Media{Type: image, URL, metadata.aeskey}` |
| 图文混排 | `MsgTypeMixed` | 文本进 `Content`，图片进 `Media` |
| 语音 | `MsgTypeVoice` | 转写文本进 `Content` |
| 文件 | `MsgTypeFile` | `Media{Type: file, URL, metadata.aeskey}` |

媒体下载（`sdk.WsManager.ProcessMedia`）：

- 图片/音频：下载解密后写 `Base64`、`MimeType`、`filename`，清空原 URL；
- 文件：下载解密后通过 `internal/files.TempFile` 落盘到 `./tmp`，`URL` 改为本地路径，
  `MimeType` 记录扩展名，`filename` 写入 metadata；
- 下载失败只记录日志，不阻塞整条消息；
- 纯媒体消息会暂存，等同一来源的下一条用户消息合并后一起处理。

Metadata 约定：

| key | 说明 |
|-----|------|
| `req_id` | 企业微信入站 `req_id`，出站回复透传 |
| `wx_msgtype` | 原始企业微信消息类型 |
| `aeskey` | 媒体解密密钥（`messages.Media.Metadata`） |
| `filename` | 媒体文件名（`messages.Media.Metadata`） |
| `event_type` / `event_key` / `event_task` | 模板卡片/反馈事件信息 |
| `task_id` | 定时任务等内部触发来源的任务 ID |

### 出站消息

| 类型 | 说明 |
|------|------|
| `MsgTypeStream` | 流式回复（`aibot_respond_msg`，同一 stream ID 更新） |
| `MsgTypeMarkdown` | 主动发送/最终帧 Markdown（`aibot_send_msg`） |
| `MsgTypeTemplateCard` | 模板卡片回复/更新 |

## 模板卡片

卡片协议结构和常量在 `internal/channel/wxcom/sdk/types.go`，适配器内部的
`wsHandler` 负责回复/更新卡片；`convert.go` 提供常用卡片构造函数：

```go
card := wxcom.NewTextNoticeCard("标题", "描述内容")
card := wxcom.NewButtonInteractionCard("审批申请", "请选择操作",
    []sdk.CardButtonOption{{ID: "accept", Text: "允许"}, {ID: "decline", Text: "拒绝"}},
    "ui-123")
card := wxcom.NewVoteInteractionCard("投票标题", []sdk.CardSelectOption{{ID: "opt1", Text: "选项A"}}, "vote-1")
card := wxcom.NewMultipleInteractionCard("问卷调查", []sdk.CardSelectItem{ /* ... */ }, "survey-1")
```

支持的卡片类型：`text_notice`、`news_notice`、`button_interaction`、
`vote_interaction`、`multiple_interaction`。

企业微信要求卡片事件 5 秒内完成更新；`wsHandler` 用异步 goroutine 更新审批结果
卡片，`task_id` 必须与回调一致。

## 事件类型

| 事件 | 常量 | 当前处理 |
|------|------|----------|
| 进入会话 | `EventTypeEnterChat` | 解析保留，当前不自动投递/回复 |
| 模板卡片事件 | `EventTypeTemplateCardEvent` | 审批回执（SyncInput）或投递为普通输入事件 |
| 反馈事件 | `EventTypeFeedbackEvent` | 投递为普通输入事件（`PushInputEvent`） |

## 底层 SDK（`internal/channel/wxcom/sdk`）

### WebSocket 连接

- `WsManager.Connect`：连接 `ws_url`，发送 `aibot_subscribe` 认证；
- 认证成功后启动心跳与回复 worker；
- 心跳间隔 `heartbeat_interval`，连续 `DefaultMaxMissedPong=2` 次未收到 pong
  视为连接失效并重连；
- 重连采用指数退避：`reconnect_interval * 2^(attempt-1)`，上限 30s，
  受 `max_reconnect` 限制（`-1` 无限）；
- `IsConnected` / `IsAuthenticated` 分别反映连接与认证状态；
  `Channel.IsRunning()` 要求基座已启动且 WebSocket 已连接。

### 回复队列与回执

- `SendReply(ctx, reqID, body, cmd)`：按 `req_id` 入 `common.Worker`
  队列（3 个 worker，单 `req_id` 串行，不同 `req_id` 并行，单 `req_id`
  最多积压 100 条）；
- 发送前先登记 `pendingAcks`，再写 WebSocket；收到同 `req_id` 的回执帧后唤醒调用方；
- 回执超时为 `DefaultReplyAckTimeout = 10s`；超时或断连会清理 pending ack；
- `SendCommand` 不走回复队列，直接发送并等待响应（上传素材等命令使用）。

### WebSocket 命令

| 常量 | 值 | 用途 |
|------|----|------|
| `WsCmdSubscribe` | `aibot_subscribe` | 认证订阅 |
| `WsCmdHeartbeat` | `ping` | 心跳 |
| `WsCmdResponse` | `aibot_respond_msg` | 回复消息/流式回复 |
| `WsCmdResponseWelcome` | `aibot_respond_welcome_msg` | 回复欢迎语 |
| `WsCmdResponseUpdate` | `aibot_respond_update_msg` | 更新模板卡片 |
| `WsCmdSendMsg` | `aibot_send_msg` | 主动发送消息 |
| `WsCmdCallback` | `aibot_msg_callback` | 消息推送回调 |
| `WsCmdEventCallback` | `aibot_event_callback` | 事件推送回调 |
| `WsCmdUploadMediaInit` | `aibot_upload_media_init` | 上传临时素材初始化 |
| `WsCmdUploadMediaChunk` | `aibot_upload_media_chunk` | 上传分片 |
| `WsCmdUploadMediaFinish` | `aibot_upload_media_finish` | 上传完成 |

### 默认值

| 常量 | 值 |
|------|----|
| `DefaultWSURL` | `wss://openws.work.weixin.qq.com` |
| `DefaultHeartbeatInterval` | `30000` ms |
| `DefaultReconnectInterval` | `1000` ms |
| `DefaultMaxReconnect` | `10` |
| `DefaultRequestTimeout` | `10000` ms |
| `DefaultMaxMissedPong` | `2` |
| `DefaultReconnectMaxDelay` | `30000` ms |
| `DefaultReplyAckTimeout` | `10` s |

### 错误

`sdk` 定义 `WxComError`（含 `Code`/`Message`）以及：

`ErrBotIDRequired`、`ErrSecretRequired`、`ErrNotConnected`、`ErrAuthFailed`、
`ErrReplyTimeout`、`ErrQueueFull`、`ErrMaxReconnect`。

## API 参考

### `internal/channel.Manager`

| 方法 | 说明 |
|------|------|
| `NewManager(msgBus)` | 创建通道管理器 |
| `InitializeFromConfig(ctx, cfg)` | 按配置通过工厂创建并注册通道，应用会话绑定 |
| `Register(ch)` / `Unregister(name)` | 注册/注销通道（同步注册 `HandleRequest` 处理器） |
| `Get(name)` / `List()` / `ChannelCount()` | 查询通道 |
| `StartAll(ctx)` / `StopAll()` | 启动/停止全部通道与出站分发 |
| `PushInputMessage(ctx, msg)` | 将内部触发消息交给来源通道入站链路 |
| `SendText(ctx, channelName, chatID, content)` | 向指定通道发送文本（`delegation.TextSender`） |
| `SendStream(ctx, channelName, reqID, streamID, content, finish)` | 以流式消息原地更新同一气泡（`delegation.StreamReplySender`） |
| `ReplaceThreadBindings(bindings)` | 整体替换会话绑定 |
| `SetDigitalTwinEnabled(channelName, enabled)` | 运行时切换指定通道分身开关 |
| `ApplyDigitalTwinPolicy(channelName, policy)` | 运行时替换指定通道完整分身策略 |

### `internal/channel/wxcom.Channel`

| 方法 | 说明 |
|------|------|
| `NewWxComChannel(pusher, cfg, account)` | 从账号配置创建通道 |
| `NewWxComChannelWithAccount(pusher, sdkCfg, accountID, defaultAgent, digitalTwin, allowedIDs)` | 完整构造 |
| `Start(ctx)` / `Stop()` / `IsRunning()` | 生命周期 |
| `SendMessage(ctx, event)` | 接收出站事件（流式/最终文本），交给 `StreamBuffer` |
| `HandleEvent(ctx, event)` | 处理审批、失效通知、错误等状态事件 |
| `SendText(ctx, chatID, content)` | 主动发送 Markdown 文本 |
| `SendStream(ctx, reqID, streamID, content, finish)` | 以 `aibot_respond_msg` 流式消息回复原消息；同一 `streamID` 原地覆盖 |
| `HandleRequest(ctx, tp, event)` | 同步请求：`SyncEventTypeSendFile` 发送文件 |
| 嵌入 `base.Channel` 的方法 | `Name` / `AccountID` / `IsAllowed` / `PushInputMessage` / `PushInputEvent` / `SyncInput` / `SetPolicy` / `SetDigitalTwinEnabled` |

### `internal/channel/wxcom/sdk.WsManager`

| 方法 | 说明 |
|------|------|
| `NewWsManager(cfg, logger, handler, tempFile)` | 创建连接管理器 |
| `Connect(ctx)` / `Disconnect()` | 建立/断开连接（断开会清理待回执与回复队列） |
| `SendReply(ctx, reqID, body, cmd)` | 回复消息（按 reqID 串行队列 + 回执等待） |
| `SendCommand(ctx, cmd, body, timeout)` | 发送普通命令并等待响应 |
| `UploadMedia(ctx, mediaType, filename, data)` | 分片上传临时素材，返回 `media_id` |
| `DownloadFile(ctx, url, aesKey)` / `DownloadImage(ctx, media)` | 下载并解密 |
| `ProcessMedia(ctx, inbound)` | 批量处理入站媒体（回填 Base64/本地路径/MimeType/filename） |
| `SendMedia(ctx, mediaType, reqID, chatID, mediaID)` | 发送媒体消息 |

## 限制与排障

- 连接、回复队列、待回执和数字分身任务状态都在进程内；多实例部署需要外部共享状态。
- 媒体文件落盘在 `./tmp`；请关注磁盘清理。
- 单 `req_id` 回复积压超过 100 条会返回 `ErrQueueFull`；回执超时为 10 秒。
- 回复文本为空的消息不会发送；`task_` 前缀的 `req_id` 走主动发送，且只发最终帧。
- 企业微信卡片更新必须在事件回调后 5 秒内完成，超时后卡片无法再更新。
- `enter_chat` 目前只做事件解析，不自动投递；如需欢迎语请在业务侧扩展。

## 参考资源

- [企业微信智能机器人官方文档](https://developer.work.weixin.qq.com/document/path/101463)
- [Python SDK 参考](https://github.com/WechatWork/wecom-aibot-python-sdk)
