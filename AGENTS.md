# Repository Guidelines

Go 1.27 service running Codex-backed agents over WebSocket, WeCom, and an MCP server. Module: `github.com/kinwyb/buibuiCodex`.

## Project Structure & Module Organization

- Root `main.go` is the composition root; `core/wiring` holds the wiring it calls: config conversion (`agent.go`, `channel.go`), Web delegation executor registration (`delegation.go`), runtime hot apply (`hot_apply.go`), startup loading and admin API server (`startup.go`).
- `internal/` holds the runtime domain: `agents/` (manager; `codex/` app-server client; `ext/` orchestration; `tools/`), `channel/` (`base`, `config`, `wxcom`), `common/messages`, `cron/`, `db/`, `decision/`, `delegation/`, `files/`.
- `core/` holds service infrastructure: `config/` (runtime config, validation, hot reload), `adminapi/` (config admin REST API), `ws/` (frontend WebSocket channel: `protocol`, `conn`, `command`, `bridge`, `server`, `preflow`, `replay`, `filestore`), `twinrunner/` (client for `cmd/twin-runner`), `wiring/` (root composition wiring: 配置转换、执行器注册、热更新、启动加载与 admin API).
- `mcp/` is the MCP server plus business tools (`serv/*`); `skills/` holds agent skills; `docs/` holds specs and design notes.
- `cmd/` contains `configctl`, `genmcp`, `twin-runner` and `app` (MyGo config admin desktop app); the latter two have their own `go.mod`.
- Deeper docs: `core/ws/README.md`, `internal/decision/README.md`, `internal/channel/wxcom/README.md`, `docs/design/twin-runner.md`.

## Build, Test, and Development Commands

```bash
go build ./...                    # compile root module
go vet ./...                      # vet
go test ./internal/... ./core/... # offline tests (scope to changed packages)
go run .                          # start service
./build.sh linux amd64            # cross-compile, CGO_ENABLED=0
cd cmd/app && go test ./...       # config admin app + E2E
```

`main.go` has a literal config path in `main()`; point it at your local `buibui.json`.

## Coding Style & Naming Conventions

- `gofmt` (tabs); keep `gofmt -l` empty for files you touch. No in-repo lint config.
- New files use snake_case (`delta_coalescer.go`); legacy camelCase exists (`eventHandler.go`).
- Constructors are `New`/`NewXxx` taking an options struct (`ws.Options`) or functional options (`decision.WithAPIKey`, `agents.WithLogger`). Wrap errors with `%w`; log through `slog`.
- Doc comments and tool descriptions are Chinese; match the file you edit.

## Testing Guidelines

- Stdlib `testing` + `httptest` only; testify is not a dependency. Name tests `TestXxx<Behavior>` and share fakes in `helper_test.go` (`stubRPC`, `fakeAgent`).
- Keep tests offline: `db.NewSQLiteStorage` under `t.TempDir()`, fakes instead of live Codex/Docker/browser, no absolute paths. `cmd/twin-runner` browser tests skip without Chrome.
- Run tests per module and per changed package, not bare `go test ./...`.

## Commit & Pull Request Guidelines

- Single Chinese subject prefixed by the affected package: `ws 支持多用户鉴权与会话隔离`, `internal 切换总线并接入 internal/delegation`, `config 修复热更新指纹误判`. Fixes start with `修复…`; avoid `feat:`/`fix:`.
- PRs state the behavior change, list built/tested packages, link issues, and add screenshots for `core/ws` protocol changes.

## Security & Configuration Tips

`buibui.json` (and `buibui.json.bak-*`) is gitignored and holds API keys, DB credentials, and bot secrets — never commit it or paste contents into PRs or logs. Omit `database` to fall back to SQLite at `<workspace>/buibui.db`; WS uploads go to `./tmp/ws/`. `tmp/` and `.workbuddy/` are local scratch space.

## Agent-Specific Instructions

1、防过度防御：几乎不会发生边界/并发问题，讲清概率并经用户确认后再加，严禁为 “理论上更稳”私自膨胀代码。
2、入口单次校验：外部数据只在边界校验一次，内部靠类型系统流转，禁止层层重复判断。
3、拒绝提前抽象：单次使用逻辑就近内联，不随意提前拆分无意义 helper。
4、控制复杂度：非必要不用try/catch，能单函数清晰搞定的别硬拆。
