package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	closeTimeout           = 5 * time.Second
	defaultJanitorInterval = 30 * time.Second
)

var (
	ErrInvalidUserID     = errors.New("invalid_user_id")
	ErrInvalidRequest    = errors.New("invalid_request")
	ErrCapacityExhausted = errors.New("capacity_exhausted")
	ErrOpenFailed        = errors.New("open_failed")

	validUserIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	validCloseReasons  = map[string]struct{}{
		"idle":            {},
		"ready_timeout":   {},
		"revoked":         {},
		"superseded":      {},
		"backend_restart": {},
		"shutdown":        {},
		"lifetime":        {},
	}
)

// OpenRequest 是打开用户页面时下发的控制请求。
type OpenRequest struct {
	UserID string `json:"userID"`
	Token  string `json:"token"`
	Mode   string `json:"mode"`
}

// CloseRequest 是关闭单个用户页面的控制请求。
type CloseRequest struct {
	UserID string `json:"userID"`
	Reason string `json:"reason"`
}

// ActiveRequest 是通知 runner 用户任务开始/结束的请求。
type ActiveRequest struct {
	UserID string `json:"userID"`
	Active bool   `json:"active"`
}

// CloseAllRequest 是关闭全部页面的控制请求。
type CloseAllRequest struct {
	Reason string `json:"reason"`
}

// SessionInfo 是控制接口返回的会话摘要。
type SessionInfo struct {
	UserID       string    `json:"userID"`
	ViewerID     string    `json:"viewerID"`
	State        string    `json:"state"`
	OpenedAt     time.Time `json:"openedAt"`
	LastActiveAt time.Time `json:"lastActiveAt"`
	Busy         bool      `json:"busy"`
}

// Health 是健康检查响应。
type Health struct {
	OK               bool `json:"ok"`
	BrowserConnected bool `json:"browserConnected"`
	Sessions         int  `json:"sessions"`
	MaxPages         int  `json:"maxPages"`
}

type session struct {
	userID       string
	viewerID     string
	page         pageHandle
	openedAt     time.Time
	lastActiveAt time.Time
	busy         bool
}

type sessionManager struct {
	cfg     Config
	browser browserBackend
	logger  *slog.Logger
	now     func() time.Time

	mu                sync.Mutex
	sessions          map[string]*session
	pending           int
	userLocks         map[string]*sync.Mutex
	browserGeneration uint64

	janitorInterval time.Duration
}

func newSessionManager(cfg Config, browser browserBackend, logger *slog.Logger) *sessionManager {
	if logger == nil {
		logger = slog.Default()
	}
	return &sessionManager{
		cfg:             cfg,
		browser:         browser,
		logger:          logger,
		now:             time.Now,
		sessions:        make(map[string]*session),
		userLocks:       make(map[string]*sync.Mutex),
		janitorInterval: defaultJanitorInterval,
	}
}

func validateUserID(userID string) error {
	if !validUserIDPattern.MatchString(userID) {
		return fmt.Errorf("%w: userID must match [A-Za-z0-9-]{1,64}", ErrInvalidUserID)
	}
	return nil
}

func validateReason(reason string) error {
	if _, ok := validCloseReasons[reason]; !ok {
		return fmt.Errorf("%w: reason must be one of idle, ready_timeout, revoked, superseded, backend_restart, shutdown, lifetime", ErrInvalidRequest)
	}
	return nil
}

func normalizeMode(mode string) (string, error) {
	switch mode {
	case "":
		return "read", nil
	case "read", "action":
		return mode, nil
	default:
		return "", fmt.Errorf("%w: mode must be read or action", ErrInvalidRequest)
	}
}

// Open 校验请求并为用户创建独立的 BrowserContext 与 Page。
func (s *sessionManager) Open(ctx context.Context, req OpenRequest) error {
	start := s.now()
	if err := validateUserID(req.UserID); err != nil {
		s.logOpen(req.UserID, req.Mode, err, start)
		return err
	}
	if strings.TrimSpace(req.Token) == "" {
		err := fmt.Errorf("%w: token is required", ErrInvalidRequest)
		s.logOpen(req.UserID, req.Mode, err, start)
		return err
	}
	mode, err := normalizeMode(req.Mode)
	if err != nil {
		s.logOpen(req.UserID, req.Mode, err, start)
		return err
	}

	unlock := s.lockUser(req.UserID)
	defer unlock()

	s.mu.Lock()
	old := s.sessions[req.UserID]
	if old != nil {
		delete(s.sessions, req.UserID)
	}
	s.mu.Unlock()
	if old != nil {
		s.closeSession(old, "superseded")
	}

	s.mu.Lock()
	if len(s.sessions)+s.pending >= s.cfg.MaxPages {
		s.mu.Unlock()
		err := fmt.Errorf("%w: max_pages=%d reached", ErrCapacityExhausted, s.cfg.MaxPages)
		s.logOpen(req.UserID, mode, err, start)
		return err
	}
	s.pending++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.pending--
		s.mu.Unlock()
	}()

	viewerID := ViewerID(req.UserID)
	script, err := buildInitScript(req.Token, viewerID, s.cfg.frontendURL(), s.cfg.APIBaseURL, s.cfg.AgentWSURL)
	if err != nil {
		err = fmt.Errorf("%w: %v", ErrOpenFailed, err)
		s.logOpen(req.UserID, mode, err, start)
		return err
	}
	width, height, err := parseViewport(s.cfg.Viewport)
	if err != nil {
		err = fmt.Errorf("%w: %v", ErrOpenFailed, err)
		s.logOpen(req.UserID, mode, err, start)
		return err
	}

	page, err := s.browser.OpenPage(ctx, pageOpenOptions{
		UserID:      req.UserID,
		Token:       req.Token,
		ViewerID:    viewerID,
		InitScript:  script,
		FrontendURL: s.cfg.frontendURL(),
		Width:       width,
		Height:      height,
		Locale:      s.cfg.Locale,
		Timezone:    s.cfg.Timezone,
	})
	s.reconcileBrowserGeneration()
	if err != nil {
		err = fmt.Errorf("%w: %v", ErrOpenFailed, err)
		s.logOpen(req.UserID, mode, err, start)
		return err
	}

	openedAt := s.now()
	sess := &session{
		userID:       req.UserID,
		viewerID:     viewerID,
		page:         page,
		openedAt:     openedAt,
		lastActiveAt: openedAt,
	}
	s.mu.Lock()
	s.sessions[req.UserID] = sess
	s.mu.Unlock()
	go s.watchPage(sess)

	s.logOpen(req.UserID, mode, nil, start)
	return nil
}

func (s *sessionManager) reconcileBrowserGeneration() {
	generation := s.browser.Generation()
	s.mu.Lock()
	if s.browserGeneration != generation {
		clear(s.sessions)
		s.browserGeneration = generation
	}
	s.mu.Unlock()
}

func (s *sessionManager) watchPage(sess *session) {
	<-sess.page.Done()
	s.mu.Lock()
	current := s.sessions[sess.userID]
	if current == sess {
		delete(s.sessions, sess.userID)
	}
	s.mu.Unlock()
	if current == sess {
		s.closeSession(sess, "page_closed")
	}
}

// Close 关闭指定用户的页面；用户不存在时保持幂等。
func (s *sessionManager) Close(userID, reason string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if err := validateReason(reason); err != nil {
		return err
	}

	unlock := s.lockUser(userID)
	defer unlock()

	s.mu.Lock()
	sess := s.sessions[userID]
	if sess != nil {
		delete(s.sessions, userID)
	}
	s.mu.Unlock()
	if sess != nil {
		s.closeSession(sess, reason)
	}
	return nil
}

// SetActive 记录用户是否有进行中的数字分身任务；空闲回收只关闭无活动任务的页面。
// 用户页面不存在时保持幂等，避免恢复/收尾与空闲关闭并发时报错。
func (s *sessionManager) SetActive(userID string, active bool) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	s.mu.Lock()
	if sess := s.sessions[userID]; sess != nil {
		sess.busy = active
		sess.lastActiveAt = s.now()
	}
	s.mu.Unlock()
	return nil
}

// CloseAll 关闭全部页面并返回关闭数量。
func (s *sessionManager) CloseAll(reason string) (int, error) {
	if err := validateReason(reason); err != nil {
		return 0, err
	}

	s.mu.Lock()
	all := make([]*session, 0, len(s.sessions))
	for userID, sess := range s.sessions {
		all = append(all, sess)
		delete(s.sessions, userID)
	}
	s.mu.Unlock()

	for _, sess := range all {
		s.closeSession(sess, reason)
	}
	return len(all), nil
}

// Sessions 返回按 userID 排序的当前会话摘要。
func (s *sessionManager) Sessions() []SessionInfo {
	if !s.browser.Connected(context.Background()) {
		s.mu.Lock()
		clear(s.sessions)
		s.mu.Unlock()
	}
	s.mu.Lock()
	out := make([]SessionInfo, 0, len(s.sessions))
	for _, sess := range s.sessions {
		out = append(out, SessionInfo{
			UserID:       sess.userID,
			ViewerID:     sess.viewerID,
			State:        "open",
			OpenedAt:     sess.openedAt,
			LastActiveAt: sess.lastActiveAt,
			Busy:         sess.busy,
		})
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].UserID < out[j].UserID
	})
	return out
}

// Health 返回浏览器连接状态与当前容量使用情况。
func (s *sessionManager) Health(ctx context.Context) Health {
	connected := s.browser.Connected(ctx)
	if !connected {
		s.mu.Lock()
		clear(s.sessions)
		s.mu.Unlock()
	}
	s.mu.Lock()
	count := len(s.sessions)
	s.mu.Unlock()
	return Health{
		OK:               connected,
		BrowserConnected: connected,
		Sessions:         count,
		MaxPages:         s.cfg.MaxPages,
	}
}

// Reap 清理断连浏览器留下的会话、超过最大存活时间的页面与空闲页面。
func (s *sessionManager) Reap(now time.Time) {
	if !s.browser.Connected(context.Background()) {
		s.mu.Lock()
		clear(s.sessions)
		s.mu.Unlock()
		return
	}
	lifetime := time.Duration(s.cfg.MaxPageLifetimeMinutes) * time.Minute
	idleClose := time.Duration(s.cfg.IdleCloseMinutes) * time.Minute
	if lifetime <= 0 && idleClose <= 0 {
		return
	}

	var expired, idle []*session
	s.mu.Lock()
	for userID, sess := range s.sessions {
		switch {
		case lifetime > 0 && now.Sub(sess.openedAt) >= lifetime:
			expired = append(expired, sess)
		case idleClose > 0 && !sess.busy && now.Sub(sess.lastActiveAt) >= idleClose:
			idle = append(idle, sess)
		default:
			continue
		}
		delete(s.sessions, userID)
	}
	s.mu.Unlock()
	for _, sess := range expired {
		s.closeSession(sess, "lifetime")
	}
	for _, sess := range idle {
		s.closeSession(sess, "idle")
	}
}

// RunJanitor 定期执行浏览器断连清理与页面最大存活时间回收。
func (s *sessionManager) RunJanitor(ctx context.Context) {
	ticker := time.NewTicker(s.janitorInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Reap(s.now())
		}
	}
}

func (s *sessionManager) CloseBrowser(ctx context.Context) error {
	return s.browser.Close(ctx)
}

func (s *sessionManager) lockUser(userID string) func() {
	s.mu.Lock()
	lock := s.userLocks[userID]
	if lock == nil {
		lock = &sync.Mutex{}
		s.userLocks[userID] = lock
	}
	s.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

func (s *sessionManager) closeSession(sess *session, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	if err := sess.page.Close(ctx); err != nil {
		s.logger.Warn("close twin page failed",
			"userID", sess.userID,
			"viewerID", sess.viewerID,
			"reason", reason,
			"error", err,
		)
		return
	}
	s.logger.Info("closed twin page",
		"userID", sess.userID,
		"viewerID", sess.viewerID,
		"reason", reason,
	)
}

func (s *sessionManager) logOpen(userID, mode string, err error, start time.Time) {
	if !validUserIDPattern.MatchString(userID) {
		userID = "invalid"
	}
	switch mode {
	case "":
		mode = "read"
	case "read", "action":
	default:
		mode = "invalid"
	}
	attrs := []any{
		"userID", userID,
		"mode", mode,
		"duration", s.now().Sub(start).String(),
	}
	if err != nil {
		s.logger.Warn("open twin page failed", append(attrs, "error", err)...)
		return
	}
	s.logger.Info("twin page opened", attrs...)
}

type initScriptPayload struct {
	Token       string `json:"token"`
	ViewerID    string `json:"viewerID"`
	FrontendURL string `json:"frontendURL"`
}

func buildInitScript(token, viewerID, frontendURL, apiBaseURL, agentWSURL string) (string, error) {
	data, err := json.Marshal(initScriptPayload{
		Token:       token,
		ViewerID:    viewerID,
		FrontendURL: frontendURL,
	})
	if err != nil {
		return "", fmt.Errorf("marshal init script: %w", err)
	}
	script := fmt.Sprintf(`(() => {
  const __twin = %s;
  if (window !== window.top || window.location.origin !== new URL(__twin.frontendURL).origin) {
    return;
  }
  localStorage.setItem('boda_token', __twin.token);
  sessionStorage.setItem('buibui.agent.executor-enabled', 'true');
  sessionStorage.setItem('buibui.agent.viewer-id', __twin.viewerID);
  // 收起右侧助手（只留 44px 窄轨，AgentChatPage 变 display:none 不卸载），给截图留出更多页面内容。
  localStorage.setItem('boda_workbench.agent_collapsed', '1');
`, data)

	settings := make(map[string]string, 2)
	if apiBaseURL != "" {
		settings["apiBaseUrl"] = apiBaseURL
	}
	if agentWSURL != "" {
		settings["agentWsUrl"] = agentWSURL
	}
	if len(settings) > 0 {
		settingsData, err := json.Marshal(settings)
		if err != nil {
			return "", fmt.Errorf("marshal init settings: %w", err)
		}
		script += fmt.Sprintf("  window.__BODA_SETTINGS__ = Object.assign(window.__BODA_SETTINGS__ || {}, %s);\n", settingsData)
	}
	script += "})();"
	return script, nil
}
