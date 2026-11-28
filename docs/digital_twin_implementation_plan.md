# Web 数字分身接入实施方案

状态：Phase 1 已实施，后续阶段按 Issue 依赖继续执行
范围：企业微信消息转在线 Web 执行器，由 agent 操作业务页面，并把最终结果回复企业微信
不包含：`codex/jsonRpc/schema/` 相关改动

## 1. 目标

实现以下闭环：

```text
企业微信私聊
  -> 解析消息来源与用户身份
  -> 查找该用户在线且已启用的 Web 执行器
  -> 以目标 Web 会话投递 InputMessage
  -> Manager -> Agent
  -> ui_observe / ui_navigate / ui_act
  -> 浏览器页面桥执行
  -> Agent 生成最终回答
  -> 服务端按 reqID 关联来源
  -> 企业微信发送最终结果
```

核心原则：

- 浏览器是数字分身的“眼睛和手”，不是消息中转站。
- 企业微信消息不通过 WebSocket 发给浏览器后再由浏览器重新提交。
- 服务端直接将任务投递到现有 `Manager -> Agent` 流程。
- Web 执行器使用自己的登录权限操作业务系统，不复制业务系统账号权限。
- 一个用户同一时刻只允许一个活动执行器，避免同一页面被多个来源并发驱动。
- 第一版只允许查询类操作；写单据、审批、删除等动作在后续阶段单独开放。

## 2. 当前能力与缺口

已具备：

- WebSocket 连接身份解析，身份最终形成 `ws_<userID>_<chatID>` 会话键。
- Hub 按 `sessionID` 维护在线浏览器订阅，并可向浏览器投递信封。
- `ui.request` / `ui.response` 反向 RPC，已支持 `observe`、`navigate`、`act`。
- `ui_observe`、`ui_navigate`、`ui_act` 三个通用工具。
- Agent 输入统一经过 `MessageBus -> Manager -> Agent`。
- 企业微信支持私聊和群聊消息接收、流式回复及主动发送文本。

当前缺口：

- 浏览器建连本身不会自动订阅会话，仅连接 WS 不等于执行器可用。
- 同一用户可能有多个页面在线，当前 UI 请求没有精确目标，先回执者胜出。
- 企业微信账号与 Web 登录身份没有绑定关系。
- 企业微信渠道没有“转数字分身”配置和分流入口。
- WS 服务不是普通 `channel.Channel`，不能直接通过通道管理器转发消息。
- 当前事件只有一个 `Channel`，无法同时表达“在 WS 执行”和“回到 WX 回复”。
- 企业微信“停止”目前取消的是 WX 自己的会话，不是实际 Web 执行会话。
- 远程任务如果发起结构化提问或审批，当前没有完整的微信回传闭环。

## 3. 推荐设计

### 3.1 身份模型

一次数字分身任务需要区分四类信息：

| 信息 | 示例 | 说明 |
| --- | --- | --- |
| Actor | `Emp001` | 实际操作权限对应的 Web 员工身份 |
| Origin | `wxcom / bot-main / wx-user-1` | 消息来源，用于立即回执、最终回复和审计 |
| Executor | `viewerID=tab-7` | 具体在线浏览器执行器 |
| Task | `reqID` | 一次消息到最终结果的任务关联 |

Web 侧 `userID` 必须来自已验证 token，企业微信侧身份必须来自企业微信回调中的 `userid`。不能信任消息正文中的用户 ID。

第一版身份映射规则：

- 默认要求企业微信 `userid` 与 Web `userID` 相同。
- 配置 `user_map` 时以映射结果为准。
- 找不到映射或目标用户没有活动执行器时，不投递任务。

### 3.2 执行会话

建议为数字分身使用独立执行会话，避免与用户当前聊天窗口的历史互相穿插：

```text
ws_<userID>_twin_<viewerID>
```

- `viewerID` 继续作为目标页面的稳定标识，前端使用 `sessionStorage` 按标签页保存。
- 服务端在 `executor.ready` 时校验会话归属，并让该连接订阅执行会话。
- Agent 事件仍通过现有 WS bridge 发给浏览器；前端可以选择不把执行会话显示在普通聊天列表中。
- 后续如果产品希望“就在当前聊天会话执行”，只需把执行会话替换为当前 `sessionID`，其余委派流程不变。

### 3.3 单执行器策略

第一版采用一个用户一个活动执行器：

1. 用户在前端主动开启“数字分身”。
2. 浏览器发送 `executor.ready`。
3. 后发送 ready 的标签页成为当前执行器。
4. 旧执行器收到 `executor.revoked`，前端更新状态。
5. 当前执行器断开时自动移除，不自动把其他标签页提升为执行器。

这样能避免“多个标签页都收到 ui.request，先回执者操作成功”的不确定行为。明确接管动作比服务端猜测哪个标签页更安全。

### 3.4 结果回传

第一版只回传最终结果，不把中间 `message_delta` 同步到企业微信。

服务端维护临时映射：

```text
reqID -> Origin
reqID -> 最后一条 message_completed 文本
```

处理规则：

- 收到 `message_completed`：保存该任务最后一条非空全文。
- 收到 `finished`：发送最终文本并删除任务映射。
- 收到 `error`：立即发送错误文本并删除任务映射。
- 任务被用户停止：回复“已停止”并删除任务映射。
- 最终文本为空：回复“任务已完成，但系统未返回文本结果”。

该映射第一版保存在内存中。服务重启后尚未回复的任务丢失，不新增数据库表。

### 3.5 离线与并发

- 没有在线执行器：立即回复“当前没有在线数字分身，请先登录 Web 系统并开启分身模式”。
- 不把离线任务排队到执行器下次上线，避免过期任务自动执行。
- 同一执行器收到的多条企业微信消息进入同一执行会话队列，由现有 Manager 会话序列保证串行。
- 用户在浏览器中手动操作同一页面时，agent 与人工操作仍可能冲突；第一版通过前端“数字分身执行中”状态提示用户，不新增页面级操作锁。

## 4. 配置设计

### 4.1 WebSocket 配置

建议新增：

```json
{
  "delegation": {
    "enabled": true,
    "allowed_channels": ["wxcom"]
  }
}
```

字段说明：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `enabled` | false | 通用数字分身总线是否启用 |
| `allowed_channels` | 空 | 允许向数字分身总线委派任务的来源渠道；空表示默认拒绝 |

### 4.2 企业微信账号配置

建议新增：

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

字段说明：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `enabled` | false | 该企业微信账号是否启用分身分流 |
| `private_chat_only` | true | 第一版只允许私聊触发 |
| `allowed_senders` | 空 | 允许使用分身的发送者；空表示依赖企业微信后台权限 |
| `user_map` | 空 | 企业微信 `userid -> Web userID`；未配置时要求两边 ID 相同 |

双开关必须同时开启：

```text
delegation.enabled = true
wxcom.accounts.<account>.digital_twin.enabled = true
```

任一关闭时，企业微信消息继续走现有普通聊天流程。

## 5. 协议设计

协议只增加消息类型和字段，不升级 `v`。

### 5.1 Hello 扩展

`system/hello.data` 增加：

```json
{
  "digitalTwin": {
    "enabled": true,
    "activeTargetID": "",
    "mode": "read"
  }
}
```

用途：

- 前端决定是否展示“数字分身”开关。
- 前端重连后恢复当前执行器状态。
- 第一版 `mode` 固定为 `read`。

### 5.2 执行器就绪

上行：

```json
{
  "kind": "client",
  "type": "executor.ready",
  "data": {
    "targetID": "tab-7",
    "capabilities": ["ui.observe", "ui.navigate", "ui.act"],
    "mode": "read"
  }
}
```

服务端行为：

- 校验数字分身功能已启用。
- 校验 `targetID` 合法。
- 以当前鉴权用户身份创建或复用执行会话。
- 让当前连接订阅执行会话。
- 将该用户的活动执行器切换到当前连接。
- 旧执行器如果存在，发送 `system/executor.revoked`。
- 返回普通 `ack`，附带执行 `sessionID`。

### 5.3 执行器取消就绪

上行：

```json
{
  "kind": "client",
  "type": "executor.unready"
}
```

服务端行为：

- 仅当前活动执行器可以取消自己。
- 清除用户的活动执行器。
- 从执行会话取消订阅。

### 5.4 执行器被接管

下行：

```json
{
  "kind": "system",
  "type": "executor.revoked",
  "data": {
    "reason": "another_tab_ready"
  }
}
```

前端收到后关闭本标签页的“分身在线”状态。

### 5.5 UI 请求目标

`ui/UIRequestData` 增加：

```json
{
  "targetID": "tab-7"
}
```

服务端不再向订阅同一会话的全部连接广播，而是按 `targetID` / `clientID` 精确投递。`ui.response` 必须来自原请求的目标连接，否则拒绝。

兼容规则：

- `targetID` 为空时保留现有普通 Web 会话行为，继续按 `sessionID` 投递。
- 数字分身委派任务必须携带 `targetID`，不能回退为会话广播。
- 前端旧版本不发送 `executor.ready`，不会成为数字分身执行器。

## 6. 分阶段实施

### 阶段 1：配置、类型和协议契约

目标：只建立可编译的配置与协议骨架，不启用行为。

后端修改点：

| 文件 | 改动 |
| --- | --- |
| `core/config/websocket.go` | 新增 `DigitalTwinConfig`、默认值、功能开关判断 |
| `core/config/channels.go` | 企业微信账号新增 `DigitalTwinConfig`、发送者白名单与 `user_map` |
| `core/types/message.go` | 新增 `DelegationContext`，承载 `taskID`、origin、targetID、mode |
| `core/ws/protocol/envelope.go` | 新增 `executor.ready`、`executor.unready`、`executor.revoked` 类型 |
| `core/ws/protocol/payload.go` | 新增执行器载荷；扩展 `HelloData`、`UIRequestData` |
| `core/ws/protocol/protocol_test.go` | 覆盖新增信封和载荷 JSON |
| `core/config/*_test.go` | 覆盖默认关闭、双开关、白名单和身份映射 |

前端修改点：

| 模块 | 改动 |
| --- | --- |
| WebSocket 协议类型 | 增加 `ExecutorReadyData`、`ExecutorUnreadyData`、`ExecutorRevokedData`、`UIRequestData.targetID` |
| Hello 模型 | 增加 `digitalTwin` 状态 |
| 兼容策略 | 旧页面忽略未知 `kind/type`，关闭配置时不发送任何执行器消息 |

验收：

- 配置默认关闭，现有行为不变。
- 所有新增协议字段可序列化/反序列化。
- 前端和后端类型字段命名一致。

### 阶段 2：Web 执行器注册与精确投递

目标：浏览器可以成为一个明确可寻址的在线执行器。

后端修改点：

| 文件 | 改动 |
| --- | --- |
| `core/ws/conn/hub.go` | 新增按用户维护的活动执行器；连接移除时自动清理；增加按 `clientID/targetID` 精确投递 |
| `core/ws/conn/hub_test.go` | 覆盖 ready 替换、断开清理、目标不存在、旧执行器撤销 |
| `core/ws/server/executor.go` | 新增 `executor.ready` / `executor.unready` 命令处理 |
| `core/ws/server/server.go` | 注册执行器命令；Hello 带数字分身状态；Stop 清理执行器 |
| `core/ws/server/ui.go` | `Request` 增加 `targetID`；等待项记录目标 `clientID`；回执校验连接一致 |
| `core/ws/server/ui_test.go` | 覆盖精确投递、错误标签页回执拒绝 |
| `core/ws/server/ui_e2e_test.go` | 使用 `targetID` 跑通 observe/act |
| `core/ui_tools.go` | 从受信任的 `DelegationContext.TargetID` 取目标，不接受模型传入目标 |

前端修改点：

| 模块 | 改动 |
| --- | --- |
| WS 建连 | 使用 `sessionStorage` 保存本标签页 `viewerID`，重连复用 |
| 分身开关 | Hello 显示可用时展示开关；用户开启后发 `executor.ready` |
| 重连处理 | 重连成功且开关仍开启时重新发送 ready |
| 撤销处理 | 收到 `executor.revoked` 后关闭开关并提示已被其他页面接管 |
| UI bridge handler | 校验 `ui.request.data.targetID` 与当前 `viewerID` 一致，不一致直接忽略 |

验收：

- 仅登录连接不会成为执行器。
- 发送 `executor.ready` 后，`ui.request` 只到指定标签页。
- 第二个标签页 ready 后旧标签页收到撤销。
- 旧标签页无法认领新执行器请求的回执。
- 连接断开后执行器自动失效。

### 阶段 3：企业微信分身分流与任务投递

目标：企业微信消息可以选择进入在线 Web 执行器，而不是普通企业微信回复流程。

后端修改点：

| 文件 | 改动 |
| --- | --- |
| `channel/wxcom/handler.go` | 解析并保留 `chattype`；补充原始消息 ID、来源发送者和账号信息 |
| `channel/wxcom/wxcom.go` | 分身开启且满足白名单/私聊限制时，优先生成委派请求，不调用普通 `PublishInbound` |
| `channel/wxcom/register.go` | 把分身配置传入企业微信实例 |
| `channel/wxcom/wxcom_test.go` | 覆盖私聊分流、群聊拒绝、白名单拒绝、未启用保持原流程 |
| `channel/manager.go` | 增加可注入的数字分身委派接口与最终文本发送接口 |
| `core/delegation/bus.go` | 通用执行器注册与按类型路由，不依赖 WebSocket |
| `core/delegation/manager.go` | 身份解析、任务登记、结果关联和取消映射 |
| `core/ws/server/executor.go` | 把 WebSocket 注册成 `web` 类型执行器，不拥有数字分身总线 |
| `core/delegation/manager_test.go` | 覆盖无执行器、身份不匹配、双开关不一致、成功投递 |
| `main.go` | 创建通用总线，注册 WS 执行器，再向企业微信通道注入总线 |

委派入口行为：

1. 校验来源渠道在 `allowed_channels` 中。
2. 校验企业微信账号分身开关。
3. 校验私聊和白名单。
4. 通过 `user_map` 得到 Web `userID`，未配置时使用原 `userid`。
5. 查找该用户活动执行器。
6. 生成独立 `taskID/reqID`。
7. 构造 `InputMessage`：

```text
ID          = taskID
Session     = ws_<userID>_twin_<viewerID>
Channel     = ws
AccountID   = userID
SenderID    = userID
ChatID      = twin_<viewerID>
AgentName   = 普通默认 agent 或通道指定 agent
Delegation  = 企业微信来源、targetID、mode
```

8. 登记 `reqID -> Origin`。
9. `PublishInput` 到 MessageBus。
10. 企业微信回复“已转给在线数字分身，正在执行”。

注意：

- `Channel` 必须保持 `ws`，否则现有 UI 工具不会允许页面操作。
- 企业微信来源只放在受信任的 `Delegation` 字段中，不能由模型或消息正文控制。
- 阶段 3 的委派任务不经过 `chat.send` 的 `preflow`，由 agent 自行调用 `ui_observe/ui_navigate`。如需复用前置页面路由，在阶段 6 再接入。

前端修改点：

- 无新增协议。
- 可选增加“远程任务执行中”状态展示，收到执行会话的 `user_message_start` 后显示。

验收：

- 双开关关闭时，现有企业微信聊天和流式回复完全不变。
- 启用后，合法私聊消息进入 Web 执行会话。
- 没有在线执行器时企业微信收到明确提示。
- 群聊、白名单外用户、身份映射失败均不会触发页面操作。

### 阶段 4：最终结果回传与停止

目标：企业微信只接收当前任务的最终结果，不串入其他 Web 会话。

后端修改点：

| 文件 | 改动 |
| --- | --- |
| `core/delegation/manager.go` | 订阅事件；按 `reqID` 保存最后一条 `message_completed`；`finished/error` 触发最终回复并清理 |
| `channel/wxcom/wxcom.go` | 实现最终文本发送能力；停止命令优先查找委派任务 |
| `channel/manager.go` | 按来源通道发送最终文本 |
| `core/delegation/manager_test.go` | 覆盖 finished、error、空结果、重复事件只发送一次 |
| `channel/wxcom/wxcom_test.go` | 覆盖停止命令取消目标执行会话而非 WX 会话 |

处理细节：

- `EventFinished` 本身没有正文，不能直接把它的内容发给企业微信。
- `EventError` 后 Manager 可能直接返回，不保证再发 `finished`，所以错误必须单独处理。
- 只处理带有已登记 `reqID` 的事件，禁止把其他 WS 会话结果发到企业微信。
- 发送成功后删除任务映射；重复完成事件不得重复发送。
- 旧任务没有完成事件时随服务停止清理，第一版不做持久化补偿。

前端修改点：

- 可订阅/展示执行状态，但不参与最终回复。
- 页面刷新或执行器关闭后，不尝试自行补发企业微信结果。

验收：

- 一次企业微信请求只收到一条最终结果。
- Agent 失败时企业微信收到错误信息。
- Agent 连续输出多条消息时，只取该任务最后一条非空完整回答。
- WX 用户发送“停止”后，实际取消目标 Web 执行会话。

### 阶段 5：只读模式与前端执行器体验

目标：把第一版限制为查询类操作，并让用户清楚知道分身是否在线。

前端修改点：

| 模块 | 改动 |
| --- | --- |
| 数字分身状态 | 顶部或侧栏展示“分身在线/已接管/执行中” |
| 页面桥动作模型 | 为 action 增加 `effect: "read" | "state" | "write"`；缺省按 `write` 保守处理 |
| UI action 过滤 | `mode=read` 时，快照只发布 `read/state` 动作，`write` 动作标记禁用并说明原因 |
| UI handler | `ui_act` 再次校验动作 effect，阻止模型绕过快照直接调用写命令 |
| 页面桥检查 | 使用 `ui-bridge-generation` 的页面桥审计脚本和 TypeScript/oxlint 检查 |

后端修改点：

- `UIRequestData` 携带 `mode`。
- 委派任务始终传入 `mode=read`。
- 日志记录 `targetID`、`taskID`、`origin`、`mode`、最终状态。

业务边界：

- 允许：打开页面、查询、筛选、翻页、读取详情。
- 允许但视为状态变化：切换标签页、选中行、展开区域。
- 第一版禁止：保存、提交、审核、删除、发布、付款、状态变更。

验收：

- 只读模式下模型看不到可执行写动作。
- 即使模型构造写命令，前端 handler 也必须拒绝。
- 页面桥 `ui_observe`、表格取数、筛选、导航正常。

### 阶段 6：写操作与任务化扩展

该阶段不随第一版直接实施，需单独确认。

需要补充：

- 页面动作 `effect=write` 的完整标注和逐页验证。
- 写前确认：企业微信二次确认、Web 页面确认或业务系统自身确认。
- 幂等键：同一条企业微信消息重试不能重复创建单据。
- 写后校验：提交后重新观察页面，确认状态落定。
- 审计持久化：来源、执行人、页面、动作、参数摘要、结果。
- 任务表：如果要求服务重启后仍可回复，则新增委派任务持久化。
- 结构化提问和审批回传：决定走企业微信还是由 Web 页面处理。
- 写动作超时、断线、取消后的恢复策略。

验收必须包含重复消息、执行器断线、页面超时、提交失败、重复回执和跨用户隔离。

## 7. 前端详细改造清单

前端仓库当前不在本 Go 仓库中，实施时需要同步修改 bodaWay：

1. WS 客户端保存本标签页 `viewerID`，使用 `sessionStorage`。
2. Hello 后解析 `digitalTwin.enabled`、`activeTargetID`、`mode`。
3. 增加“数字分身”开关；开启时发送 `executor.ready`。
4. 重连后自动恢复 ready，关闭或退出时尽量发送 `executor.unready`。
5. 处理 `executor.revoked`，避免多个标签页同时认为自己在线。
6. UI bridge handler 校验 `ui.request.data.targetID`。
7. UI request/response 继续沿用现有 `replyTo` 和 `sessionID` 规则。
8. 数字分身执行期间显示明确状态，避免用户误以为页面卡住。
9. 页面桥 action 增加 `effect`，只读模式过滤并二次拦截写动作。
10. 保持 `bridged.ts` 只放常量与纯函数，页面通过 getter 提供最新状态。
11. 使用页面桥 checklist 验证表格、查询、筛选、动作和 ready。

前端验证命令：

```bash
node <skill目录>/scripts/audit_bridge.mjs <View>
npm run menu:descriptions:check
npx tsc -b
npx oxlint <本次修改文件>
```

## 8. 后端详细改造清单

按建议顺序：

1. `core/config`：双端配置、默认值、身份映射校验。
2. `core/types`：受信任的委派上下文。
3. `core/ws/protocol`：执行器命令、目标 ID、Hello 状态。
4. `core/ws/conn`：活动执行器表、精确投递、断开清理。
5. `core/delegation`：通用执行器总线、任务投递、结果回传与停止映射。
6. `core/ws/server`：ready/unready 命令和 `web` 执行器注册，不拥有通用总线。
7. `core/ui_tools.go`：从委派上下文读取 targetID。
8. `channel/wxcom`：分流、白名单、私聊限制、最终文本发送、停止。
9. `channel`：委派接口和最终文本发送接口。
10. `main.go`：装配通用总线、执行器、企业微信通道与 WS 服务。
11. `core/ws/README.md`：补充协议、运行方式和排障说明。
12. `channel/wxcom/README.md`：补充分身配置与消息流。

## 9. 测试与验证

### 9.1 后端离线测试

```bash
go test ./core/ws/...
go test ./channel/...
go test ./core/types ./core/bus ./core/config
go build $(go list ./... | grep -v '/jsonRpc/schema')
go vet $(go list ./... | grep -v '/jsonRpc/schema')
```

不运行裸 `go test ./...`，不触碰 Docker 或 Codex app-server 的依赖测试。

### 9.2 关键测试场景

- 配置关闭时握手、聊天、UI 桥行为不变。
- 只有 ready 的执行器可接收 `ui.request`。
- 多标签页接管旧执行器。
- 错误标签页不能回执其他目标请求。
- 无在线执行器立即失败。
- 企业微信群聊和未授权用户不能委派。
- 身份映射失败不能操作页面。
- 委派任务使用 WS 渠道和执行会话。
- 最终结果按 reqID 回传且只发送一次。
- 错误和停止路径不会让企业微信一直等待。
- 服务停止时执行器与任务映射被清理。

### 9.3 端到端验收

```text
企业微信测试消息
  -> 企业微信先回复“已转给在线数字分身”
  -> Web 执行器收到 ui.request
  -> 页面完成查询/导航
  -> Agent 返回最终文本
  -> 企业微信收到最终结果
```

至少测试：

1. 一个只读查询。
2. 一次页面导航后继续查询。
3. 执行器中途断开。
4. 同一执行器连续两条消息。
5. 用户在企业微信发送停止。
6. 两个 Web 标签页争用执行器。

## 10. 风险与回滚

主要风险：

- 身份映射错误导致用户 A 的任务操作用户 B 的页面。
- 多标签页未正确接管导致错误页面执行。
- 执行器断线后 Agent 只能拿到工具失败，无法继续任务。
- 只读模式如果只靠提示词，会被模型绕过，因此必须由页面桥二次拦截。
- 委派结果映射只在内存，进程重启会丢失未回复任务。
- 浏览器休眠、token 过期、页面刷新会使执行器不可用。

回滚方式：

- 关闭 `delegation.enabled`，恢复普通聊天能力。
- 单独关闭某个企业微信账号的 `digital_twin.enabled`。
- 前端关闭开关后停止发送 ready，不再成为可执行目标。

## 11. 待确认决策

执行前请确认以下选择：

1. 第一版是否只开放只读查询，写单据放到阶段 6。
2. 数字分身是否使用独立执行会话 `ws_<userID>_twin_<viewerID>`。
3. 是否采用“一个用户一个活动执行器，新标签页 ready 接管旧标签页”。
4. 企业微信身份默认同 ID，并允许通过 `user_map` 覆盖。
5. 第一版是否只支持企业微信私聊。
6. 最终结果是否只取该任务最后一条完整回答。
7. 离线任务是否立即失败，不排队等待执行器上线。
8. 写操作是否需要企业微信二次确认后再进入实现。

确认后按阶段 1 到阶段 5 连续实施；阶段 6 单独评审后执行。
