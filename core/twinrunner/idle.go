package twinrunner

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

const (
	defaultIdleScanPeriod   = 30 * time.Second
	defaultIdleCloseTimeout = 15 * time.Second
)

// IdleManagerOptions 是 runner 页面空闲回收管理器的配置。
type IdleManagerOptions struct {
	Client        *Client
	IdleClose     time.Duration
	ScanPeriod    time.Duration // 默认 30s
	HasActiveTask func(userID string) bool
	Logger        *slog.Logger
}

// IdleManager 跟踪 runner 打开的用户页面，空闲到期后关闭并在执行器被接管时清理。
type IdleManager struct {
	opts   IdleManagerOptions
	logger *slog.Logger
	now    func() time.Time

	mu      sync.Mutex
	tracked map[string]time.Time
}

// NewIdleManager 创建 runner 页面空闲回收管理器。
func NewIdleManager(opts IdleManagerOptions) *IdleManager {
	if opts.ScanPeriod <= 0 {
		opts.ScanPeriod = defaultIdleScanPeriod
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &IdleManager{
		opts:    opts,
		logger:  opts.Logger,
		now:     time.Now,
		tracked: make(map[string]time.Time),
	}
}

// Run 按 ScanPeriod 定期回收空闲页面，ctx 结束时退出。
func (m *IdleManager) Run(ctx context.Context) {
	ticker := time.NewTicker(m.opts.ScanPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.scan(m.now())
		}
	}
}

// Track 标记 runner 页面已打开并开始空闲计时。
func (m *IdleManager) Track(userID string) {
	m.mu.Lock()
	m.tracked[userID] = m.now()
	m.mu.Unlock()
}

// TaskStarted 刷新已跟踪用户的最近活跃时间。
func (m *IdleManager) TaskStarted(userID string) {
	m.touch(userID)
}

// TaskEnded 刷新已跟踪用户的最近活跃时间。
func (m *IdleManager) TaskEnded(userID string) {
	m.touch(userID)
}

func (m *IdleManager) touch(userID string) {
	m.mu.Lock()
	if _, ok := m.tracked[userID]; ok {
		m.tracked[userID] = m.now()
	}
	m.mu.Unlock()
}

// ExecutorRevoked 在被接管的是 twin 执行器时关闭 runner 页面。
func (m *IdleManager) ExecutorRevoked(userID, targetID string) {
	if targetID != ViewerID(userID) {
		return
	}
	m.mu.Lock()
	_, tracked := m.tracked[userID]
	if tracked {
		delete(m.tracked, userID)
	}
	m.mu.Unlock()
	if !tracked {
		return
	}
	go func() {
		if err := m.closePage(userID, "revoked"); err != nil {
			m.logger.Warn("close revoked twin runner page failed", "userID", userID, "error", err)
		}
	}()
}

func (m *IdleManager) scan(now time.Time) {
	type candidate struct {
		userID   string
		lastSeen time.Time
	}
	m.mu.Lock()
	candidates := make([]candidate, 0, len(m.tracked))
	for userID, lastSeen := range m.tracked {
		candidates = append(candidates, candidate{userID: userID, lastSeen: lastSeen})
	}
	m.mu.Unlock()

	for _, item := range candidates {
		if m.opts.HasActiveTask != nil && m.opts.HasActiveTask(item.userID) {
			continue
		}
		if now.Sub(item.lastSeen) < m.opts.IdleClose {
			continue
		}
		if err := m.closePage(item.userID, "idle"); err != nil {
			m.logger.Warn("close idle twin runner page failed", "userID", item.userID, "error", err)
			continue
		}
		m.mu.Lock()
		delete(m.tracked, item.userID)
		m.mu.Unlock()
	}
}

func (m *IdleManager) closePage(userID, reason string) error {
	timeout := defaultIdleCloseTimeout
	if m.opts.Client != nil && m.opts.Client.http != nil && m.opts.Client.http.Timeout > 0 {
		timeout = m.opts.Client.http.Timeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return m.opts.Client.Close(ctx, userID, reason)
}
