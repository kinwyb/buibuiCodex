// 本文件实现 /ws/agent：本机 agent 的反向连接端点。
//
// 与浏览器连接（/ws）的区别：
//   - 浏览器连接进 conn.Hub，按会话订阅接收事件；
//   - 本机 agent 连接是一对一的控制通道：握手 hello 后承载该用户的 1..N 个 profile，
//     由 internal/agents/remote.Hub 管理生命周期，帧格式见 internal/agents/remote/protocol。
//
// 鉴权复用浏览器同一套 Authenticator（token → userID）；一条连接只属于一个用户。

package server

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/kinwyb/buibuiCodex/core/ws/conn"
	"github.com/kinwyb/buibuiCodex/internal/agents/remote"
	agentprotocol "github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
)

// AgentHub 接收本机 agent 的反向连接，由 internal/agents/remote.Hub 实现。
type AgentHub interface {
	Attach(conn remote.Conn, userID string, hello *agentprotocol.Hello) (*agentprotocol.HelloAck, error)
	Detach(connID string)
	HandleFrame(connID string, env *agentprotocol.Envelope)
	CloseAll()
}

// agentPath 本机 agent 端点：/ws -> /ws/agent，文件端点挂在 /ws/agent/files。
func (s *Server) agentPath() string {
	return strings.TrimSuffix(s.cfg.Path, "/") + "/agent"
}

// agentTransferBase 本机 agent 文件端点前缀。
func (s *Server) agentTransferBase() string {
	return s.agentPath() + "/files"
}

// registerAgentTransferRoutes 注册本机 agent 的文件收发端点。
//
// 语义与浏览器文件端点完全一致（按 token 归属读写 filestore），只是路径独立，
// 方便本机 app 用同一套 token 拉取附件、上传产出文件；这里直接复用 files.go 的处理器。
func (s *Server) registerAgentTransferRoutes(mux *http.ServeMux) {
	base := s.agentTransferBase()
	mux.HandleFunc("POST "+base, s.handleFileUpload)
	mux.HandleFunc("PUT "+base, s.handleFileRawUpload)
	mux.HandleFunc("GET "+base+"/{id}", s.handleFileContent)
	mux.HandleFunc("HEAD "+base+"/{id}", s.handleFileContent)
}

// handleAgentWebSocket 处理本机 agent 的连接升级与握手。
func (s *Server) handleAgentWebSocket(w http.ResponseWriter, r *http.Request) {
	if s.opts.AgentHub == nil {
		http.Error(w, "agent endpoint disabled", http.StatusNotFound)
		return
	}
	userID, _, ok := s.authenticate(r)
	if !ok || userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	rawConn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.log.Warn("remote agent upgrade failed", "remote", r.RemoteAddr, "error", err)
		return
	}

	sock := newAgentSocket(rawConn, s.clientCfg, s.log)
	sock.prepareRead()
	go sock.writePump()
	defer func() {
		sock.Close()
		s.opts.AgentHub.Detach(sock.ID())
	}()

	helloEnv, err := sock.readEnvelope()
	if err != nil {
		s.log.Warn("remote agent read hello failed", "user", userID, "error", err)
		return
	}
	if helloEnv.Type != agentprotocol.TypeHello {
		sock.sendError("first frame must be hello")
		return
	}
	var hello agentprotocol.Hello
	if err := helloEnv.DecodeData(&hello); err != nil {
		sock.sendError("invalid hello payload: " + err.Error())
		return
	}
	ack, err := s.opts.AgentHub.Attach(sock, userID, &hello)
	if err != nil {
		s.log.Warn("remote agent attach failed", "user", userID, "error", err)
		sock.sendError(err.Error())
		return
	}
	reply := agentprotocol.NewEnvelope(agentprotocol.TypeHelloAck)
	reply.ReplyTo = helloEnv.ID
	reply.WithData(ack)
	if err := sock.Send(reply); err != nil {
		return
	}

	for {
		env, err := sock.readEnvelope()
		if err != nil {
			return
		}
		s.opts.AgentHub.HandleFrame(sock.ID(), env)
	}
}

// agentSocket 本机 agent 连接的收发实现（ws 层）。
//
// 与 conn.Client 相比不接入浏览器 Hub：没有会话订阅与增量帧丢弃策略，
// 写通道满时直接报错，让上层按断线处理。
type agentSocket struct {
	id         string
	ws         *websocket.Conn
	logger     *slog.Logger
	out        chan []byte
	done       chan struct{}
	closeOnce  sync.Once
	writeWait  time.Duration
	pingPeriod time.Duration
	pongWait   time.Duration
}

func newAgentSocket(ws *websocket.Conn, cfg conn.Config, logger *slog.Logger) *agentSocket {
	if logger == nil {
		logger = slog.Default()
	}
	return &agentSocket{
		id:         uuid.NewString(),
		ws:         ws,
		logger:     logger,
		out:        make(chan []byte, 64),
		done:       make(chan struct{}),
		writeWait:  cfg.WriteWait,
		pingPeriod: cfg.PingPeriod,
		pongWait:   cfg.PongWait,
	}
}

func (s *agentSocket) ID() string { return s.id }

// Send 投递一帧；写队列满说明对端长期不读，按连接异常处理。
func (s *agentSocket) Send(env *agentprotocol.Envelope) error {
	if env == nil {
		return nil
	}
	raw, err := agentprotocol.Encode(env)
	if err != nil {
		return err
	}
	select {
	case <-s.done:
		return errors.New("remote agent socket closed")
	case s.out <- raw:
		return nil
	default:
		return errors.New("remote agent send buffer full")
	}
}

// Close 关闭连接，可重复调用。
func (s *agentSocket) Close() {
	s.closeOnce.Do(func() {
		close(s.done)
		_ = s.ws.Close()
	})
}

func (s *agentSocket) sendError(message string) {
	env := agentprotocol.NewEnvelope(agentprotocol.TypeError)
	env.WithData(&agentprotocol.Error{Code: "bad_request", Message: message})
	_ = s.Send(env)
}

// prepareRead 设置读上限与 pong 心跳续期（连接生命周期内只需设置一次）。
func (s *agentSocket) prepareRead() {
	s.ws.SetReadLimit(agentProtocolMaxMessageSize)
	s.ws.SetPongHandler(func(string) error {
		return s.ws.SetReadDeadline(time.Now().Add(s.pongWait))
	})
}

func (s *agentSocket) readEnvelope() (*agentprotocol.Envelope, error) {
	if err := s.ws.SetReadDeadline(time.Now().Add(s.pongWait)); err != nil {
		return nil, err
	}
	_, raw, err := s.ws.ReadMessage()
	if err != nil {
		return nil, err
	}
	return agentprotocol.Decode(raw)
}

func (s *agentSocket) writePump() {
	ticker := time.NewTicker(s.pingPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case raw := <-s.out:
			if err := s.write(raw); err != nil {
				s.Close()
				return
			}
		case <-ticker.C:
			if err := s.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(s.writeWait)); err != nil {
				s.Close()
				return
			}
		}
	}
}

func (s *agentSocket) write(raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	if err := s.ws.SetWriteDeadline(time.Now().Add(s.writeWait)); err != nil {
		return err
	}
	return s.ws.WriteMessage(websocket.TextMessage, raw)
}

// agentProtocolMaxMessageSize 本机 agent 帧上限，与浏览器协议对齐（1MB）。
const agentProtocolMaxMessageSize = 1 << 20
