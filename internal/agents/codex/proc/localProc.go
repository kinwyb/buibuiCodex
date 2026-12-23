package proc

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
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
}

func (l *localProcessManager) Start(ctx context.Context) (*ProcessResult, error) {
	// 连接断开后 Agent 会重建进程：先停掉上一次的本地进程，避免重复拉起。
	if l.cmd != nil && l.cmd.Process != nil {
		_ = l.Stop()
	}
	procCtx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel

	// 1. 构造启动命令行参数：codex 期望 ws:// 地址，TCP 就绪探测用裸 host:port
	listenURL := "ws://" + l.cfg.ListenAddr
	args := []string{"app-server", "--listen", listenURL, "-c", `sandbox_mode="danger-full-access"`}
	if l.cfg.ConfigPath != "" {
		args = append(args, "--config", l.cfg.ConfigPath)
	}

	l.cmd = exec.CommandContext(procCtx, l.cfg.BinPath, args...)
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

	// 2. 注入环境变量
	if len(l.cfg.Env) > 0 {
		env := os.Environ()
		for k, v := range l.cfg.Env {
			env = append(env, fmt.Sprintf("%s=%s", k, v))
		}
		l.cmd.Env = env
	}

	// 3. 异步启动子进程
	log.Printf("[AppServerManager] 正在启动 app-server: %s %v", l.cfg.BinPath, args)
	if err := l.cmd.Start(); err != nil {
		return nil, fmt.Errorf("start app-server process failed: %w", err)
	}

	// 监控进程异常退出
	go func() {
		err := l.cmd.Wait()
		if err != nil && procCtx.Err() == nil {
			log.Printf("[AppServerManager] ERROR: app-server 进程意外退出: %v", err)
		}
	}()

	// 4. 健康检查：轮询等待 TCP 端口就绪
	if err := l.waitForPortReady(ctx, l.cfg.ListenAddr); err != nil {
		_ = l.Stop()
		return nil, fmt.Errorf("app-server start failed (port not ready): %w", err)
	}

	log.Printf("[AppServerManager] app-server 启动成功并就绪于: %s", listenURL)
	return &ProcessResult{
		WsUrl: listenURL,
	}, nil
}

// NewLocalProcessManager 初始化进程管理器。
//
// ListenAddr 为空时自动挑选一个空闲本地端口，支持同一台机器跑多个 profile。
func NewLocalProcessManager(cfg LocalProcessConfig) (Process, error) {
	if cfg.BinPath == "" {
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
		l.cancel() // 触发 Context 终止进程
	}
	if l.cmd != nil && l.cmd.Process != nil {
		// 1. 先尝试平滑关闭 (SIGTERM)
		pgid, err := syscall.Getpgid(l.cmd.Process.Pid)
		if err == nil {
			_ = syscall.Kill(-pgid, syscall.SIGTERM)
		} else {
			_ = l.cmd.Process.Signal(syscall.SIGTERM)
		}

		// 2. 等待进程优雅退出（超时限制 2 秒）
		done := make(chan error, 1)
		go func() {
			done <- l.cmd.Wait()
		}()

		select {
		case <-done:
			// 优雅退出成功，Socket 干净释放
			return nil
		case <-time.After(2 * time.Second):
			// 3. 超时依然未退出，强制 Kill 进程组
			if err == nil {
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
			} else {
				_ = l.cmd.Process.Kill()
			}
			return fmt.Errorf("app-server 响应 SIGTERM 超时，已强制 Kill")
		}
	}
	return nil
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
