# 配置数据库模式上线迁移手册

Author(s): Codex, project maintainers  
Last updated: 2026-11-30  
Audience: 负责部署、迁移、回滚和值守的工程人员  
Related: [配置管理方案](./config-management.md)

## 1. 这份文档解决什么问题

这份手册用于把现有完整 `buibui.json` 配置迁移到数据库，并切换到：

```text
buibui.json       只保留 bootstrap
SQLite / MySQL    保存加密后的完整 runtime revision
admin API         127.0.0.1:9091
MyGo app          通过 REST 发布、激活和回滚配置
```

迁移完成后的运行原则：

1. 服务端读取 bootstrap，连接数据库。
2. 服务端使用 `BUIBUI_CONFIG_KEY` 解密 active revision。
3. 管理端保存只生成候选 revision，不自动激活。
4. 激活切换 active revision；数字分身开关、会话绑定和用户映射立即下发。
5. 其他业务对象只在业务服务重启后加载，running revision 完整追上 active revision。

## 2. 组件与迁移边界

```text
configctl
  ├─ import   旧完整配置 -> 新 revision
  ├─ activate revision -> config_active
  └─ derive-auth-key -> 管理端认证子密钥

服务端
  ├─ bootstrap: buibui.json
  ├─ 数据表: config_revision / config_active / config_audit
  └─ 管理 API: /admin/v1/*

MyGo app
  ├─ admin-client.json: base_url + admin_auth_key
  └─ 只调用 REST，不连接数据库
```

关键约束：

- `workspace` 必须保持稳定，SQLite 文件、Agent 工作区和技能目录都由它派生。
- `BUIBUI_CONFIG_KEY` 是配置 payload 的根密钥。丢失后，已有 revision 无法解密。
- 管理端认证密钥由根密钥派生。客户端只获得派生密钥，不获得根密钥。
- 当前没有自动重加密工具。根密钥不能像普通密码一样直接替换。

## 3. 上线前准备

### 3.1 必须准备

- 已停止或冻结会修改旧 `buibui.json` 的进程和人工操作。
- 有旧 `buibui.json` 的完整备份。
- 有 SQLite 或 MySQL 数据库备份。
- 已决定 SQLite 还是 MySQL。
- 已准备受控的 `BUIBUI_CONFIG_KEY` 保存位置。
- 管理端口只对本机或受保护的内网开放。
- 已确认部署机的 `main.go` 配置路径不是开发机绝对路径。

当前 `main()` 里有一个编译期写死的配置路径。正式部署前必须改成部署机路径，或先改成环境变量读取；否则服务可能读取到错误的 `buibui.json`。

### 3.2 备份命令

SQLite 示例：

```bash
cp -p buibui.json "buibui.json.bak-$(date +%Y%m%d-%H%M%S)"
chmod 600 buibui.json.bak-*

sqlite3 /srv/buibui/workspace/buibui.db \
  ".backup '/srv/buibui/backup/buibui-$(date +%Y%m%d-%H%M%S).db'"
```

MySQL 示例：

```bash
mysqldump -u buibui -p \
  --single-transaction \
  buibui > "/srv/buibui/backup/buibui-$(date +%Y%m%d-%H%M%S).sql"
```

备份文件应放在受控目录，权限至少 `0600`，不要提交到 Git。

## 4. 生成和保存根密钥

### 4.1 首次迁移生成根密钥

如果没有现成的 `BUIBUI_CONFIG_KEY`：

```bash
install -d -m 700 "$HOME/.config/buibui"
umask 077
openssl rand -base64 32 > "$HOME/.config/buibui/config.key"
chmod 600 "$HOME/.config/buibui/config.key"
```

确认解码后正好是 32 字节：

```bash
base64 -D < "$HOME/.config/buibui/config.key" | wc -c
```

预期输出：

```text
32
```

启动服务时读取：

```bash
export BUIBUI_CONFIG_KEY="$(cat "$HOME/.config/buibui/config.key")"
```

生产环境建议由 secret manager、容器环境变量或受控 env 文件注入，不要把密钥写进镜像和 Git。

### 4.2 GoLand / IDE 环境变量陷阱

GoLand 的 Environment variables 输入框不会执行 shell 命令。下面这种写法是错误的：

```text
BUIBUI_CONFIG_KEY="$(cat ~/.config/buibui/config.key)"
```

它会把引号和 `$` 原样传给程序，典型报错是：

```text
config encryption key is invalid: illegal base64 data at input byte 0
```

正确方式二选一：

1. 在终端执行 `export BUIBUI_CONFIG_KEY="$(cat ...)"` 后启动。
2. 在 IDE 环境变量里填入密钥文件中的 44 字符 base64 值本身，不要带引号，不要带 `cat`。

### 4.3 迁移期保管要求

- 根密钥至少保留两份离线备份。
- 备份和值班交接不能只依赖一个开发机目录。
- 如果根密钥丢失，只能从旧完整配置文件重新初始化一个新的配置库。

## 5. 生成 bootstrap 配置

### 5.1 SQLite 模式

省略 `database` 字段时，服务端使用：

```text
<workspace>/buibui.db
```

示例：

```json
{
  "workspace": "/srv/buibui/workspace",
  "log": {
    "level": "info",
    "file": "",
    "max_size": 100,
    "max_backups": 7,
    "compress": true
  },
  "admin_api": {
    "enabled": true,
    "host": "127.0.0.1",
    "port": 9091
  },
  "runtime_config_source": "db"
}
```

### 5.2 MySQL 模式

```json
{
  "database": {
    "username": "buibui",
    "password": "******",
    "server": "127.0.0.1:3306",
    "database": "buibui"
  },
  "workspace": "/srv/buibui/workspace",
  "log": {
    "level": "info",
    "max_size": 100,
    "max_backups": 7,
    "compress": true
  },
  "admin_api": {
    "enabled": true,
    "host": "127.0.0.1",
    "port": 9091
  },
  "runtime_config_source": "db"
}
```

`workspace` 仍然决定 Agent 工作区、技能目录和文件路径，不只是 SQLite 路径。

## 6. 导入并激活旧配置

导入必须使用旧完整配置作为 runtime 来源，用新 bootstrap 作为数据库连接来源。

```bash
export BUIBUI_CONFIG_KEY="$(cat "$HOME/.config/buibui/config.key")"

# 先验证旧完整配置
go run ./cmd/configctl validate \
  --file /srv/buibui/backup/buibui.json.bak-20261130-120000

# 导入：--file 是旧完整配置，--config 是新 bootstrap
go run ./cmd/configctl import \
  --file /srv/buibui/backup/buibui.json.bak-20261130-120000 \
  --config /srv/buibui/buibui.json \
  --note "生产迁移：导入旧 buibui.json"
```

命令输出类似：

```text
revision=1
```

立即激活：

```bash
go run ./cmd/configctl activate \
  --revision 1 \
  --config /srv/buibui/buibui.json \
  --note "生产迁移：初始激活"
```

验证 active revision 能被解密和导出：

```bash
go run ./cmd/configctl export \
  --config /srv/buibui/buibui.json > /tmp/runtime-export.json
```

导出内容会脱敏 Secret，只用于检查结构，不要把导出文件当成密钥备份。

注意：纯 bootstrap 文件不适用 `configctl validate`。该命令会同时校验 runtime；迁移完成后应通过服务启动、管理端或 `configctl export` 验证。

### 6.1 核对字段级配置表

激活会同时把目标 revision 写入模块字段表。SQLite 可以直接查看和比较：

```bash
sqlite3 /srv/buibui/workspace/buibui.db \
  "select name, provider, model, docker_image, enable_memory from config_agents order by position;"

sqlite3 /srv/buibui/workspace/buibui.db \
  "select name, provider_type, api_base_url, default_model,
          substr(api_key_ciphertext, 1, 3) as secret_prefix
     from config_providers order by name;"

sqlite3 /srv/buibui/workspace/buibui.db \
  "select name, enabled, command, url,
          substr(auth_ciphertext, 1, 3) as auth_prefix
     from config_mcps order by position;"
```

非敏感字段应直接可读。以 `v1:` 开头的字段是 Secret 密文，不要尝试从密文前缀判断业务值。

工作版本和运行版本：

```bash
sqlite3 /srv/buibui/workspace/buibui.db \
  "select 'work', revision_id from config_work
   union all
   select 'active', revision_id from config_active;"
```

`config_work` 是当前工作配置，`config_active` 是已激活发布件。保存候选后 work 前进、active 不变；激活或回滚后两者重新对齐。

从只有 `config_revision`、没有模块字段表的旧版本升级时，首次读取任一配置模块会自动从 active revision 回填全部字段表。重新执行一次目标 revision 的激活也可以完成同样的同步。

## 7. 切换运行模式并启动业务服务

确认新 `buibui.json` 中：

```json
"runtime_config_source": "db"
```

然后带密钥启动：

```bash
export BUIBUI_CONFIG_KEY="$(cat "$HOME/.config/buibui/config.key")"
go run .
```

启动日志应包含数据库来源和 running revision，例如：

```text
runtime config loaded source=db running_revision=1
admin API started address=127.0.0.1:9091
```

如果只看到 active revision 而没有正确的 running revision，先检查服务启动流程是否真的读取了 active 配置。

## 8. 配置管理端

### 8.1 生成认证子密钥

```bash
export BUIBUI_CONFIG_KEY="$(cat "$HOME/.config/buibui/config.key")"
go run ./cmd/configctl derive-auth-key
```

将输出写入管理端用户目录，不要写进仓库：

```json
{
  "base_url": "http://127.0.0.1:9091",
  "admin_auth_key": "<derive-auth-key 输出>"
}
```

默认 macOS 路径：

```text
~/Library/Application Support/Buibui Config Admin/admin-client.json
```

权限：

```bash
chmod 600 "$HOME/Library/Application Support/Buibui Config Admin/admin-client.json"
```

也可以启动 app 后点击左下角“连接设置”填写地址和密钥。已有密钥重新编辑时留空即可保留原密钥。

### 8.2 管理端验收

1. 打开 app，能看到概览。
2. active revision 和 running revision 都能显示。
3. Agent、Provider、MCP、Channel、运行参数、发布历史都能读取。
4. 修改一个非敏感字段，保存候选，再激活。
5. 界面显示“待重启”。
6. 重启业务服务，running revision 追上 active revision。
7. 再次打开 app，版本状态显示“已同步”。

## 9. 配置变更上线流程

```text
管理端读取 active revision
  -> 编辑模块
  -> 保存候选 revision（不生效）
  -> 激活候选（active 更新）
  -> 界面显示待重启
  -> 重启业务服务
  -> running revision 更新
  -> 观察日志和业务指标
```

紧急回滚优先使用“发布历史”切回旧 active revision。数字分身开关、会话绑定和用户映射按热更新规则处理，其余配置仍需重启业务服务；不要把回滚理解成完整热更新。

## 10. 失败回滚

### 10.1 立即回到文件模式

这是迁移失败时最快、最可控的回滚方式。数据库表可以保留，不需要删除。

1. 停止业务服务。
2. 用迁移前备份恢复完整 `buibui.json`。
3. 确保覆盖后的文件包含完整 runtime 配置。
4. 将 `runtime_config_source` 改为 `file`，或恢复整个旧文件。
5. 按旧方式重启服务。

示例：

```bash
cp -p /srv/buibui/backup/buibui.json.bak-20261130-120000 /srv/buibui/buibui.json
```

### 10.2 回滚某个 revision

如果服务仍以 db 模式运行，但新配置有问题：

1. 打开 app 的“发布历史”。
2. 选择旧 revision。
3. 点击“激活所选版本”。
4. 确认 active 切回旧版本。
5. 重启业务服务，确认 running revision 追上。

### 10.3 根密钥不能直接轮换

当前版本没有“用旧 key 解密、再用新 key 重加密所有 revision”的自动工具。直接替换 `BUIBUI_CONFIG_KEY` 会导致历史 revision 无法解密。

根密钥疑似泄露时，按安全事件处理：

1. 立即限制数据库和管理端口访问。
2. 用旧完整配置在隔离环境初始化新配置库。
3. 使用新根密钥重新导入、激活并验证。
4. 保留旧库做取证和只读备份。

当前没有多 `keyId`，管理端认证密钥与根密钥一一对应，不能单独轮换。需要轮换时，应按根密钥轮换流程重新初始化配置库并重新分发客户端配置。

## 11. 常见错误

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| `config encryption key is missing` | 当前进程没有 `BUIBUI_CONFIG_KEY` | 在启动进程的环境中 export 或注入 key |
| `illegal base64 data at input byte 0` | 环境变量放的是路径、引号或 `$(cat ...)` 原文 | 放 44 字符 base64 密钥本身，去掉引号 |
| `decoded length is N, expected 32` | 密钥不是 32 字节 | 重新生成或从正确备份读取 |
| 启动时报 `config_active` 不存在 | 还没有激活 revision | 先执行 `configctl activate` |
| `config revision not found` | bootstrap 指向了错误的数据库 | 检查 `database`、`workspace` 和实际库文件 |
| `admin_auth_failed` | app 的派生密钥与服务端不一致 | 重新执行 `derive-auth-key`，更新 admin-client |
| `admin_auth_replayed` | 同一认证信封被重复使用 | 检查客户端重试是否复用了请求头 |
| 保存成功但业务没变化 | 只生成了候选，或还没重启 | 激活 revision，再重启业务服务 |
| 重启后仍显示旧配置 | 服务读取了别的 bootstrap 或别的数据库 | 检查启动工作目录、配置绝对路径和 DB 路径 |

## 12. 上线检查清单

- [ ] 旧完整配置已备份，权限 `0600`。
- [ ] SQLite / MySQL 已备份。
- [ ] 根密钥已生成并离线备份。
- [ ] 根密钥不是路径、不是带引号的命令替换结果。
- [ ] 新 bootstrap 的 `workspace` 正确且持久化。
- [ ] `admin_api.enabled=true`，监听地址符合安全要求。
- [ ] `runtime_config_source=db`。
- [ ] 旧配置已导入为 revision。
- [ ] revision 已激活。
- [ ] `configctl export` 能解密并返回脱敏配置。
- [ ] 业务服务启动日志显示 db 来源。
- [ ] app 能读取 active / running 状态。
- [ ] 已完成一次“保存候选 -> 激活 -> 重启 -> 同步”演练。
- [ ] 已验证 file 模式回滚路径。
- [ ] 管理和数据库端口只对受控网络开放。

