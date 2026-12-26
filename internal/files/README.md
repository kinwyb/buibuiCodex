# internal/files — 工作区路径映射与文件能力

服务端 agent 跑在容器（或本机工作区）里，模型看到的路径（`/workspace`、`/tmp`）与宿主机路径不同。
本包提供：容器 ↔ 宿主机路径映射、以容器视角安全访问工作区文件的 `AgentFS`、临时文件写入与回收。

```text
internal/files/
├── pathmap.go   PathMapper：ToContainer / MoveFileToContainer / ToHost / IsNoop / Mappings
├── agentfs.go   AgentFS：按容器路径 List/Stat/Open/Save/Mkdir/Remove（防目录逃逸/软链逃逸）
├── files.go     TempFile：把媒体/附件写到临时目录
├── cleanup.go   RunCleanup / Clean：按 mtime + TTL 清理临时文件
└── doc.go       包说明
```

---

## 1. PathMapper（`pathmap.go`）

- 由 `internal.Manager.InitFromConfig` 为每个 agent 创建：
  `{Host: <workspace>/<agent>/workspace, Container: "/workspace"}`、`{Host: <workspace>/<agent>/tmp, Container: "/tmp"}`。
- 同时设置给 `agents.Manager.SetPathMapper`（媒体路径转换）与界面工具（`*.page` 落盘到 `/tmp`）。
- 关键方法：
  - `ToContainer(hostPath)`：入站媒体/浏览器上传文件 → 容器路径；
  - `ToHost(containerPath)`：模型给出的容器路径 → 宿主机路径（`send_file` 用）；
  - `MoveFileToContainer(hostPath, containerPath)`：把文件搬进容器挂载目录并返回容器路径；
  - `IsNoop()`：没有映射时返回 true（不做任何转换）；
  - `Mappings()`：给 `AgentFS` 构造根目录视图。
- 使用点：`agents.Manager.mapInputMedia`（宿主→容器）、`mapEventMedia`（容器→宿主）、`tools.SendFileTool`、
  `internal.Manager.AgentTmpDir`（`/tmp` 的宿主目录，供界面工具写大文件）。

---

## 2. AgentFS（`agentfs.go`）

以**容器路径**为视角访问 agent 工作区（Web 前端浏览/上传/删除文件用）：

- `NewAgentFS(mappings)` 以 `/workspace`、`/tmp` 为根；`Roots()` 返回根列表。
- `List/Stat/Open/Save/Mkdir/Remove(containerPath)`：
  - `resolve` 把容器路径映射到宿主路径并校验必须落在根内（`within`），解析软链接后再校验
    （`evalExisting` / `realRoot`），防止 `..` 或软链逃逸出工作区；
  - `Save` 限制最大字节数（`copyLimited`）；`Open` 返回 `io.ReadSeekCloser`（支持 Range/下载）。
- 上层使用：`internal.Manager.AgentFS(agentID)` → ws 的 agent 文件浏览/上传/删除；`internal.Manager` 实现
  `AgentFileView/AgentFileWriter` 所需入口。

---

## 3. TempFile 与清理

- `TempFile.Write(dirPath, filename, data)`：写入 `<root>/<yyyyMMdd>/<dirPath>/<filename>`，返回
  `(hostPath, ext)`；wxcom SDK 下载媒体时使用。
- `RunCleanup(ctx, dirs...)`：**阻塞**运行回收循环（调用方起 goroutine）：启动先清一次，之后每
  `DefaultInterval=1h` 调用 `Clean(dir, DefaultTTL=7d, now)`；按 mtime 删除超过 TTL 的文件，清空后的子目录一并删，根目录保留；ctx 取消退出。
- 清理目录来自 `internal.Manager.agentTmpDirs()`（每个 agent 的容器 `/tmp` 对应宿主目录）。

---

## 4. 关键分支点

| 位置 | 分支 | 行为 |
| --- | --- | --- |
| `PathMapper.IsNoop` | 未配置映射 | 所有转换原样返回/不搬文件 |
| `AgentFS.resolve` | 路径越出根目录 / 软链逃逸 | 返回错误（拒绝访问） |
| `AgentFS.Save` | 超过大小上限 | 截断并报错（由调用方决定提示） |
| `RunCleanup` | 目录不存在 | 记录并跳过，不影响其它目录 |
| `Clean` | 文件 mtime 未过期 | 保留 |

测试：`pathmap_test.go`、`agentfs_test.go`、`cleanup_test.go`。
