# cmd/local-agent

用户电脑上的本机 Agent 桌面应用（Go + MyGo）。

## 功能（当前）

1. 启动进入登录窗口：服务端地址、账号、密码 → `POST /ws/login` 换取 token（开发期服务端用 `mcp/edp` 按用户名签发）。
2. 登录成功后进入主页面：
   - 管理本机 Agent Profile（当前仅 codex）：模型、codex 路径、工作目录、额外技能目录、说明等，保存到 `<用户配置目录>/buibui-local-agent/settings.json`。
   - 额外技能目录下每个子目录是一个技能（内含 `SKILL.md`），与内置技能目录一起通过 `skills/extraRoots/set` 注入本机 codex。
   - 点击「连接服务端」：按 profile 启动本机 codex app-server，连接 `/ws/agent`，上报 `hello` 并接收 `turn.start`。
   - 普通对话由本机 codex 执行：事件回传 `turn.event`、结束回传 `turn.completed`；支持 steer / cancel / approval / user_input。
   - 入站附件通过 `/ws/agent/files` 下载到本机会话暂存目录后交给 codex，同一会话后续 turn 复用；暂存复用 `internal/files.RunCleanup` 定期清理；反向 `tool.call` 复用服务端 `ui_*` 工具；本地 `send_file` 上传文件后回传附件卡片。
3. 数字分身 runner（连接级开关）：主页面可配置数字分身 Profile、前端地址（bodaWay 页面）、浏览器路径与是否显示窗口。
   - 收到服务端 `executor.open` 时，用独立浏览器上下文（rod `Incognito()`）打开前端，注入登录 token、`buibui.agent.executor-enabled` 与 `buibui.agent.viewer-id`（`twin-<userID>`），页面经 `/ws` 以 `executor.ready` 注册为数字分身执行器；
   - 收到 `executor.close` 关闭页面与浏览器；`executor.sessions` 返回当前页面摘要；
   - 本机无 Web 执行器时，服务端委派给本机 twin profile（默认保存的登录 token 与 `/ws` 地址），界面操作走反向 `tool.call`；
   - `digital-twin-response` 技能随 app 打包，写到 `<数据目录>/skills` 并通过 codex `skills/extraRoots/set` 注入，固定只回复业务结果。

## 目录

```
main.go                  应用入口（MyGo 窗口）
app.go                   登录 / profile 配置 / 连接状态
internal/api             登录、文件上传下载、/ws/agent 地址推导
internal/credentials     登录凭证本地存储（0600 文件，后续可换系统钥匙串）
internal/settings        Agent Profile 配置存储
internal/agentconn       /ws/agent 反向连接客户端（hello / turn / tool / 重连）
internal/driver          Driver 接口 + Codex 驱动（包装 internal/agents/codex.LocalAgent）
internal/runtime         连接/执行编排：turn、媒体拉取、工具调用、数字分身帧、状态回调
internal/runner          数字分身页面执行器（rod 拉起浏览器、注入 token/viewerID、开关页面）
internal/skill           随 app 分发的内置技能（digital-twin-response）
internal/views           登录页与主页面视图
resources                应用图标（icon.svg 源文件与 icon.png）
```

## 构建 / 测试

```bash
go test ./...
go build ./...
./build.sh            # 构建 macOS（darwin/arm64）
./build.sh windows    # 构建 Windows（windows/amd64）
```

## 依赖说明

- 执行后端复用主模块 `internal/agents/codex`：`LocalAgent` 组合 `Agent` 复用客户端、thread/turn、事件解析、动态工具与审批逻辑，只替换进程启动（`proc.NewLocalProcessManager` 本机 app-server）与工作目录，不改动服务端 `agent.go`。
- `/ws/agent` 帧结构复用 `internal/agents/remote/protocol`。
