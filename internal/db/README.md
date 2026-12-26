# internal/db — 持久化

会话 / 线程 / 轮次 / 事件 / 定时任务 / 配置（revision、激活、审计、配置表）的 GORM 存储。
上层只依赖 `ISession` / `ITask` / `IConfig` 三个窄接口；没有数据库连接时全部退化为空实现（`noop.go`），
调用方无需判空。

```text
internal/db/
├── db.go              Data：聚合 Session/Task/Config；空存储退化为 noop
├── storage.go         NewSQLiteStorage（单连接 + WAL + busy_timeout）/ NewMysqlStorage
├── session.go         Session 表、ISession 接口、Init（AutoMigrate + 回填）
├── thread.go          SessionThread（thread 与线程作用域 ThreadKey）
├── turn.go            SessionTurn（逻辑轮次）、恢复查询与更新
├── turn_event.go      TurnEvent（原始协议事件 / 回放帧）
├── task.go            Task（定时任务）
├── seq_order.go       按主键 seq 排序取整行（避免 MySQL filesort 扫大字段）
├── config.go          ConfigRevision / ConfigActive / ConfigAudit / IConfig
├── config_tables.go   配置表结构（runtime/channel/agent/provider/mcp/user_mappings…）
├── config_tables_store.go  配置表整包读写（revision payload）
└── noop.go            空实现
```

---

## 1. 数据模型

### 1.1 Session（来源会话）

| 列 | 说明 |
| --- | --- |
| `session_id` (unique) | `ws_<userID>_<chatID>` / `wxcom:<acc>_<bot>_<chat>[_sender]` / `ws_<U>_twin_<viewer>` |
| `channel` / `account_id` / `chat_id` / `user_id` | 来源归属（会话键的组成部分） |

`SessionSave` 首次创建后保留原 `CreateTime`；`SessionSearch`/`SessionChannels` 给筛选与列表用。

### 1.2 SessionThread（Codex thread）

| 列 | 说明 |
| --- | --- |
| `thread_id` (PK) | Codex thread id |
| `session_id` (index) | 所属会话（UI 线程列表、删除、用量都按它或 thread_id） |
| `thread_key` (index) | **线程作用域键**：普通会话 = `session_id`；数字分身委派 = `messages.ThreadKey(...)`（`delegation:<hash>`） |
| `agent` (index) | 使用的 agent（同会话换 agent 会另起 thread） |
| `create_time` / `last_update` | TTL（1h 复用）与排序 |
| `token_usage`（embedded） | 该 thread 累计用量 |
| `isdel` | 软删除（历史轮次/回放会过滤） |

- `ThreadSave`：空 `ThreadKey` 自动取 `SessionID`；`thread_id` 冲突只更新 `last_update`。
- `LastThread(ctx, threadKey, agent)`：按 `thread_key + agent + isdel=false` 取最近一条（`ThreadKey` 是选取线程的作用域键）。
- `ThreadList(sessionID)` / `ThreadPage(Channel, AccountID, SessionID, 游标)`：会话内/用户维度线程分页；
  用户维度通过 JOIN `sessions` 过滤（不用 LIKE 前缀，避免 `ws_alice` 误命中 `ws-alice`）。
- `ThreadDelete(sessionID, threadID)`：只把 `isdel` 置 true；对应轮次/事件查询会排除已删线程。

### 1.3 SessionTurn（逻辑轮次）

| 列 | 说明 |
| --- | --- |
| `req_id` (unique) | 入站请求 ID（= `InputMessage.ID`） |
| `turn_id` (index) | 逻辑 TurnID（恢复后不变，前端回放/消息归属稳定） |
| `run_turn_id` (index) | 本次实际 app-server turn ID（恢复续跑后更新） |
| `thread_id` / `session_id` / `agent` | 归属 |
| `question` / `answer` / `is_completed` | 内容与完成态 |
| `recovery_status` / `recovery_attempt` / `recovery_error` | 恢复状态机（running/interrupted/recovering/completed/failed） |
| `source_channel` / `source_account_id` / `delegation` | 数字分身来源与 `DelegationContext` JSON（恢复时重建委派） |
| `model_context_window` / `token_usage`（embedded） | 用量 |

关键方法：

- `RequestSave`：轮次开始即落库（状态 running）；
- `TurnSave`：按 `req_id` 更新（零值不覆盖已有字段）；
- `TurnList`：按会话/线程分页，`seq` 升序；`Since` 供断线补发；
- `TurnListRecoverableByAgent`：恢复扫描（`agent=? AND is_completed=false` 且 `recovery_status in running/interrupted/recovering/completed`，排除已软删线程，按时间窗口/上限）；
- `TurnRecoveryUpdate`：更新恢复状态（`runTurnID` 空保留原值，`attempt<0` 保留原次数）；
- `TurnQueryByID` 按逻辑 turnID 查；`TurnTokenUsage` 累加用量。

### 1.4 TurnEvent（事件落库）

`id`(unique) / `seq`(PK auto) / `thread_id` / `turn_id`(逻辑) / `run_turn_id`(实际) / `type` / `method` /
`raw_data`(JSON 原始载荷) / `create_time`。

- `TurnEventUpsert` 幂等写入；`TurnEventList` 按 `TurnIDs/RunTurnIDs/ThreadID/Methods/AfterSeq` 查询（分页上限 20000）；
- `TurnEventOpenTurns`：找时间窗内「有 started 无 completed」的轮次（事件对账用）；
- `TurnEventDeleteByMethods`：清理逐 token 的增量帧；
- `seq_order.go`：先按 seq 取主键再取整行，避免 MySQL filesort 携带大字段。

### 1.5 Task（定时任务）

`id` / `name` / `description` / `enabled` / `one_time` / `cron` / `session_id` / `content`。
`QueryByID` 会带出关联 `Session`（触发时构造 Sender 用）；`TaskQueryBySessionID` 供 agent 工具查询当前会话任务。

### 1.6 配置表（`config.go` / `config_tables.go`）

- `config_revision`（revision payload）、`config_active`（当前 active revision）、`config_audit`（操作审计）；
- 配置表：`config_runtime`、`config_channels`/`config_channel_accounts`/`config_channel_digital_twins`/
  `config_thread_bindings`、`config_agents`、`config_providers`、`config_mcps`（及 args/env/headers）、
  `config_user_mappings` 等；`LoadConfigTables` 整包读，`IConfig` 负责 revision 创建/激活/审计。

---

## 2. 初始化与迁移

- `NewData(storage)`：有连接时创建 `sessionStorage/taskStorage/configStorage` 并各自 `Init()`；无连接用 noop。
- `Init()`（session）：`AutoMigrate(Session, SessionThread, SessionTurn, TurnEvent)` 后执行回填：
  - `backfillRunTurnID`：旧数据 `run_turn_id` 为空的补成 `turn_id`（`turn_events` 同理）；
  - `backfillThreadKey`：`thread_key` 为空的补成 `session_id`（普通会话升级后继续复用原 thread；
    旧的共享 twin thread 归为 session 级，委派任务按新作用域各开 thread）。
- 回滚：新增列可保留，旧代码忽略；无需手工 SQL。

---

## 3. 存储实现与性能约定

- SQLite：`journal_mode(WAL)` + `busy_timeout(5000)`，连接池收敛为 1（单写者，避免锁等待）；
- MySQL：`parseTime` + `utf8mb4`，连接池 100 / 空闲 10 / 生命周期 1h；
- 事件落库由 `ext.SessionExtension` 的后台队列按会话串行写入（`persistWorkers=4`），不阻塞事件读循环；
- 列表/历史查询统一走 `TurnQuery`/`TurnEventQuery` 的 Limit 归一化（默认 200/500，硬顶 1000/20000）；
- `seq_order.go` 的两段式查询（先取 seq 再取整行）避免大字段参与排序。

---

## 4. 关键分支点

| 位置 | 分支 | 行为 |
| --- | --- | --- |
| `NewData` | `storage==nil` 或连接无效 | 三个接口全部 noop（读返回空，写忽略） |
| `LastThread` | 作用域 key 无记录 | 返回 nil（调用方按新 thread 处理） |
| `ThreadSave` | `ThreadKey` 为空 | 自动取 `SessionID`（兼容普通会话） |
| `ThreadSave` | `thread_id` 已存在 | 只更新 `last_update`（不改 thread_key） |
| `TurnSave` | 字段为零值 | 跳过更新（不覆盖已有值） |
| `TurnRecoveryUpdate` | `runTurnID` 空 / `attempt<0` | 保留原值 / 原次数 |
| `ThreadDelete` | 线程已删 | 后续 `ThreadQueryByID`/轮次/事件查询都过滤掉 |
| `TurnEventOpenTurns` | 时间窗内无未收敛轮次 | 返回空（对账无需处理） |

测试：`session_test.go`、`recovery_test.go`、`db_test.go`、`config_test.go`、`seq_order_test.go`、
`thread`/`turn_event` 覆盖见 `session_test.go` 与各 `*_test.go`。
