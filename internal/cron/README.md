# internal/cron — 定时任务

定时任务的持久化、调度、触发回流与 agent 工具。触发出来的消息与真人消息同构，走**同一条入站链路**
（渠道白名单、默认 agent、数字分身分流都会生效），不复制渠道逻辑。

```text
internal/cron/
├── manager.go   Manager：任务 CRUD、6 位秒级 cron 校验、调度引擎（robfig/cron with seconds）
├── trigger.go   到点触发：把任务还原成普通 InputMessage 交回渠道路由
└── tool.go      agent 工具组：task_add / task_list / task_delete
```

---

## 1. Manager

| 字段/方法 | 说明 |
| --- | --- |
| `store db.ITask` | 任务存储（`db.Task`，含 `SessionID`、`Content`、`Cron`、`OneTime`、`Enabled`） |
| `router InboundRouter` | 渠道入站路由（`channel.Manager` 实现），`SetInboundRouter` 在 `internal.New` 注入 |
| `Start(ctx)` | 加载全部任务 → **先全部校验** cron → 逐个 `scheduleLocked`（失败回滚已挂 job）→ `engine.Start()`；重复调用忽略 |
| `Stop()` | 移除全部 job 并停引擎；可重复调用 |
| `AddTask(task)` / `SaveTask` | ID 为空生成；校验 cron；先落库再换调度（保存失败不影响现有 job）；`Enabled=false` 只保存不调度 |
| `DeleteTask(id)` | 先移除调度再删存储 |
| `Tasks()` / `NextRun(id)` | 查询列表 / 下次触发时间（管理端用） |
| `Tools()` | 返回 `cron` 命名空间工具组，`Manager.AttachTools` 挂给服务端 agent |

`internal.Manager` 在 `Start` 里把 `cron.Start` 放在 `channels.StartAll` **之后**，保证到点消息能走渠道入站链路。

---

## 2. 触发链路

```text
cron 引擎到点 → runTask(taskID)
  1. store.QueryByID(taskID)（带出关联 Session）
      · 任务不存在或 session 为空 → 记错误日志，结束
  2. inboundMessage(task):
       ID       = "task_" + uuid          // 前缀让渠道回复走主动消息而不是流式回复
       Content  = task.Content
       Sender   = {Session: session.SessionID, Channel, AccountID, ChatID,
                   SenderID: session.UserID, ChatType: direct}
       Metadata = {task_id: task.ID}      // 关键：带 task_id 的消息不会被数字分身层当成「停止」命令
  3. publish(ctx, msg)：
       有 router（channel.Manager）→ router.PushInputMessage
           · 来源渠道已注册 → base.Channel 走白名单/默认 agent/数字分身策略快照 → 总线
           · 未注册（如 ws）→ 直接 bus.PushInptMessage
       无 router → bus.PushInptMessage
  4. 一次性任务（OneTime=true）触发后 DeleteTask
```

- 任务归属当前会话（`db.Task.SessionID`），触发消息的 `Sender` 复用会话的 Channel/AccountID/ChatID/UserID。
- 白名单拒绝时：`channel.Manager.PushInputMessage` 会补发 `SenderNotAllowedText`（与真人消息反馈一致）。
- 数字分身：`delegation.Layer` 对带 `task_id` 的消息不做停止命令判断，照常按策略委派；离线时也不降级为普通助手。

---

## 3. Agent 工具（`tool.go`）

| 工具 | 作用 |
| --- | --- |
| `task_add` | 创建/修改定时任务（自然语言时间由模型换算为 6 位秒级 cron；一次性任务用 `is_once`） |
| `task_list` | 查询当前会话的任务 |
| `task_delete` | 删除任务 |

工具参数里的 `task_desc` 会在触发时作为 prompt 直接发给模型执行，因此 description 强约束模型写清执行指令。
工具通过 `state *common.AgentMessage` 取当前会话作为任务归属。

---

## 4. 关键分支点

| 位置 | 分支 | 行为 |
| --- | --- | --- |
| `Start` | 任一任务 cron 非法 | 整体报错，不挂任何 job |
| `Start` | `scheduleLocked` 中途失败 | 回滚已挂 job 并返回错误 |
| `AddTask` | 保存失败 | 现有调度不变（不静默停跑） |
| `AddTask` | `Enabled=false` | 只保存，不挂调度 |
| `runTask` | 任务或关联 session 不存在 | 记日志，不投递 |
| `publish` | 有 router 但来源渠道未注册 | 退回消息总线 |
| `runTask` | `OneTime=true` | 触发后删除任务 |
| `delegation.Layer` | 消息带 `task_id` | 不当作人工停止命令 |

测试：`manager_test.go`（CRUD/调度/启停/一次性任务）、`tool_test.go`（工具行为）。
