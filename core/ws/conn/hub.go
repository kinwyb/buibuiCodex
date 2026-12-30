package conn

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common"
)

// primaryGracePeriod 主连接断开后保留主连接标记的宽限期。
// 覆盖前端自动重连（1s/2s/4s/8s/15s，共 30s）及随后手动点「重连」，
// 期间原主页面（同 viewerID）重连仍算主连接，避免闪断后会话错乱。
const primaryGracePeriod = 2 * time.Minute

// primaryViewer 用户的主连接标记；主连接断开后 expiresAt 非零，宽限期内仍归原 viewerID。
type primaryViewer struct {
	viewerID  string
	expiresAt time.Time
}

// Hub 维护所有 WebSocket 连接，并按会话把消息路由给订阅者。
type Hub struct {
	mu                sync.RWMutex
	clients           map[string]*Client                    // clientID -> Client
	sessions          map[string]map[string]*Client         // sessionID -> clientID -> Client
	primaryViewers    map[string]primaryViewer              // userID -> 主连接标记
	executors         map[string]ExecutorBinding            // userID -> active executor
	executorListeners map[string]map[chan struct{}]struct{} // userID -> waiters
	seq               atomic.Int64                          // 全局单调序号
}

// ExecutorBinding 一个用户的当前 Web 数字分身执行器。
type ExecutorBinding struct {
	ClientID     string
	UserID       string
	TargetID     string
	SessionID    string
	Mode         string
	Capabilities []string
}

// NewHub 创建连接集合
func NewHub() *Hub {
	return &Hub{
		clients:           make(map[string]*Client),
		sessions:          make(map[string]map[string]*Client),
		primaryViewers:    make(map[string]primaryViewer),
		executors:         make(map[string]ExecutorBinding),
		executorListeners: make(map[string]map[chan struct{}]struct{}),
	}
}

// Add 注册连接。
// 同一用户的第一个连接为主连接；数字分身页面（twin- 前缀）永远算临时连接，不占主连接标记。
func (h *Hub) Add(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if common.IsTwinViewerID(c.viewerID) {
		c.temporary = true
		c.SetChatID(c.viewerID)
		h.clients[c.id] = c
		return
	}

	primary, hasPrimary := h.primaryViewers[c.userID]
	if hasPrimary && !primary.expiresAt.IsZero() && time.Now().After(primary.expiresAt) {
		delete(h.primaryViewers, c.userID)
		hasPrimary = false
	}
	switch {
	case !hasPrimary:
		h.primaryViewers[c.userID] = primaryViewer{viewerID: c.viewerID}
		c.temporary = false
	case primary.viewerID == c.viewerID:
		h.primaryViewers[c.userID] = primaryViewer{viewerID: c.viewerID}
		c.temporary = false
	default:
		c.temporary = true
		c.SetChatID(c.viewerID)
	}
	h.clients[c.id] = c
}

// Remove 注销连接，并清理其所有会话订阅
func (h *Hub) Remove(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, c.id)
	for sessionID, set := range h.sessions {
		delete(set, c.id)
		if len(set) == 0 {
			delete(h.sessions, sessionID)
		}
	}
	if binding, ok := h.executors[c.userID]; ok && binding.ClientID == c.id {
		delete(h.executors, c.userID)
		h.notifyExecutorLocked(c.userID)
	}

	// 主连接断开且还有同用户连接时进入宽限期：原主页面（同 viewerID）宽限期内重连仍是主连接，
	// 其它新连接保持临时，宽限期过后释放；该用户已无任何连接则立即释放，下一个页面直接成为主连接。
	if primary, ok := h.primaryViewers[c.userID]; ok {
		hasUserClient := false
		for _, other := range h.clients {
			if other.userID == c.userID {
				hasUserClient = true
				break
			}
		}
		switch {
		case !hasUserClient:
			delete(h.primaryViewers, c.userID)
		case primary.viewerID == c.viewerID:
			h.primaryViewers[c.userID] = primaryViewer{
				viewerID:  primary.viewerID,
				expiresAt: time.Now().Add(primaryGracePeriod),
			}
		}
	}
}

// SetExecutor 把连接设为用户的活动执行器，返回被替换的旧绑定。
func (h *Hub) SetExecutor(c *Client, binding ExecutorBinding) (ExecutorBinding, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	previous, replaced := h.executors[c.userID]
	binding.UserID = c.userID
	binding.ClientID = c.id
	h.executors[c.userID] = binding
	h.notifyExecutorLocked(c.userID)
	return previous, replaced
}

// ActiveExecutor 返回用户当前的活动执行器。
func (h *Hub) ActiveExecutor(userID string) (ExecutorBinding, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	binding, ok := h.executors[userID]
	return binding, ok
}

// ClearExecutor 清除指定连接的执行器身份，返回被清除的绑定。
func (h *Hub) ClearExecutor(c *Client) (ExecutorBinding, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	binding, ok := h.executors[c.userID]
	if !ok || binding.ClientID != c.id {
		return ExecutorBinding{}, false
	}
	delete(h.executors, c.userID)
	h.notifyExecutorLocked(c.userID)
	return binding, true
}

// WatchExecutor 订阅用户执行器变化，返回的取消函数用于移除监听。
func (h *Hub) WatchExecutor(userID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	listeners := h.executorListeners[userID]
	if listeners == nil {
		listeners = make(map[chan struct{}]struct{})
		h.executorListeners[userID] = listeners
	}
	listeners[ch] = struct{}{}
	h.mu.Unlock()

	return ch, func() {
		h.mu.Lock()
		listeners := h.executorListeners[userID]
		delete(listeners, ch)
		if len(listeners) == 0 {
			delete(h.executorListeners, userID)
		}
		h.mu.Unlock()
	}
}

func (h *Hub) notifyExecutorLocked(userID string) {
	for ch := range h.executorListeners[userID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Subscribe 让连接订阅指定会话
func (h *Hub) Subscribe(c *Client, sessionID string) {
	if sessionID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	set, ok := h.sessions[sessionID]
	if !ok {
		set = make(map[string]*Client)
		h.sessions[sessionID] = set
	}
	set[c.id] = c
}

// Unsubscribe 取消连接对指定会话的订阅。
func (h *Hub) Unsubscribe(c *Client, sessionID string) {
	if sessionID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	set := h.sessions[sessionID]
	delete(set, c.id)
	if len(set) == 0 {
		delete(h.sessions, sessionID)
	}
}

// UnsubscribeClient 按 clientID 取消指定会话订阅。
func (h *Hub) UnsubscribeClient(clientID, sessionID string) {
	if clientID == "" || sessionID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	set := h.sessions[sessionID]
	delete(set, clientID)
	if len(set) == 0 {
		delete(h.sessions, sessionID)
	}
}

// ClientIDForViewer 返回订阅了会话且 viewerID 匹配的连接。
func (h *Hub) ClientIDForViewer(sessionID, viewerID string) string {
	if sessionID == "" || viewerID == "" {
		return ""
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, c := range h.sessions[sessionID] {
		if c.viewerID == viewerID {
			return c.id
		}
	}
	return ""
}

// Dispatch 把消息投递给订阅了该会话的连接，返回投递数量
func (h *Hub) Dispatch(sessionID string, env *protocol.Envelope) int {
	if sessionID == "" || env == nil {
		return 0
	}
	h.mu.RLock()
	set := h.sessions[sessionID]
	targets := make([]*Client, 0, len(set))
	for _, c := range set {
		targets = append(targets, c)
	}
	h.mu.RUnlock()

	if len(targets) == 0 {
		return 0
	}
	return h.deliver(targets, env)
}

// DispatchClient 精确投递给指定连接。
func (h *Hub) DispatchClient(clientID string, env *protocol.Envelope) int {
	if clientID == "" || env == nil {
		return 0
	}
	h.mu.RLock()
	c := h.clients[clientID]
	h.mu.RUnlock()
	if c == nil {
		return 0
	}
	return h.deliver([]*Client{c}, env)
}

// Broadcast 把消息投递给所有连接，返回投递数量
func (h *Hub) Broadcast(env *protocol.Envelope) int {
	if env == nil {
		return 0
	}
	h.mu.RLock()
	targets := make([]*Client, 0, len(h.clients))
	for _, c := range h.clients {
		targets = append(targets, c)
	}
	h.mu.RUnlock()

	if len(targets) == 0 {
		return 0
	}
	return h.deliver(targets, env)
}

// deliver 统一序列化一次后分发给多个连接
func (h *Hub) deliver(targets []*Client, env *protocol.Envelope) int {
	env.Seq = h.seq.Add(1)
	raw := protocol.EncodeEnvelope(env)
	if raw == nil {
		return 0
	}
	critical := !protocol.IsDelta(env.Kind, env.Type)
	sent := 0
	for _, c := range targets {
		if c.enqueue(raw, critical) {
			sent++
		}
	}
	return sent
}

// Count 当前连接数
func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// SessionCount 当前被订阅的会话数
func (h *Hub) SessionCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.sessions)
}

// CloseAll 通知所有连接后逐个关闭
func (h *Hub) CloseAll(reason string) {
	h.mu.RLock()
	targets := make([]*Client, 0, len(h.clients))
	for _, c := range h.clients {
		targets = append(targets, c)
	}
	h.mu.RUnlock()

	if len(targets) > 0 {
		env := protocol.NewEnvelope(protocol.KindSystem, protocol.TypeShutdown).
			WithData(&protocol.ShutdownData{Reason: reason})
		h.Broadcast(env)
	}
	for _, c := range targets {
		c.Close()
	}
}
