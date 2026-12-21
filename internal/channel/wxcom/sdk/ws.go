package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/kinwyb/buibuiCodex/internal/files"

	"github.com/kinwyb/buibuiCodex/internal/common"
)

const wsFrameDebug = false

const (
	// replyWorkerCount 回复发送的并行 worker 数量
	replyWorkerCount = 3
	// replyMaxBurstPerKey 同一个 req_id 连续处理的最大条数，超过后让出线程给其他 req_id
	replyMaxBurstPerKey = 10
	// replyQueueLimit 单个 req_id 最大积压条数
	replyQueueLimit = 100
)

// replyQueueItem 回复队列项
type replyQueueItem struct {
	reqID  string
	frame  *WsFrame
	result chan *WsFrame
	err    chan error
}

// Key 实现 common.WorkItem，按 reqID 分区调度。
func (i *replyQueueItem) Key() string { return i.reqID }

// pendingAck 待处理回执
type pendingAck struct {
	result  chan *WsFrame
	err     chan error
	timeout *time.Timer
	reqID   string
}

type IWsHandler interface {
	OnConnected()
	OnAuthenticated()
	OnDisconnected(reason string)
	OnReconnecting(attempt int)
	OnError(error)
	OnMessage(frame *WsFrame)
	OnEvent(frame *WsFrame)
}

type replyWorker = common.Worker[*replyQueueItem]

// WsManager WebSocket连接管理器
// 负责维护与企业微信的WebSocket长连接，包括心跳、重连、认证、串行回复队列等
type WsManager struct {
	config *WxComConfig
	logger *slog.Logger
	fs     *files.TempFile

	// WebSocket连接
	conn          *websocket.Conn
	connMu        sync.Mutex
	isConnected   bool
	isManualClose bool

	// 认证状态
	isAuthenticated bool

	// 心跳
	heartbeatCancel context.CancelFunc
	missedPongCount int

	// 重连
	reconnectAttempts int

	// 回复发送 worker：相同 reqID 串行，不同 reqID 并行
	replyWorker   *replyWorker
	replyWorkerMu sync.Mutex

	// 每个 reqID 的待处理条数，限制单 reqID 积压
	replyCounts   map[string]int
	replyCountsMu sync.Mutex

	// 待处理回执
	pendingAcks   map[string]*pendingAck
	pendingAcksMu sync.Mutex

	// 回调
	handler IWsHandler

	// 接收循环
	receiveCancel context.CancelFunc
	receiveCtx    context.Context

	// 停止信号
	stopChan chan struct{}
}

// NewWsManager 创建WebSocket管理器
func NewWsManager(config *WxComConfig, logger *slog.Logger, handler IWsHandler, tempFile *files.TempFile) *WsManager {
	return &WsManager{
		config:      config,
		fs:          tempFile,
		logger:      logger,
		replyCounts: make(map[string]int),
		pendingAcks: make(map[string]*pendingAck),
		stopChan:    make(chan struct{}),
		handler:     handler,
	}
}

// SetCredentials 设置认证凭证 (已通过config设置)
func (m *WsManager) SetCredentials(botID, secret string) {
	m.config.BotID = botID
	m.config.Secret = secret
}

// Connect 建立WebSocket连接
func (m *WsManager) Connect(ctx context.Context) error {
	m.isManualClose = false

	// 清理旧连接
	m.cleanup()

	m.logger.Info("Connecting to WebSocket", "url", m.config.WSURL)

	dialer := websocket.DefaultDialer
	conn, _, err := dialer.DialContext(ctx, m.config.WSURL, nil)
	if err != nil {
		m.logger.Error("Failed to create WebSocket connection", "error", err)
		if m.handler != nil {
			m.handler.OnError(err)
		}
		// 安排重连
		go m.reconnect(ctx)
		return err
	}

	m.connMu.Lock()
	m.conn = conn
	m.isConnected = true
	m.connMu.Unlock()

	m.reconnectAttempts = 0
	m.missedPongCount = 0

	m.logger.Info("WebSocket connection established, sending auth...")

	// 连接建立回调
	if m.handler != nil {
		m.handler.OnConnected()
	}

	// 发送认证帧
	if err := m.sendAuth(ctx); err != nil {
		m.logger.Error("Failed to send auth frame", "error", err)
		return err
	}

	// 启动消息接收循环
	m.receiveCtx, m.receiveCancel = context.WithCancel(context.Background())
	go m.receiveLoop(m.receiveCtx)

	return nil
}

// reconnect 安排重连
func (m *WsManager) reconnect(ctx context.Context) {
	if m.isManualClose {
		return
	}

	if m.config.MaxReconnect != -1 && m.reconnectAttempts >= m.config.MaxReconnect {
		m.logger.Error("Max reconnect attempts reached", "attempts", m.reconnectAttempts)
		if m.handler != nil {
			m.handler.OnError(ErrMaxReconnect)
		}
		return
	}

	m.reconnectAttempts++
	// 指数退避：1s, 2s, 4s, 8s ... 上限30s
	delay := min(
		m.config.ReconnectInterval*(1<<(m.reconnectAttempts-1)),
		DefaultReconnectMaxDelay,
	)

	m.logger.Info("Reconnecting...", "attempt", m.reconnectAttempts, "delay_ms", delay)
	if m.handler != nil {
		m.handler.OnReconnecting(m.reconnectAttempts)
	}

	time.Sleep(time.Duration(delay) * time.Millisecond)
	if m.isManualClose {
		return
	}

	m.Connect(ctx)
}

// cleanup 清理WebSocket连接
func (m *WsManager) cleanup() {
	// 停止接收循环
	if m.receiveCancel != nil {
		m.receiveCancel()
		m.receiveCancel = nil
	}

	// 停止心跳
	m.stopHeartbeat()

	// 关闭连接
	m.connMu.Lock()
	if m.conn != nil {
		// 使用CloseMessage发送关闭帧
		err := m.conn.WriteMessage(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, "Manual disconnect"),
		)
		if err != nil {
			m.conn.Close()
		}
		m.conn = nil
	}
	m.isConnected = false
	m.isAuthenticated = false
	m.connMu.Unlock()

	// 清理待处理消息
	m.clearPendingMessages("connection closed")
	m.stopReplyWorkers()
}

// sendAuth 发送认证帧
func (m *WsManager) sendAuth(ctx context.Context) error {
	reqID := generateReqID(WsCmdSubscribe)
	frame := &WsFrame{
		Cmd: WsCmdSubscribe,
		Headers: map[string]string{
			"req_id": reqID,
		},
		Body: map[string]any{
			"bot_id": m.config.BotID,
			"secret": m.config.Secret,
		},
	}

	return m.send(frame)
}

// receiveLoop 消息接收循环
func (m *WsManager) receiveLoop(ctx context.Context) {
	defer m.cleanup()

	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stopChan:
			return
		default:
		}

		m.connMu.Lock()
		conn := m.conn
		m.connMu.Unlock()

		if conn == nil {
			return
		}

		_, rawMessage, err := conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				m.logger.Warn("WebSocket connection closed", "error", err)
			}
			m.stopHeartbeat()
			m.clearPendingMessages(fmt.Sprintf("WebSocket connection closed (%v)", err))
			if m.handler != nil {
				m.handler.OnDisconnected(err.Error())
			}
			if !m.isManualClose {
				go m.reconnect(context.Background())
			}
			return
		}

		var frame WsFrame
		if err := json.Unmarshal(rawMessage, &frame); err != nil {
			m.logger.Error("Failed to parse WebSocket message", "error", err)
			continue
		}

		m.handleFrame(&frame)
	}
}

// handleFrame 处理收到的帧数据
func (m *WsManager) handleFrame(frame *WsFrame) {
	cmd := frame.Cmd

	// 收到任何帧都重置心跳计数，证明连接活跃
	m.missedPongCount = 0

	// 消息推送
	if cmd == WsCmdCallback {
		if wsFrameDebug {
			m.logger.Debug("Received push message")
		}
		if m.handler != nil {
			m.handler.OnMessage(frame)
		}
		return
	}

	// 事件推送
	if cmd == WsCmdEventCallback {
		if wsFrameDebug {
			m.logger.Debug("Received event callback")
		}
		if m.handler != nil {
			m.handler.OnEvent(frame)
		}
		return
	}

	// 无cmd的帧：认证响应、心跳响应或回复消息回执
	reqID := frame.Headers["req_id"]

	// 检查是否是回复消息的回执
	m.pendingAcksMu.Lock()
	if ack, ok := m.pendingAcks[reqID]; ok {
		m.handleReplyAck(reqID, frame, ack)
		m.pendingAcksMu.Unlock()
		return
	}
	m.pendingAcksMu.Unlock()

	// 认证响应
	if reqID != "" && len(reqID) > len(WsCmdSubscribe) && reqID[:len(WsCmdSubscribe)] == WsCmdSubscribe {
		if frame.ErrCode != 0 {
			m.logger.Error("Authentication failed", "errcode", frame.ErrCode, "errmsg", frame.ErrMsg)
			if m.handler != nil {
				m.handler.OnError(fmt.Errorf("authentication failed: %s (code: %d)", frame.ErrMsg, frame.ErrCode))
			}
			return
		}
		m.logger.Info("Authentication successful")
		m.connMu.Lock()
		m.isAuthenticated = true
		m.connMu.Unlock()
		m.startHeartbeat()

		// 启动回复 workers
		m.startReplyWorkers()

		if m.handler != nil {
			m.handler.OnAuthenticated()
		}
		return
	}

	// 心跳响应
	if reqID != "" && len(reqID) > len(WsCmdHeartbeat) && reqID[:len(WsCmdHeartbeat)] == WsCmdHeartbeat {
		if frame.ErrCode != 0 {
			m.logger.Warn("Heartbeat ack error", "errcode", frame.ErrCode, "errmsg", frame.ErrMsg)
			return
		}
		m.missedPongCount = 0
		if wsFrameDebug {
			m.logger.Debug("Received heartbeat ack")
		}
		return
	}

	// 回复回执可能重复或迟到；空 body 的无 cmd 帧不应再交给消息解析器。
	if cmd == "" && reqID != "" && len(frame.Body) == 0 {
		if frame.ErrCode != 0 {
			m.logger.Warn("Unmatched reply ack", "req_id", reqID, "errcode", frame.ErrCode, "errmsg", frame.ErrMsg)
		} else if wsFrameDebug {
			m.logger.Debug("Ignored duplicate reply ack", "req_id", reqID)
		}
		return
	}

	// 未知帧类型
	m.logger.Warn("Received unknown frame", "cmd", cmd, "req_id", reqID)
	if m.handler != nil {
		m.handler.OnMessage(frame)
	}
}

// startHeartbeat 启动心跳
func (m *WsManager) startHeartbeat() {
	m.stopHeartbeat()

	ctx, cancel := context.WithCancel(context.Background())
	m.heartbeatCancel = cancel

	go m.heartbeatLoop(ctx)
	m.logger.Debug("Heartbeat timer started", "interval", m.config.HeartbeatInterval)

}

// stopHeartbeat 停止心跳
func (m *WsManager) stopHeartbeat() {
	if m.heartbeatCancel != nil {
		m.heartbeatCancel()
		m.heartbeatCancel = nil
		if wsFrameDebug {
			m.logger.Debug("Heartbeat timer stopped")
		}
	}
}

// heartbeatLoop 心跳循环
func (m *WsManager) heartbeatLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(m.config.HeartbeatInterval) * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.sendHeartbeat()
		}
	}
}

// sendHeartbeat 发送心跳
func (m *WsManager) sendHeartbeat() {
	// 检查连续未收到pong的次数
	if m.missedPongCount >= DefaultMaxMissedPong {
		m.logger.Warn("No heartbeat ack received for consecutive pings, connection considered dead")
		m.stopHeartbeat()
		// 强制关闭底层连接
		m.connMu.Lock()
		if m.conn != nil {
			m.conn.Close()
			m.conn = nil
		}
		m.isConnected = false
		m.connMu.Unlock()
		return
	}

	m.missedPongCount++

	reqID := generateReqID(WsCmdHeartbeat)
	frame := &WsFrame{
		Cmd: WsCmdHeartbeat,
		Headers: map[string]string{
			"req_id": reqID,
		},
	}

	if err := m.send(frame); err != nil {
		m.logger.Error("Failed to send heartbeat", "error", err)
	}
}

// send 发送数据帧
func (m *WsManager) send(frame *WsFrame) error {
	m.connMu.Lock()
	defer m.connMu.Unlock()

	if m.conn == nil || !m.isConnected {
		return ErrNotConnected
	}

	data, err := json.Marshal(frame)
	if err != nil {
		return err
	}

	return m.conn.WriteMessage(websocket.TextMessage, data)
}

// SendReply 通过WebSocket通道发送回复消息
// 同一个reqID的消息会被放入队列中串行发送，不同reqID由不同worker并行处理
func (m *WsManager) SendReply(ctx context.Context, reqID string, body map[string]any, cmd string) (*WsFrame, error) {
	frame := &WsFrame{
		Cmd: cmd,
		Headers: map[string]string{
			"req_id": reqID,
		},
		Body: body,
	}

	m.replyCountsMu.Lock()
	if m.replyCounts[reqID] >= replyQueueLimit {
		m.replyCountsMu.Unlock()
		return nil, ErrQueueFull
	}
	m.replyCounts[reqID]++
	m.replyCountsMu.Unlock()

	item := &replyQueueItem{
		reqID:  reqID,
		frame:  frame,
		result: make(chan *WsFrame, 1),
		err:    make(chan error, 1),
	}
	m.pushReply(item)

	// 等待结果
	select {
	case result := <-item.result:
		return result, nil
	case err := <-item.err:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// SendCommand 发送 WebSocket 命令并等待响应
// 用于上传素材等非回复类命令，不走 reply worker 队列
func (m *WsManager) SendCommand(ctx context.Context, cmd string, body map[string]any, timeout time.Duration) (*WsFrame, error) {
	reqID := generateReqID(cmd)
	frame := &WsFrame{
		Cmd: cmd,
		Headers: map[string]string{
			"req_id": reqID,
		},
		Body: body,
	}

	// 发送帧
	if err := m.send(frame); err != nil {
		return nil, err
	}

	// 创建 ack channel
	ackResultCh := make(chan *WsFrame, 1)
	ackErrCh := make(chan error, 1)

	ack := &pendingAck{
		result: ackResultCh,
		err:    ackErrCh,
		reqID:  reqID,
	}
	ack.timeout = time.AfterFunc(timeout, func() {
		m.onReplyAckTimeout(reqID, ack)
	})

	m.pendingAcksMu.Lock()
	m.pendingAcks[reqID] = ack
	m.pendingAcksMu.Unlock()

	m.logger.Debug("Command sent", "cmd", cmd, "req_id", reqID)

	select {
	case result := <-ackResultCh:
		return result, nil
	case err := <-ackErrCh:
		return nil, err
	case <-ctx.Done():
		// 清理 ack
		m.pendingAcksMu.Lock()
		delete(m.pendingAcks, reqID)
		m.pendingAcksMu.Unlock()
		return nil, ctx.Err()
	}
}

// startReplyWorkers 启动回复发送 worker，已启动则忽略。
func (m *WsManager) startReplyWorkers() {
	m.replyWorkerMu.Lock()
	defer m.replyWorkerMu.Unlock()
	m.replyWorkerLocked()
}

// stopReplyWorkers 停止回复 worker 并排空已入队任务。
// 需在连接关闭后调用：排空时发送会立即失败，调用方拿到错误而不是一直等待。
func (m *WsManager) stopReplyWorkers() {
	m.replyWorkerMu.Lock()
	defer m.replyWorkerMu.Unlock()
	if m.replyWorker == nil {
		return
	}
	m.replyWorker.Close(true)
	m.replyWorker = nil
}

// pushReply 入队一条回复，worker 未启动时按需创建。
func (m *WsManager) pushReply(item *replyQueueItem) {
	m.replyWorkerMu.Lock()
	defer m.replyWorkerMu.Unlock()
	m.replyWorkerLocked().Push(item)
}

// replyWorkerLocked 返回回复 worker，没有则创建并启动。调用方需持有 replyWorkerMu。
func (m *WsManager) replyWorkerLocked() *common.Worker[*replyQueueItem] {
	if m.replyWorker == nil {
		m.replyWorker = common.NewWorker[*replyQueueItem](m.handleReplyItem)
		m.replyWorker.Start(replyWorkerCount, replyMaxBurstPerKey)
		m.logger.Info("Reply workers started", "count", replyWorkerCount, "max_burst_per_key", replyMaxBurstPerKey)
	}
	return m.replyWorker
}

// handleReplyItem 发送一条回复并等待回执，由 worker 按 reqID 串行调用。
func (m *WsManager) handleReplyItem(item *replyQueueItem) {
	result, err := m.sendAndWaitAck(item.frame, item.reqID)

	m.replyCountsMu.Lock()
	if n := m.replyCounts[item.reqID]; n > 1 {
		m.replyCounts[item.reqID] = n - 1
	} else {
		delete(m.replyCounts, item.reqID)
	}
	m.replyCountsMu.Unlock()

	if err != nil {
		item.err <- err
		return
	}
	item.result <- result
}

// sendAndWaitAck 发送帧并等待回执
func (m *WsManager) sendAndWaitAck(frame *WsFrame, reqID string) (*WsFrame, error) {
	// 创建 ack channel
	ackResultCh := make(chan *WsFrame, 1)
	ackErrCh := make(chan error, 1)

	ack := &pendingAck{
		result: ackResultCh,
		err:    ackErrCh,
		reqID:  reqID,
	}
	ack.timeout = time.AfterFunc(time.Duration(DefaultReplyAckTimeout)*time.Second, func() {
		m.onReplyAckTimeout(reqID, ack)
	})

	m.pendingAcksMu.Lock()
	m.pendingAcks[reqID] = ack
	m.pendingAcksMu.Unlock()

	// 先登记回执再发送，企微回执可能在 WriteMessage 返回前就到达。
	if err := m.send(frame); err != nil {
		ack.timeout.Stop()
		m.pendingAcksMu.Lock()
		delete(m.pendingAcks, reqID)
		m.pendingAcksMu.Unlock()
		return nil, err
	}

	if wsFrameDebug {
		m.logger.Debug("Reply message sent", "req_id", reqID)
	}

	select {
	case result := <-ackResultCh:
		return result, nil
	case err := <-ackErrCh:
		return nil, err
	}
}

// handleReplyAck 处理回复消息的回执
func (m *WsManager) handleReplyAck(reqID string, frame *WsFrame, ack *pendingAck) {
	// 取消超时
	if ack.timeout != nil {
		ack.timeout.Stop()
	}

	// 删除pending
	delete(m.pendingAcks, reqID)

	if frame.ErrCode != 0 {
		m.logger.Warn("Reply ack error", "req_id", reqID, "errcode", frame.ErrCode, "errmsg", frame.ErrMsg)
		ack.err <- fmt.Errorf("reply ack error: %s (code: %d)", frame.ErrMsg, frame.ErrCode)
	} else {
		if wsFrameDebug {
			m.logger.Debug("Reply ack received", "req_id", reqID)
		}
		ack.result <- frame
	}
}

// onReplyAckTimeout 回复回执超时回调
func (m *WsManager) onReplyAckTimeout(reqID string, ack *pendingAck) {
	m.pendingAcksMu.Lock()
	delete(m.pendingAcks, reqID)
	m.pendingAcksMu.Unlock()

	m.logger.Warn("Reply ack timeout", "req_id", reqID, "timeout_sec", DefaultReplyAckTimeout)
	ack.err <- ErrReplyTimeout
}

// clearPendingMessages 清理所有待处理的消息和回执
func (m *WsManager) clearPendingMessages(reason string) {
	m.pendingAcksMu.Lock()
	for reqID, ack := range m.pendingAcks {
		if ack.timeout != nil {
			ack.timeout.Stop()
		}
		ack.err <- fmt.Errorf("%s, reply cancelled", reason)
		delete(m.pendingAcks, reqID)
	}
	m.pendingAcksMu.Unlock()

	m.replyCountsMu.Lock()
	m.replyCounts = make(map[string]int)
	m.replyCountsMu.Unlock()
}

// Disconnect 断开连接
func (m *WsManager) Disconnect() {
	m.isManualClose = true
	m.stopHeartbeat()

	close(m.stopChan)

	m.connMu.Lock()
	if m.conn != nil {
		// 发送关闭帧
		err := m.conn.WriteMessage(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, "Manual disconnect"),
		)
		if err != nil {
			m.logger.Debug("Failed to send close message", "error", err)
		}
		m.conn.Close()
		m.conn = nil
	}
	m.isConnected = false
	m.isAuthenticated = false
	m.connMu.Unlock()

	m.clearPendingMessages("Connection manually closed")
	m.stopReplyWorkers()

	m.logger.Info("WebSocket connection manually closed")
}

// IsConnected 获取当前连接状态
func (m *WsManager) IsConnected() bool {
	m.connMu.Lock()
	defer m.connMu.Unlock()
	return m.isConnected
}

// IsAuthenticated 获取认证状态
func (m *WsManager) IsAuthenticated() bool {
	m.connMu.Lock()
	defer m.connMu.Unlock()
	return m.isAuthenticated
}

// generateReqID 生成请求ID
func generateReqID(cmd string) string {
	return fmt.Sprintf("%s_%s", cmd, uuid.New().String()[:8])
}
