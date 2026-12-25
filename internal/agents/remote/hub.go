package remote

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

var (
	// ErrNotConnected 表示该用户没有在线的本机 agent 连接。
	ErrNotConnected = errors.New("remote agent not connected")
	// errAgentReplaced 表示同一用户的新连接顶掉了旧连接。
	errAgentReplaced = errors.New("remote agent connection replaced")
)

// Registrar 由 internal.Manager 实现：负责把本机 agent 挂上服务端工具并注册进 agents.Manager。
type Registrar interface {
	RegisterRemoteAgent(agent *Agent)
	UnregisterRemoteAgent(agentID string)
}

// Hub 管理每个用户至多一条本机 agent 连接。
//
// 一条连接可承载多个 profile，每个 profile 对应一个 remote.Agent；
// 同一用户新连接会顶掉旧连接（旧连接上的在途 turn 立即以错误结束）。
// 连接断开后在宽限期内保留在途 turn：同 ClientID 重连直接复用原 state，
// 本机重投的 turn.event / turn.completed 按 Seq 去重后续传；宽限期过期才以错误收尾。
type Hub struct {
	registrar Registrar
	logger    *slog.Logger
	grace     time.Duration

	// opMu 串行化 Attach / Detach / CloseAll，避免同用户连接替换交错；
	// 锁内不做会和 ws 读循环互相等待的 conn.Close。
	opMu sync.Mutex

	mu     sync.Mutex
	conns  map[string]*connection
	byUser map[string]*connection
}

type connection struct {
	id            string
	clientID      string
	userID        string
	conn          Conn // 断线宽限期内为 nil
	agents        map[string]*Agent
	defaultAgent  string
	twinAgent     string
	runnerEnabled bool
	pending       map[string]chan *protocol.Envelope // request ID -> waiter
	graceTimer    *time.Timer
}

// disconnectGrace 连接断开后等待本机重连的宽限期。
const disconnectGrace = 60 * time.Second

// NewHub 创建本机 agent 连接注册表。
func NewHub(registrar Registrar, logger *slog.Logger) *Hub {
	if logger == nil {
		logger = slog.Default()
	}
	return &Hub{
		registrar: registrar,
		logger:    logger,
		grace:     disconnectGrace,
		conns:     make(map[string]*connection),
		byUser:    make(map[string]*connection),
	}
}

// AgentID 生成服务端分配的本机 agent 标识：local:<userID>:<profile>。
func AgentID(userID, profile string) string {
	return "local:" + userID + ":" + profile
}

// Attach 完成握手：校验 hello；同 ClientID 重连复用原 state 与在途 turn，
// 否则替换同用户旧连接并注册各 profile 的 remote.Agent。
func (h *Hub) Attach(conn Conn, userID string, hello *protocol.Hello) (*protocol.HelloAck, error) {
	if h == nil || conn == nil || strings.TrimSpace(userID) == "" {
		return nil, errors.New("remote hub: conn and userID are required")
	}
	profiles, defaultProfile, twinProfile, err := normalizeHello(hello)
	if err != nil {
		return nil, err
	}

	h.opMu.Lock()
	h.mu.Lock()
	old := h.byUser[userID]
	h.mu.Unlock()

	// 同一客户端重连（含宽限期内重连、服务端尚未发现旧连接失效）：平滑换连接，不打断在途 turn。
	if old != nil && hello.ClientID != "" && old.clientID == hello.ClientID && sameProfiles(old, userID, profiles) {
		var oldConn Conn
		h.mu.Lock()
		oldConn = old.conn
		wasOffline := old.conn == nil
		if old.id != "" {
			delete(h.conns, old.id)
		}
		if old.graceTimer != nil {
			old.graceTimer.Stop()
			old.graceTimer = nil
		}
		for requestID, waiter := range old.pending {
			select {
			case waiter <- nil:
			default:
			}
			delete(old.pending, requestID)
		}
		old.id = conn.ID()
		old.conn = conn
		old.clientID = hello.ClientID
		old.defaultAgent = AgentID(userID, defaultProfile)
		old.runnerEnabled = hello.Runner != nil && hello.Runner.Enabled
		old.twinAgent = ""
		if twinProfile != "" {
			old.twinAgent = AgentID(userID, twinProfile)
		}
		h.conns[old.id] = old
		h.mu.Unlock()
		for _, agent := range old.agents {
			agent.setConn(conn)
		}
		// 宽限期内已注销 agent，重连后重新挂回 Manager；快速重连时 agent 仍在册。
		if wasOffline && h.registrar != nil {
			for _, agent := range old.agents {
				h.registrar.RegisterRemoteAgent(agent)
			}
		}
		ack := buildHelloAck(userID, old)
		h.opMu.Unlock()
		if oldConn != nil {
			oldConn.Close()
		}
		return ack, nil
	}

	state := &connection{
		id:            conn.ID(),
		clientID:      hello.ClientID,
		userID:        userID,
		conn:          conn,
		agents:        make(map[string]*Agent, len(profiles)),
		defaultAgent:  AgentID(userID, defaultProfile),
		runnerEnabled: hello.Runner != nil && hello.Runner.Enabled,
		pending:       make(map[string]chan *protocol.Envelope),
	}
	if twinProfile != "" {
		state.twinAgent = AgentID(userID, twinProfile)
	}
	for _, profile := range profiles {
		id := AgentID(userID, profile.Profile)
		state.agents[id] = NewAgent(id, userID, profile, conn)
	}

	h.mu.Lock()
	h.byUser[userID] = state
	h.conns[state.id] = state
	var oldConn Conn
	if old != nil {
		oldConn = old.conn
		if old.id != "" {
			delete(h.conns, old.id)
		}
		if old.graceTimer != nil {
			old.graceTimer.Stop()
			old.graceTimer = nil
		}
	}
	h.mu.Unlock()

	// 先注销旧连接的 agent，再注册新连接的（同 profile 会得到相同 agentID）。
	if old != nil && old.id != state.id {
		h.detachState(old, errAgentReplaced)
	}
	for _, agent := range state.agents {
		if h.registrar != nil {
			h.registrar.RegisterRemoteAgent(agent)
		}
	}
	ack := buildHelloAck(userID, state)
	h.opMu.Unlock()

	if oldConn != nil {
		oldConn.Close()
	}
	return ack, nil
}

// sameProfiles 判断重连的 hello 与原连接的 profile 集合是否一致；变化时按新连接处理。
func sameProfiles(state *connection, userID string, profiles []protocol.AgentProfile) bool {
	if len(state.agents) != len(profiles) {
		return false
	}
	for _, profile := range profiles {
		if _, ok := state.agents[AgentID(userID, profile.Profile)]; !ok {
			return false
		}
	}
	return true
}

func buildHelloAck(userID string, state *connection) *protocol.HelloAck {
	ack := &protocol.HelloAck{UserID: userID, ViewerID: common.ViewerID(userID)}
	ids := make([]string, 0, len(state.agents))
	for id := range state.agents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		agent := state.agents[id]
		ack.Agents = append(ack.Agents, protocol.AgentBinding{
			Profile: agent.Profile(),
			AgentID: id,
			Tools:   agent.ToolDefinitions(),
		})
	}
	return ack
}

// Detach 连接断开时注销该连接上的全部 agent，在途 turn 进入宽限期等待本机重连。
func (h *Hub) Detach(connID string) {
	if h == nil || connID == "" {
		return
	}
	h.opMu.Lock()
	defer h.opMu.Unlock()
	h.mu.Lock()
	state := h.conns[connID]
	if state == nil {
		h.mu.Unlock()
		return
	}
	delete(h.conns, connID)
	for requestID, waiter := range state.pending {
		select {
		case waiter <- nil:
		default:
		}
		delete(state.pending, requestID)
	}
	state.conn = nil
	if state.graceTimer != nil {
		state.graceTimer.Stop()
	}
	state.graceTimer = time.AfterFunc(h.grace, func() { h.expire(state) })
	h.mu.Unlock()
	for _, agent := range state.agents {
		agent.setConn(nil)
	}
	// 离线期间不路由新对话，agent 先从 Manager 注销；宽限期内重连会重新注册。
	if h.registrar != nil {
		for id := range state.agents {
			h.registrar.UnregisterRemoteAgent(id)
		}
	}
}

// expire 宽限期过期仍未重连：结束在途 turn 并移除该用户的离线连接状态。
func (h *Hub) expire(state *connection) {
	h.opMu.Lock()
	defer h.opMu.Unlock()
	h.mu.Lock()
	if h.byUser[state.userID] != state || state.conn != nil {
		h.mu.Unlock()
		return
	}
	delete(h.byUser, state.userID)
	state.graceTimer = nil
	h.mu.Unlock()
	h.detachState(state, errAgentDisconnect)
}

// CloseAll 关闭全部本机连接（服务停止时调用）。
func (h *Hub) CloseAll() {
	if h == nil {
		return
	}
	h.opMu.Lock()
	h.mu.Lock()
	seen := make(map[*connection]struct{}, len(h.conns)+len(h.byUser))
	states := make([]*connection, 0, len(h.conns)+len(h.byUser))
	for _, state := range h.conns {
		if _, ok := seen[state]; !ok {
			seen[state] = struct{}{}
			states = append(states, state)
		}
	}
	for _, state := range h.byUser {
		if _, ok := seen[state]; !ok {
			seen[state] = struct{}{}
			states = append(states, state)
		}
		if state.graceTimer != nil {
			state.graceTimer.Stop()
			state.graceTimer = nil
		}
	}
	h.conns = make(map[string]*connection)
	h.byUser = make(map[string]*connection)
	h.mu.Unlock()
	for _, state := range states {
		h.detachState(state, errAgentDisconnect)
	}
	h.opMu.Unlock()
	for _, state := range states {
		if state.conn != nil {
			state.conn.Close()
		}
	}
}

// detachState 注销 state 上所有 agent 并结束在途 turn（调用方保证状态已从 Hub 移除）。
func (h *Hub) detachState(state *connection, reason error) {
	if state == nil {
		return
	}
	for id, agent := range state.agents {
		agent.disconnect(reason)
		if h.registrar != nil {
			h.registrar.UnregisterRemoteAgent(id)
		}
	}
}

// HandleFrame 分发本机上报的帧。
func (h *Hub) HandleFrame(connID string, env *protocol.Envelope) {
	if h == nil || env == nil {
		return
	}
	h.mu.Lock()
	state := h.conns[connID]
	h.mu.Unlock()
	if state == nil {
		return
	}

	switch env.Type {
	case protocol.TypeTurnEvent:
		if agent := state.agents[env.AgentID]; agent != nil {
			agent.onEvent(env)
		}
	case protocol.TypeTurnCompleted:
		if agent := state.agents[env.AgentID]; agent != nil {
			agent.onCompleted(env)
		}
	case protocol.TypeToolCall:
		if agent := state.agents[env.AgentID]; agent != nil {
			agent.onToolCall(env)
		}
	case protocol.TypeExecutorSessionsResult,
		protocol.TypeFilesListResult,
		protocol.TypeFilesStatResult,
		protocol.TypeFilesReadResult:
		h.deliver(state, env)
	case protocol.TypePing:
		reply := protocol.NewEnvelope(protocol.TypePong)
		reply.ReplyTo = env.ID
		var ping protocol.Ping
		_ = env.DecodeData(&ping)
		reply.WithData(&protocol.Pong{ClientTS: ping.TS, ServerTS: reply.TS})
		_ = h.send(state, reply)
	case protocol.TypePong:
		// 心跳应答，无需处理
	default:
		h.logger.Warn("remote agent unknown frame", "connID", connID, "type", env.Type)
	}
}

// send 在锁内快照连接后发送：Detach 会把 conn 置 nil，直接读字段会在断线瞬间空指针。
func (h *Hub) send(state *connection, env *protocol.Envelope) error {
	if state == nil || env == nil {
		return ErrNotConnected
	}
	h.mu.Lock()
	conn := state.conn
	h.mu.Unlock()
	if conn == nil {
		return ErrNotConnected
	}
	return conn.Send(env)
}

func (h *Hub) deliver(state *connection, env *protocol.Envelope) {
	h.mu.Lock()
	waiter := state.pending[env.ReplyTo]
	if waiter != nil {
		delete(state.pending, env.ReplyTo)
	}
	h.mu.Unlock()
	if waiter != nil {
		select {
		case waiter <- env:
		default:
		}
	}
}

// DefaultAgentID 返回该用户的本机默认 agent（普通对话本地优先使用）。
func (h *Hub) DefaultAgentID(userID string) string {
	state := h.connection(userID)
	if state == nil {
		return ""
	}
	return state.defaultAgent
}

// LocalAgentID 返回本机优先执行的 agent（数字分身委派也用它）：
// 连接在线即返回——配置了数字分身 profile 用它，否则用本机默认 profile；
// 与是否启用 runner 无关，runner 只决定能否由本机拉起数字分身页面。
func (h *Hub) LocalAgentID(userID string) string {
	state := h.connection(userID)
	if state == nil {
		return ""
	}
	if state.twinAgent != "" {
		return state.twinAgent
	}
	return state.defaultAgent
}

// RunnerAvailable 返回本机是否具备数字分身服务能力：连接在线、启用 runner、twin profile 存在。
func (h *Hub) RunnerAvailable(userID string) bool {
	state := h.connection(userID)
	return state != nil && state.runnerEnabled && state.twinAgent != ""
}

// OpenExecutor 让本机 runner 启动页面执行器（页面就绪由 ws.Server.WaitExecutor 等待）。
func (h *Hub) OpenExecutor(_ context.Context, userID, mode string) error {
	state := h.connection(userID)
	if state == nil {
		return ErrNotConnected
	}
	env := protocol.NewEnvelope(protocol.TypeExecutorOpen)
	env.WithData(&protocol.ExecutorOpen{Mode: mode, ViewerID: common.ViewerID(userID)})
	return h.send(state, env)
}

// CloseExecutor 让本机关闭页面执行器。
func (h *Hub) CloseExecutor(_ context.Context, userID, reason string) error {
	state := h.connection(userID)
	if state == nil {
		return ErrNotConnected
	}
	env := protocol.NewEnvelope(protocol.TypeExecutorClose)
	env.WithData(&protocol.ExecutorClose{Reason: reason})
	return h.send(state, env)
}

// ExecutorSessions 查询本机当前打开的页面执行器（恢复委派时复用已有页面）。
func (h *Hub) ExecutorSessions(ctx context.Context, userID string) ([]protocol.ExecutorSession, error) {
	h.mu.Lock()
	state := h.byUser[userID]
	if state == nil {
		h.mu.Unlock()
		return nil, ErrNotConnected
	}
	env := protocol.NewEnvelope(protocol.TypeExecutorSessions)
	waiter := make(chan *protocol.Envelope, 1)
	state.pending[env.ID] = waiter
	h.mu.Unlock()

	if err := h.send(state, env); err != nil {
		h.mu.Lock()
		delete(state.pending, env.ID)
		h.mu.Unlock()
		return nil, err
	}

	select {
	case resp := <-waiter:
		if resp == nil {
			return nil, ErrNotConnected
		}
		var data protocol.ExecutorSessionsResult
		if err := resp.DecodeData(&data); err != nil {
			return nil, fmt.Errorf("decode executor sessions: %w", err)
		}
		return data.Sessions, nil
	case <-ctx.Done():
		h.mu.Lock()
		delete(state.pending, env.ID)
		h.mu.Unlock()
		return nil, ctx.Err()
	}
}

// AgentFileCapable 判断指定用户的本机 agent 是否在线且支持工作区文件浏览。
func (h *Hub) AgentFileCapable(userID, agentID string) bool {
	if h == nil || userID == "" || agentID == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.byUser[userID]
	if state == nil || state.conn == nil {
		return false
	}
	agent := state.agents[agentID]
	return agent != nil && agent.supports(protocol.CapFiles)
}

// AgentFileList 通过本机 agent 列出工作区目录。
func (h *Hub) AgentFileList(ctx context.Context, userID, agentID, path string) ([]files.Root, []files.Entry, error) {
	var res protocol.FilesListResult
	if err := h.callFile(ctx, userID, agentID, protocol.TypeFilesList, &protocol.FilesListRequest{Path: path}, &res); err != nil {
		return nil, nil, err
	}
	if res.Error != nil {
		return res.Roots, nil, fileError(res.Error)
	}
	return res.Roots, res.Items, nil
}

// AgentFileStat 通过本机 agent 查询工作区路径元信息。
func (h *Hub) AgentFileStat(ctx context.Context, userID, agentID, path string) (files.Entry, error) {
	var res protocol.FilesStatResult
	if err := h.callFile(ctx, userID, agentID, protocol.TypeFilesStat, &protocol.FilesStatRequest{Path: path}, &res); err != nil {
		return files.Entry{}, err
	}
	if res.Error != nil {
		return files.Entry{}, fileError(res.Error)
	}
	if res.Entry == nil {
		return files.Entry{}, errors.New("remote agent 返回空文件元信息")
	}
	return *res.Entry, nil
}

// AgentFileRead 让本机 agent 读取文件并上传到服务端 filestore，返回元信息与 fileID。
func (h *Hub) AgentFileRead(ctx context.Context, userID, agentID, path string) (files.Entry, string, error) {
	var res protocol.FilesReadResult
	if err := h.callFile(ctx, userID, agentID, protocol.TypeFilesRead, &protocol.FilesReadRequest{Path: path}, &res); err != nil {
		return files.Entry{}, "", err
	}
	if res.Error != nil {
		return files.Entry{}, "", fileError(res.Error)
	}
	if res.Entry == nil {
		return files.Entry{}, "", errors.New("remote agent 返回空文件元信息")
	}
	return *res.Entry, res.FileID, nil
}

func (h *Hub) callFile(ctx context.Context, userID, agentID string, typ protocol.Type, req, out any) error {
	h.mu.Lock()
	state := h.byUser[userID]
	if state == nil || state.conn == nil {
		h.mu.Unlock()
		return ErrNotConnected
	}
	agent := state.agents[agentID]
	if agent == nil || !agent.supports(protocol.CapFiles) {
		h.mu.Unlock()
		return ErrNotConnected
	}
	env := protocol.NewEnvelope(typ)
	env.AgentID = agentID
	env.WithData(req)
	waiter := make(chan *protocol.Envelope, 1)
	state.pending[env.ID] = waiter
	h.mu.Unlock()

	if err := h.send(state, env); err != nil {
		h.mu.Lock()
		delete(state.pending, env.ID)
		h.mu.Unlock()
		return err
	}

	select {
	case resp := <-waiter:
		if resp == nil {
			return ErrNotConnected
		}
		return resp.DecodeData(out)
	case <-ctx.Done():
		h.mu.Lock()
		delete(state.pending, env.ID)
		h.mu.Unlock()
		return ctx.Err()
	}
}

func fileError(err *protocol.FileError) error {
	if err == nil {
		return nil
	}
	switch err.Code {
	case protocol.FileErrNotFound:
		return files.ErrNotFound
	case protocol.FileErrOutOfScope:
		return files.ErrOutOfScope
	case protocol.FileErrNotAbsolute:
		return files.ErrNotAbsolute
	case protocol.FileErrIsDirectory:
		return files.ErrIsDir
	case protocol.FileErrNotDirectory:
		return files.ErrNotDir
	case protocol.FileErrTooLarge:
		return files.ErrTooLarge
	case protocol.FileErrRootProtected:
		return files.ErrRootProtected
	}
	if err.Message != "" {
		return errors.New(err.Message)
	}
	return errors.New("remote agent 文件操作失败")
}

func (h *Hub) connection(userID string) *connection {
	if h == nil || userID == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.byUser[userID]
	if state == nil || state.conn == nil {
		return nil
	}
	return state
}

// normalizeHello 校验 hello 并返回规范化后的 profile、默认 profile 与数字分身 profile。
func normalizeHello(hello *protocol.Hello) ([]protocol.AgentProfile, string, string, error) {
	if hello == nil {
		return nil, "", "", errors.New("remote hello is nil")
	}
	if hello.Version != protocol.Version {
		return nil, "", "", fmt.Errorf("unsupported remote protocol version %d", hello.Version)
	}
	if len(hello.Agents) == 0 {
		return nil, "", "", errors.New("remote hello agents is empty")
	}
	seen := make(map[string]struct{}, len(hello.Agents))
	profiles := make([]protocol.AgentProfile, 0, len(hello.Agents))
	defaultProfile := ""
	for _, profile := range hello.Agents {
		profile.Profile = strings.TrimSpace(profile.Profile)
		if !validProfile(profile.Profile) {
			return nil, "", "", fmt.Errorf("invalid profile %q", profile.Profile)
		}
		if _, dup := seen[profile.Profile]; dup {
			return nil, "", "", fmt.Errorf("duplicate profile %q", profile.Profile)
		}
		seen[profile.Profile] = struct{}{}
		if strings.TrimSpace(profile.Name) == "" {
			profile.Name = profile.Profile
		}
		if len(profile.Capabilities) == 0 {
			profile.Capabilities = defaultCapabilities()
		}
		profiles = append(profiles, profile)
		if profile.Default && defaultProfile == "" {
			defaultProfile = profile.Profile
		}
	}
	if defaultProfile == "" {
		defaultProfile = profiles[0].Profile
	}

	twinProfile := ""
	if hello.Runner != nil && hello.Runner.Enabled {
		twinProfile = strings.TrimSpace(hello.Runner.TwinProfile)
		if twinProfile == "" {
			twinProfile = defaultProfile
		}
		if _, ok := seen[twinProfile]; !ok {
			return nil, "", "", fmt.Errorf("runner twinProfile %q not found", twinProfile)
		}
	}
	return profiles, defaultProfile, twinProfile, nil
}

func defaultCapabilities() []string {
	return []string{
		protocol.CapTurn,
		protocol.CapSteer,
		protocol.CapCancel,
		protocol.CapApproval,
		protocol.CapUserInput,
		protocol.CapTool,
	}
}

// validProfile profile 只允许字母、数字、下划线和短横线，避免和 AgentID 的冒号分隔冲突。
func validProfile(profile string) bool {
	if profile == "" || len(profile) > 32 {
		return false
	}
	for _, ch := range profile {
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', ch == '_', ch == '-':
		default:
			return false
		}
	}
	return true
}
