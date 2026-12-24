// Package agentconn 实现本机 app 到服务端 /ws/agent 的反向连接客户端。
//
// 只负责传输与帧分发：握手（hello / hello.ack）、turn 帧转发、心跳、断线重连；
// turn 执行、工具调用等待、媒体下载等由上层 runtime 负责。
package agentconn

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	agentprotocol "github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

const (
	writeWait        = 10 * time.Second
	pongWait         = 90 * time.Second
	reconnectInitial = time.Second
	reconnectMax     = 10 * time.Second
	maxMessageBytes  = 1 << 20
)

// ErrNotConnected 当前没有可用的服务端连接。
var ErrNotConnected = errors.New("agent connection not established")

// Handler 处理服务端下发的帧。除 Hello 外，回调都在读循环里同步调用，重活需自行起协程。
type Handler interface {
	// Hello 连接建立后要发送的握手信息。
	Hello() *agentprotocol.Hello
	// OnHelloAck 握手成功，拿到 agentID 与工具定义。
	OnHelloAck(ack *agentprotocol.HelloAck)
	OnTurnStart(env *agentprotocol.Envelope, data agentprotocol.TurnStart)
	OnTurnSteer(env *agentprotocol.Envelope, data agentprotocol.TurnSteer)
	OnTurnCancel(env *agentprotocol.Envelope)
	OnTurnAck(env *agentprotocol.Envelope)
	OnTurnAbort(env *agentprotocol.Envelope, data agentprotocol.TurnAbort)
	OnApprovalRespond(env *agentprotocol.Envelope, data agentprotocol.ApprovalRespond)
	OnUserInputRespond(env *agentprotocol.Envelope, data agentprotocol.UserInputRespond)
	OnToolResult(env *agentprotocol.Envelope, data agentprotocol.ToolResult)
	OnExecutorOpen(env *agentprotocol.Envelope, data agentprotocol.ExecutorOpen)
	OnExecutorClose(env *agentprotocol.Envelope, data agentprotocol.ExecutorClose)
	// OnExecutorSessions 返回本机当前页面执行器列表（P2 阶段无 runner，返回空）。
	OnExecutorSessions() []agentprotocol.ExecutorSession
	// OnFilesList 列出本机工作区目录。
	OnFilesList(env *agentprotocol.Envelope, data agentprotocol.FilesListRequest) agentprotocol.FilesListResult
	// OnFilesStat 查询本机工作区路径元信息。
	OnFilesStat(env *agentprotocol.Envelope, data agentprotocol.FilesStatRequest) agentprotocol.FilesStatResult
	// OnFilesRead 读取本机工作区文件并上传到服务端 filestore。
	OnFilesRead(env *agentprotocol.Envelope, data agentprotocol.FilesReadRequest) agentprotocol.FilesReadResult
	// OnDisconnected 连接断开（将自动重连）。
	OnDisconnected(err error)
}

// Client 反向连接客户端，Run 内部自动重连直到 ctx 取消或 Close。
type Client struct {
	wsURL   string
	handler Handler
	logger  *slog.Logger

	mu      sync.Mutex
	conn    *websocket.Conn
	closed  bool
	writeMu sync.Mutex
}

// New 创建客户端。wsURL 形如 ws://host:8765/ws/agent?token=xxx。
func New(wsURL string, handler Handler, logger *slog.Logger) *Client {
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{wsURL: wsURL, handler: handler, logger: logger}
}

// Run 连接服务端并保持在线，断线后自动重连，直到 ctx 结束或 Close。
func (c *Client) Run(ctx context.Context) error {
	backoff := reconnectInitial
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		connected, err := c.runOnce(ctx)
		if c.isClosed() {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.handler.OnDisconnected(err)
		if connected {
			backoff = reconnectInitial
		}
		c.logger.Warn("agent connection lost, reconnecting", "after", backoff.String(), "error", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < reconnectMax {
			backoff *= 2
			if backoff > reconnectMax {
				backoff = reconnectMax
			}
		}
	}
}

func (c *Client) runOnce(ctx context.Context) (bool, error) {
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, c.wsURL, nil)
	if err != nil {
		return false, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = conn.Close()
		return false, nil
	}
	c.conn = conn
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.conn == conn {
			c.conn = nil
		}
		c.mu.Unlock()
		_ = conn.Close()
	}()

	conn.SetReadLimit(maxMessageBytes)
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	hello := agentprotocol.NewEnvelope(agentprotocol.TypeHello)
	hello.WithData(c.handler.Hello())
	if err := c.writeEnvelope(hello); err != nil {
		return false, err
	}

	connected := false
	for {
		_ = conn.SetReadDeadline(time.Now().Add(pongWait))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return connected, err
		}
		env, err := agentprotocol.Decode(raw)
		if err != nil {
			c.logger.Warn("decode agent frame failed", "error", err)
			continue
		}
		if env.Type == agentprotocol.TypeHelloAck {
			var ack agentprotocol.HelloAck
			if err := env.DecodeData(&ack); err != nil {
				return connected, err
			}
			connected = true
			c.handler.OnHelloAck(&ack)
			continue
		}
		c.dispatch(env)
	}
}

func (c *Client) dispatch(env *agentprotocol.Envelope) {
	switch env.Type {
	case agentprotocol.TypeTurnStart:
		var data agentprotocol.TurnStart
		if env.DecodeData(&data) == nil {
			c.handler.OnTurnStart(env, data)
		}
	case agentprotocol.TypeTurnSteer:
		var data agentprotocol.TurnSteer
		if env.DecodeData(&data) == nil {
			c.handler.OnTurnSteer(env, data)
		}
	case agentprotocol.TypeTurnCancel:
		c.handler.OnTurnCancel(env)
	case agentprotocol.TypeTurnAck:
		c.handler.OnTurnAck(env)
	case agentprotocol.TypeTurnAbort:
		var data agentprotocol.TurnAbort
		if env.DecodeData(&data) == nil {
			c.handler.OnTurnAbort(env, data)
		}
	case agentprotocol.TypeApprovalRespond:
		var data agentprotocol.ApprovalRespond
		if env.DecodeData(&data) == nil {
			c.handler.OnApprovalRespond(env, data)
		}
	case agentprotocol.TypeUserInputRespond:
		var data agentprotocol.UserInputRespond
		if env.DecodeData(&data) == nil {
			c.handler.OnUserInputRespond(env, data)
		}
	case agentprotocol.TypeToolResult:
		var data agentprotocol.ToolResult
		if env.DecodeData(&data) == nil {
			c.handler.OnToolResult(env, data)
		}
	case agentprotocol.TypeExecutorOpen:
		var data agentprotocol.ExecutorOpen
		if env.DecodeData(&data) == nil {
			c.handler.OnExecutorOpen(env, data)
		}
	case agentprotocol.TypeExecutorClose:
		var data agentprotocol.ExecutorClose
		if env.DecodeData(&data) == nil {
			c.handler.OnExecutorClose(env, data)
		}
	case agentprotocol.TypeExecutorSessions:
		resp := agentprotocol.NewEnvelope(agentprotocol.TypeExecutorSessionsResult)
		resp.ReplyTo = env.ID
		resp.WithData(&agentprotocol.ExecutorSessionsResult{Sessions: c.handler.OnExecutorSessions()})
		_ = c.writeEnvelope(resp)
	case agentprotocol.TypeFilesList:
		var data agentprotocol.FilesListRequest
		if err := env.DecodeData(&data); err != nil {
			c.replyFile(env, agentprotocol.TypeFilesListResult, &agentprotocol.FilesListResult{
				Error: &agentprotocol.FileError{Code: agentprotocol.FileErrInternal, Message: err.Error()},
			})
			return
		}
		go func() {
			res := c.handler.OnFilesList(env, data)
			c.replyFile(env, agentprotocol.TypeFilesListResult, &res)
		}()
	case agentprotocol.TypeFilesStat:
		var data agentprotocol.FilesStatRequest
		if err := env.DecodeData(&data); err != nil {
			c.replyFile(env, agentprotocol.TypeFilesStatResult, &agentprotocol.FilesStatResult{
				Error: &agentprotocol.FileError{Code: agentprotocol.FileErrInternal, Message: err.Error()},
			})
			return
		}
		go func() {
			res := c.handler.OnFilesStat(env, data)
			c.replyFile(env, agentprotocol.TypeFilesStatResult, &res)
		}()
	case agentprotocol.TypeFilesRead:
		var data agentprotocol.FilesReadRequest
		if err := env.DecodeData(&data); err != nil {
			c.replyFile(env, agentprotocol.TypeFilesReadResult, &agentprotocol.FilesReadResult{
				Error: &agentprotocol.FileError{Code: agentprotocol.FileErrInternal, Message: err.Error()},
			})
			return
		}
		go func() {
			res := c.handler.OnFilesRead(env, data)
			c.replyFile(env, agentprotocol.TypeFilesReadResult, &res)
		}()
	case agentprotocol.TypePing:
		pong := agentprotocol.NewEnvelope(agentprotocol.TypePong)
		pong.ReplyTo = env.ID
		_ = c.writeEnvelope(pong)
	case agentprotocol.TypeError:
		var data agentprotocol.Error
		_ = env.DecodeData(&data)
		c.logger.Warn("server rejected frame", "code", data.Code, "message", data.Message)
	default:
		c.logger.Debug("ignore unknown server frame", "type", env.Type)
	}
}

func (c *Client) replyFile(req *agentprotocol.Envelope, typ agentprotocol.Type, data any) {
	resp := agentprotocol.NewEnvelope(typ)
	resp.ReplyTo = req.ID
	resp.AgentID = req.AgentID
	resp.WithData(data)
	if err := c.writeEnvelope(resp); err != nil {
		c.logger.Debug("send file result failed", "type", typ, "error", err)
	}
}

// SendEnvelope 发送一条已构造好的帧（runtime outbox 重投使用，重投时保持原 ID/Seq）。
func (c *Client) SendEnvelope(env *agentprotocol.Envelope) error {
	return c.writeEnvelope(env)
}

// SendTurnEvent 上报一轮对话中的归一化事件。
func (c *Client) SendTurnEvent(agentID, reqID string, ev *messages.Event) error {
	env := agentprotocol.NewEnvelope(agentprotocol.TypeTurnEvent)
	env.AgentID = agentID
	env.ReqID = reqID
	env.WithData(&agentprotocol.TurnEvent{Event: ev})
	return c.writeEnvelope(env)
}

// SendTurnCompleted 上报本轮结束；turnErr 非空表示失败。
func (c *Client) SendTurnCompleted(agentID, reqID string, turnErr error) error {
	env := agentprotocol.NewEnvelope(agentprotocol.TypeTurnCompleted)
	env.AgentID = agentID
	env.ReqID = reqID
	data := &agentprotocol.TurnCompleted{}
	if turnErr != nil {
		data.Error = turnErr.Error()
	}
	env.WithData(data)
	return c.writeEnvelope(env)
}

// SendToolCall 调用服务端下发的动态工具（ui_*）。
func (c *Client) SendToolCall(agentID, reqID string, call *agentprotocol.ToolCall) error {
	env := agentprotocol.NewEnvelope(agentprotocol.TypeToolCall)
	env.AgentID = agentID
	env.ReqID = reqID
	env.WithData(call)
	return c.writeEnvelope(env)
}

func (c *Client) writeEnvelope(env *agentprotocol.Envelope) error {
	raw, err := agentprotocol.Encode(env)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	conn := c.conn
	closed := c.closed
	c.mu.Unlock()
	if closed || conn == nil {
		return ErrNotConnected
	}
	_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
	if err := conn.WriteMessage(websocket.TextMessage, raw); err != nil {
		// 半开连接写失败时主动关闭，让读循环立刻报错并进入重连，避免拖到读超时超过服务端宽限期。
		_ = conn.Close()
		return err
	}
	return nil
}

// Close 关闭连接并停止自动重连。
func (c *Client) Close() {
	c.mu.Lock()
	c.closed = true
	conn := c.conn
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (c *Client) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}
