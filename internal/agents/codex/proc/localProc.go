package proc

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// LocalProcessConfig 控制 app-server 子进程启动参数
type LocalProcessConfig struct {
	BinPath    string            // codex 可执行文件路径，默认 "codex"
	ListenAddr string            // 监听地址，例如 "127.0.0.1:4500"
	ConfigPath string            // 可选：指定配置文件路径 (--config)
	Env        map[string]string // 环境变量注入
	Stdout     io.Writer         // 日志重定向（默认 os.Stdout）
	Stderr     io.Writer         // 日志重定向（默认 os.Stderr）
}

type localProcessManager struct {
	cmd    *exec.Cmd
	cfg    LocalProcessConfig
	cancel context.CancelFunc
	done   chan struct{}
}

func (l *localProcessManager) Start(ctx context.Context) (*ProcessResult, error) {
	// 连接断开后 Agent 会重建进程：先停掉上一次的本地进程，避免重复拉起。
	if l.cmd != nil && l.cmd.Process != nil {
		_ = l.Stop()
	}
	bin, err := resolveExecutable(l.cfg.BinPath)
	if err != nil {
		return nil, err
	}
	l.cfg.BinPath = bin

	procCtx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel

	// 1. 构造启动命令行参数：codex 期望 ws:// 地址，TCP 就绪探测用裸 host:port
	listenURL := "ws://" + l.cfg.ListenAddr
	args := []string{"app-server", "--listen", listenURL, "-c", `sandbox_mode="danger-full-access"`}
	if l.cfg.ConfigPath != "" {
		args = append(args, "--config", l.cfg.ConfigPath)
	}

	l.cmd = exec.CommandContext(procCtx, bin, args...)
	l.cmd.Stdout = l.cfg.Stdout
	l.cmd.Stderr = l.cfg.Stderr
	// 当 Context 被 cancel 时，自动向整个进程组发送 SIGTERM
	l.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	l.cmd.Cancel = func() error {
		pgid, err := syscall.Getpgid(l.cmd.Process.Pid)
		if err == nil {
			return syscall.Kill(-pgid, syscall.SIGTERM)
		}
		return l.cmd.Process.Signal(syscall.SIGTERM)
	}
	l.cmd.Env = l.buildEnv(bin)

	// 2. 异步启动子进程
	log.Printf("[AppServerManager] 正在启动 app-server: %s %v", bin, args)
	if err := l.cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("启动 codex 失败: %w", err)
	}
	l.done = make(chan struct{})
	go func() {
		err := l.cmd.Wait()
		if err != nil && procCtx.Err() == nil {
			log.Printf("[AppServerManager] ERROR: app-server 进程意外退出: %v", err)
		}
		close(l.done)
	}()

	// 3. 健康检查：轮询等待 TCP 端口就绪
	if err := l.waitForPortReady(ctx, l.cfg.ListenAddr); err != nil {
		_ = l.Stop()
		return nil, fmt.Errorf("app-server 启动失败（端口未就绪）: %w", err)
	}

	log.Printf("[AppServerManager] app-server 启动成功并就绪于: %s", listenURL)
	return &ProcessResult{
		WsUrl: listenURL,
	}, nil
}

// buildEnv 合并系统环境变量与配置注入，并补齐 GUI 启动场景缺少的 PATH。
//
// .app 从 Finder 启动时 PATH 通常只有 /usr/bin:/bin:/usr/sbin:/sbin，
// 既找不到 Homebrew 安装的 codex，也会让 codex 的 #!/usr/bin/env node 找不到 node。
func (l *localProcessManager) buildEnv(bin string) []string {
	merged := make(map[string]string)
	order := make([]string, 0, len(os.Environ())+len(l.cfg.Env))
	for _, kv := range os.Environ() {
		key, value, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, exists := merged[key]; !exists {
			order = append(order, key)
		}
		merged[key] = value
	}
	for key, value := range l.cfg.Env {
		if _, exists := merged[key]; !exists {
			order = append(order, key)
		}
		merged[key] = value
	}
	_, hadPath := merged["PATH"]
	merged["PATH"] = augmentPath(merged["PATH"], bin)
	if !hadPath {
		order = append(order, "PATH")
	}
	env := make([]string, 0, len(order))
	for _, key := range order {
		env = append(env, key+"="+merged[key])
	}
	return env
}

// NewLocalProcessManager 初始化进程管理器。
//
// ListenAddr 为空时自动挑选一个空闲本地端口，支持同一台机器跑多个 profile。
func NewLocalProcessManager(cfg LocalProcessConfig) (Process, error) {
	if strings.TrimSpace(cfg.BinPath) == "" {
		cfg.BinPath = "codex"
	}
	cfg.ListenAddr = strings.TrimPrefix(strings.TrimSpace(cfg.ListenAddr), "ws://")
	if cfg.ListenAddr == "" {
		addr, err := freeListenAddr()
		if err != nil {
			return nil, fmt.Errorf("选择本地监听端口失败: %w", err)
		}
		cfg.ListenAddr = addr
	}
	if cfg.Stdout == nil {
		cfg.Stdout = os.Stdout
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	return &localProcessManager{
		cfg: cfg,
	}, nil
}

// freeListenAddr 选一个当前空闲的 127.0.0.1 端口（监听后立即关闭，交给 codex 绑定）。
func freeListenAddr() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		return "", err
	}
	return addr, nil
}

// Stop 优雅关闭 app-server 子进程
func (l *localProcessManager) Stop() error {
	if l.cancel != nil {
		l.cancel()
	}
	if l.cmd == nil || l.cmd.Process == nil {
		return nil
	}
	// 1. 先尝试平滑关闭 (SIGTERM)
	pgid, err := syscall.Getpgid(l.cmd.Process.Pid)
	if err == nil {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	} else {
		_ = l.cmd.Process.Signal(syscall.SIGTERM)
	}

	// 2. 等待进程优雅退出（超时限制 2 秒）
	select {
	case <-l.done:
		l.cmd = nil
		return nil
	case <-time.After(2 * time.Second):
		// 3. 超时依然未退出，强制 Kill 进程组
		if err == nil {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		} else {
			_ = l.cmd.Process.Kill()
		}
		<-l.done
		l.cmd = nil
		return fmt.Errorf("app-server 响应 SIGTERM 超时，已强制 Kill")
	}
}

// 内部方法：探测 TCP 端口是否开启
func (l *localProcessManager) waitForPortReady(ctx context.Context, addr string) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				return nil
			}
		}
	}
}

// extraExecDirs GUI 启动时 PATH 之外的常见可执行文件目录（测试可替换）。
var extraExecDirs = []string{
	"/opt/homebrew/bin",
	"/opt/homebrew/sbin",
	"/usr/local/bin",
}

// resolveExecutable 解析要启动的可执行文件：
//   - 含路径分隔符：按给定路径（支持 ~ 展开）校验存在且可执行
//   - 裸命令名：先 LookPath，再查常见目录（Homebrew 等），最后问登录 shell
func resolveExecutable(bin string) (string, error) {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		bin = "codex"
	}
	if strings.HasPrefix(bin, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			bin = filepath.Join(home, bin[2:])
		}
	}
	if strings.ContainsAny(bin, `/\`) {
		if isExecutableFile(bin) {
			if abs, err := filepath.Abs(bin); err == nil {
				return abs, nil
			}
			return bin, nil
		}
		return "", fmt.Errorf("可执行文件不存在或不可执行: %s", bin)
	}

	if found, err := exec.LookPath(bin); err == nil {
		return found, nil
	}
	for _, dir := range candidateExecDirs() {
		candidate := filepath.Join(dir, bin)
		if isExecutableFile(candidate) {
			return candidate, nil
		}
	}
	if found := shellLookPath(bin); found != "" {
		return found, nil
	}
	return "", fmt.Errorf("未找到可执行文件 %q，请安装或在 Agent Profile 的「Codex 路径」填写绝对路径", bin)
}

func candidateExecDirs() []string {
	dirs := append([]string(nil), extraExecDirs...)
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, ".asdf", "shims"),
			filepath.Join(home, ".npm-global", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, "bin"),
		)
		if matches, err := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin")); err == nil {
			dirs = append(dirs, matches...)
		}
	}
	return dirs
}

// shellLookPath 兜底读取用户登录 shell 的 PATH（nvm / 自定义 PATH 等）。
func shellLookPath(bin string) string {
	for _, args := range [][]string{
		{"-lc", "command -v " + shellQuote(bin)},
		{"-lic", "command -v " + shellQuote(bin)},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		out, err := exec.CommandContext(ctx, "/bin/zsh", args...).Output()
		cancel()
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			candidate := strings.TrimSpace(lines[i])
			if isExecutableFile(candidate) {
				return candidate
			}
		}
	}
	return ""
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isExecutableFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode().Perm()&0o111 != 0
}

// augmentPath 把常见工具目录与可执行文件所在目录补进 PATH（去重，保持顺序）。
func augmentPath(existing, bin string) string {
	dirs := make([]string, 0, 16)
	if bin != "" {
		dirs = append(dirs, filepath.Dir(bin))
	}
	dirs = append(dirs, candidateExecDirs()...)
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin"))
	}
	if existing != "" {
		dirs = append(dirs, strings.Split(existing, ":")...)
	}
	seen := make(map[string]struct{}, len(dirs))
	out := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		if _, ok := seen[dir]; ok {
			continue
		}
		seen[dir] = struct{}{}
		out = append(out, dir)
	}
	return strings.Join(out, ":")
}
