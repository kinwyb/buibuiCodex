// Package remote 实现本机 agent 的服务端适配：把一条反向连接上的本地 profile
// 包装成 common.IAgent，注册进 agents.Manager，与 codex.Agent 走同一套调度与事件链路。
package remote

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

var (
	errAgentStopped    = errors.New("remote agent stopped")
	errAgentDisconnect = errors.New("remote agent disconnected")
)

// Conn 是本机 agent 连接的最小发送接口，由 ws 层实现。
type Conn interface {
	ID() string
	Send(env *protocol.Envelope) error
	Close()
}

// activeTurn 一轮正在本机执行的对话。
type activeTurn struct {
	reqID     string
	sessionID string
	ctx       context.Context
	cancel    context.CancelFunc
	state     *common.AgentMessage
	done      chan error
	once      sync.Once
	lastSeq   int64 // 已应用的最大出站帧序号，重连重投时用于去重
}

// acceptSeq 只接受紧接的下一帧（seq<=0 视为未携带序号的兼容帧），重复或乱序帧丢弃等本机重投。
func (t *activeTurn) acceptSeq(seq int64) bool {
	if seq <= 0 {
		return true
	}
	if seq != t.lastSeq+1 {
		return false
	}
	t.lastSeq = seq
	return true
}

// Agent 是一条本机连接上的一个 agent profile，实现 common.IAgent。
//
// 并发模型：同一连接上允许多个 profile / 会话并行（Manager 按会话串行、跨会话并发），
// 内部按 reqID、sessionID、审批/提问请求 ID 三张表路由，全部在 mu 保护下维护。
type Agent struct {
	id      string
	userID  string
	profile protocol.AgentProfile
	conn    Conn

	mu        sync.Mutex
	closed    bool
	turns     map[string]*activeTurn // reqID -> turn
	sessions  map[string]string      // sessionID -> reqID
	approvals map[string]*activeTurn // approvalID -> turn
	inputs    map[string]*activeTurn // user_input requestID -> turn
	aborted   map[string]struct{}    // 已回复过 turn.abort 的 reqID，避免重投帧反复回帧

	toolsMu sync.RWMutex
	tools   *tools.Registry

	rawMu      sync.RWMutex
	rawHandler common.RawEventHandler
}

var _ common.IAgent = (*Agent)(nil)
var _ common.AgentInfoProvider = (*Agent)(nil)

// NewAgent 创建本机 agent 实例。
func NewAgent(id, userID string, profile protocol.AgentProfile, conn Conn) *Agent {
	return &Agent{
		id:        id,
		userID:    userID,
		profile:   profile,
		conn:      conn,
		turns:     make(map[string]*activeTurn),
		sessions:  make(map[string]string),
		approvals: make(map[string]*activeTurn),
		inputs:    make(map[string]*activeTurn),
		aborted:   make(map[string]struct{}),
		tools:     tools.NewRegistry(),
	}
}

// setConn 断线重连时把连接切到新 socket（在途 turn 保持不变）。
func (a *Agent) setConn(conn Conn) {
	a.mu.Lock()
	if !a.closed {
		a.conn = conn
	}
	a.mu.Unlock()
}

// Profile 返回该 agent 对应的本机 profile 标识。
func (a *Agent) Profile() string { return a.profile.Profile }

// AgentID 返回服务端分配的 agentID（local:<userID>:<profile>）。
func (a *Agent) AgentID() string { return a.id }

// Info 返回 agent 展示信息；Owner 为该连接所属用户，只允许本人选用。
func (a *Agent) Info() common.AgentInfo {
	desc := a.profile.Description
	if desc == "" {
		desc = a.profile.Name
	}
	return common.AgentInfo{ID: a.id, Description: desc, Kind: "local", Owner: a.userID}
}

// Init 本机 agent 没有本地进程需要启动。
func (a *Agent) Init() error { return nil }

// Skills 返回握手时本机上报的技能。
func (a *Agent) Skills(context.Context) ([]messages.Skill, error) {
	return append([]messages.Skill(nil), a.profile.Skills...), nil
}

// SetRawEventHandler 注册原始协议事件回调；本机协议不产生原始事件，保留实现以对齐 IAgent。
func (a *Agent) SetRawEventHandler(handler common.RawEventHandler) {
	a.rawMu.Lock()
	a.rawHandler = handler
	a.rawMu.Unlock()
}

// RegisterTool 注册服务端暴露给本机 agent 的动态工具。
func (a *Agent) RegisterTool(namespace, desc string, ts ...tools.Tool) {
	a.toolsMu.Lock()
	defer a.toolsMu.Unlock()
	if a.tools == nil {
		a.tools = tools.NewRegistry()
	}
	a.tools.Register(namespace, desc, ts...)
}

// RegisterToolGroup 注册整组动态工具。
func (a *Agent) RegisterToolGroup(group *tools.ToolGroup) {
	a.toolsMu.Lock()
	defer a.toolsMu.Unlock()
	if a.tools == nil {
		a.tools = tools.NewRegistry()
	}
	a.tools.RegisterGroup(group)
}

// ToolDefinitions 导出工具定义，随 hello.ack 下发给本机。
func (a *Agent) ToolDefinitions() []protocol.ToolDefinition {
	a.toolsMu.RLock()
	registry := a.tools
	a.toolsMu.RUnlock()
	if registry == nil {
		return nil
	}
	var out []protocol.ToolDefinition
	for _, group := range registry.Groups() {
		for _, t := range group.Tools {
			out = append(out, protocol.ToolDefinition{
				Namespace:     group.Namespace,
				NamespaceDesc: group.Desc,
				Name:          t.Name(),
				Description:   t.Description(),
				Input:         t.Parameters(),
			})
		}
	}
	return out
}

func (a *Agent) supports(capability string) bool {
	if len(a.profile.Capabilities) == 0 {
		return true
	}
	for _, c := range a.profile.Capabilities {
		if c == capability {
			return true
		}
	}
	return false
}

func (a *Agent) send(env *protocol.Envelope) error {
	if env == nil {
		return nil
	}
	a.mu.Lock()
	closed := a.closed
	conn := a.conn
	a.mu.Unlock()
	if closed {
		return errAgentStopped
	}
	if conn == nil {
		return errAgentDisconnect
	}
	return conn.Send(env)
}

// Prompt 在本机执行一轮对话：下发 turn.start，等待 turn.completed。
func (a *Agent) Prompt(ctx context.Context, state *common.AgentMessage) error {
	if state == nil || state.Input == nil {
		return errors.New("agent message is nil")
	}
	turnCtx, cancelTurn := context.WithCancel(ctx)
	turn := &activeTurn{
		reqID:     state.ReqID,
		sessionID: state.SessionID,
		ctx:       turnCtx,
		cancel:    cancelTurn,
		state:     state,
		done:      make(chan error, 1),
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return errAgentStopped
	}
	if _, running := a.sessions[turn.sessionID]; running {
		a.mu.Unlock()
		return fmt.Errorf("remote agent session %s is already running", turn.sessionID)
	}
	a.turns[turn.reqID] = turn
	a.sessions[turn.sessionID] = turn.reqID
	a.mu.Unlock()
	defer func() {
		cancelTurn()
		a.removeTurn(turn)
	}()

	meta := state.Input.Metadata.Clone()
	env := protocol.NewEnvelope(protocol.TypeTurnStart)
	env.AgentID = a.id
	env.ReqID = state.ReqID
	env.WithData(&protocol.TurnStart{
		SessionID: state.SessionID,
		ThreadID:  state.Input.ThreadID(),
		Content:   state.Input.Content,
		Media:     mediaRefs(state.Input.Media),
		Skills:    skillNames(state.Input.Skills),
		Metadata:  meta,
	})
	if err := a.send(env); err != nil {
		return err
	}

	select {
	case err := <-turn.done:
		return err
	case <-ctx.Done():
		// 上下文取消（服务关闭 / 外部取消）时尽力通知本机停止本轮，不等待回执。
		_ = a.sendCancel(turn)
		return ctx.Err()
	}
}

// Approve 回传审批决定；requestID 来自审批事件上的 Message.ApprovalID。
// RequestBelongsTo 判断挂起的审批/提问请求是否属于指定会话。
func (a *Agent) RequestBelongsTo(requestID any, sessionID string) bool {
	key := fmt.Sprint(requestID)
	a.mu.Lock()
	defer a.mu.Unlock()
	if turn := a.approvals[key]; turn != nil {
		return turn.sessionID == sessionID
	}
	if turn := a.inputs[key]; turn != nil {
		return turn.sessionID == sessionID
	}
	return false
}

func (a *Agent) Approve(approvalID any, approve messages.ApprovalDecision) error {
	if !a.supports(protocol.CapApproval) {
		return errors.New("remote agent does not support approval")
	}
	key := fmt.Sprint(approvalID)
	a.mu.Lock()
	turn := a.approvals[key]
	delete(a.approvals, key)
	a.mu.Unlock()
	if turn == nil {
		return fmt.Errorf("approval request %s not found", key)
	}
	env := protocol.NewEnvelope(protocol.TypeApprovalRespond)
	env.AgentID = a.id
	env.ReqID = turn.reqID
	env.WithData(&protocol.ApprovalRespond{RequestID: key, Decision: string(approve)})
	return a.send(env)
}

// AnswerUserInput 回传结构化提问作答；answers 为空表示跳过。
func (a *Agent) AnswerUserInput(requestID any, answers map[string][]string) error {
	if !a.supports(protocol.CapUserInput) {
		return errors.New("remote agent does not support user input")
	}
	key := fmt.Sprint(requestID)
	a.mu.Lock()
	turn := a.inputs[key]
	delete(a.inputs, key)
	a.mu.Unlock()
	if turn == nil {
		return fmt.Errorf("user input request %s not found", key)
	}
	env := protocol.NewEnvelope(protocol.TypeUserInputRespond)
	env.AgentID = a.id
	env.ReqID = turn.reqID
	env.WithData(&protocol.UserInputRespond{RequestID: key, Answers: answers})
	return a.send(env)
}

// Steer 向运行中的 turn 追加输入。
func (a *Agent) Steer(_ context.Context, state *common.AgentMessage) error {
	if state == nil || state.Input == nil {
		return errors.New("agent message is nil")
	}
	if !a.supports(protocol.CapSteer) {
		return errors.New("remote agent does not support steer")
	}
	turn := a.turnBySession(state.SessionID)
	if turn == nil {
		return fmt.Errorf("no running turn for session %s", state.SessionID)
	}
	env := protocol.NewEnvelope(protocol.TypeTurnSteer)
	env.AgentID = a.id
	env.ReqID = turn.reqID
	env.WithData(&protocol.TurnSteer{Content: state.Input.Content})
	return a.send(env)
}

// Cancel 取消指定会话当前运行的 turn；没有运行中的 turn 时返回 nil（对齐 codex.Agent）。
func (a *Agent) Cancel(_ context.Context, sessionID string) error {
	if !a.supports(protocol.CapCancel) {
		return errors.New("remote agent does not support cancel")
	}
	turn := a.turnBySession(sessionID)
	if turn == nil {
		return nil
	}
	return a.sendCancel(turn)
}

// Stop 停止 agent：结束所有在途 turn，并拒绝后续发送。
func (a *Agent) Stop() error {
	a.failAll(errAgentStopped)
	return nil
}

// disconnect 连接断开（或被同用户新连接替换）时调用：立即让在途 turn 以错误收尾。
func (a *Agent) disconnect(err error) {
	if err == nil {
		err = errAgentDisconnect
	}
	a.failAll(err)
}

func (a *Agent) failAll(err error) {
	a.mu.Lock()
	a.closed = true
	turns := make([]*activeTurn, 0, len(a.turns))
	for _, turn := range a.turns {
		turns = append(turns, turn)
	}
	a.turns = make(map[string]*activeTurn)
	a.sessions = make(map[string]string)
	a.approvals = make(map[string]*activeTurn)
	a.inputs = make(map[string]*activeTurn)
	a.mu.Unlock()
	for _, turn := range turns {
		turn.finish(err)
	}
}

func (a *Agent) sendCancel(turn *activeTurn) error {
	env := protocol.NewEnvelope(protocol.TypeTurnCancel)
	env.AgentID = a.id
	env.ReqID = turn.reqID
	return a.send(env)
}

func (a *Agent) removeTurn(turn *activeTurn) {
	if turn == nil {
		return
	}
	a.mu.Lock()
	if a.turns[turn.reqID] == turn {
		delete(a.turns, turn.reqID)
	}
	if a.sessions[turn.sessionID] == turn.reqID {
		delete(a.sessions, turn.sessionID)
	}
	for key, pending := range a.approvals {
		if pending == turn {
			delete(a.approvals, key)
		}
	}
	for key, pending := range a.inputs {
		if pending == turn {
			delete(a.inputs, key)
		}
	}
	a.mu.Unlock()
}

func (a *Agent) turnByReq(reqID string) *activeTurn {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.turns[reqID]
}

func (a *Agent) turnBySession(sessionID string) *activeTurn {
	a.mu.Lock()
	defer a.mu.Unlock()
	reqID, ok := a.sessions[sessionID]
	if !ok {
		return nil
	}
	return a.turns[reqID]
}

func (t *activeTurn) finish(err error) {
	t.once.Do(func() {
		t.done <- err
		close(t.done)
	})
}

// onEvent 处理本机上报的归一化事件：Sender/ReqID/Delegation 一律以服务端本轮状态为准，
// 本机只能补充事件类型、消息体、用量与 metadata（如 thread_id）。
func (a *Agent) onEvent(env *protocol.Envelope) {
	turn := a.turnByReq(env.ReqID)
	if turn == nil {
		a.abortUnknownTurn(env)
		return
	}
	var data protocol.TurnEvent
	if err := env.DecodeData(&data); err != nil || data.Event == nil {
		return
	}
	if !turn.acceptSeq(env.Seq) {
		return
	}
	in := data.Event
	ev := turn.state.BuildEvent()
	if in.EventID != "" {
		ev.EventID = in.EventID
	}
	ev.Type = in.Type
	ev.Message = in.Message
	ev.Usage = in.Usage
	if in.Metadata != nil {
		if ev.Metadata == nil {
			ev.Metadata = messages.NewMetaData()
		}
		for key, value := range in.Metadata.Map() {
			ev.Metadata.SetValue(key, value)
		}
	}
	a.trackRequest(turn, ev)
	if turn.state.EventHandler != nil {
		turn.state.EventHandler(ev)
	}
}

// trackRequest 记录本轮挂起的审批/提问 ID，供 Approve / AnswerUserInput 路由。
func (a *Agent) trackRequest(turn *activeTurn, ev *messages.Event) {
	if ev == nil || ev.Message == nil {
		return
	}
	switch ev.Type {
	case messages.EventApproval:
		if ev.Message.ApprovalID == nil {
			return
		}
		key := fmt.Sprint(ev.Message.ApprovalID)
		a.mu.Lock()
		a.approvals[key] = turn
		a.mu.Unlock()
	case messages.EventUserInput:
		if ev.Message.UserInput == nil || ev.Message.UserInput.ID == nil {
			return
		}
		key := fmt.Sprint(ev.Message.UserInput.ID)
		a.mu.Lock()
		a.inputs[key] = turn
		a.mu.Unlock()
	}
}

// onCompleted 处理本机本轮结束。
func (a *Agent) onCompleted(env *protocol.Envelope) {
	turn := a.turnByReq(env.ReqID)
	if turn == nil {
		a.abortUnknownTurn(env)
		return
	}
	if !turn.acceptSeq(env.Seq) {
		return
	}
	var data protocol.TurnCompleted
	if err := env.DecodeData(&data); err != nil {
		a.removeTurn(turn)
		turn.finish(err)
		a.sendTurnAck(env.ReqID)
		return
	}
	var err error
	if data.Error != "" {
		err = errors.New(data.Error)
	}
	a.removeTurn(turn)
	turn.finish(err)
	a.sendTurnAck(env.ReqID)
}

// sendTurnAck 确认本轮已收尾，本机据此释放该轮 outbox。
func (a *Agent) sendTurnAck(reqID string) {
	env := protocol.NewEnvelope(protocol.TypeTurnAck)
	env.AgentID = a.id
	env.ReqID = reqID
	_ = a.send(env)
}

// abortUnknownTurn 收到服务端已不存在的 reqID（宽限期过期或服务重启）时回 turn.abort，
// 让本机停止继续执行并丢弃该轮 outbox。
func (a *Agent) abortUnknownTurn(env *protocol.Envelope) {
	if env == nil || env.ReqID == "" {
		return
	}
	a.mu.Lock()
	if _, seen := a.aborted[env.ReqID]; seen {
		a.mu.Unlock()
		return
	}
	a.aborted[env.ReqID] = struct{}{}
	a.mu.Unlock()
	reply := protocol.NewEnvelope(protocol.TypeTurnAbort)
	reply.AgentID = a.id
	reply.ReqID = env.ReqID
	reply.WithData(&protocol.TurnAbort{Reason: "turn not found"})
	_ = a.send(reply)
}

// onToolCall 执行本机发起的反向工具调用，并把结果回传。
func (a *Agent) onToolCall(env *protocol.Envelope) {
	var call protocol.ToolCall
	if err := env.DecodeData(&call); err != nil {
		a.replyToolResult(env, call.CallID, "", fmt.Errorf("decode tool call: %w", err))
		return
	}
	turn := a.turnByReq(env.ReqID)
	if turn == nil {
		a.replyToolResult(env, call.CallID, "", errors.New("no running turn for tool call"))
		return
	}
	go func() {
		result, err := a.executeTool(turn, call)
		a.replyToolResult(env, call.CallID, result, err)
	}()
}

func (a *Agent) executeTool(turn *activeTurn, call protocol.ToolCall) (string, error) {
	tool, ok := a.findTool(call.Name)
	if !ok {
		return "", fmt.Errorf("tool %s not found", call.Name)
	}
	ctx := turn.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return tool.Execute(ctx, turn.state, call.Args)
}

func (a *Agent) findTool(name string) (tools.Tool, bool) {
	a.toolsMu.RLock()
	registry := a.tools
	a.toolsMu.RUnlock()
	if registry == nil {
		return nil, false
	}
	for _, group := range registry.Groups() {
		for _, t := range group.Tools {
			if t.Name() == name {
				return t, true
			}
		}
	}
	return nil, false
}

func (a *Agent) replyToolResult(req *protocol.Envelope, callID, result string, err error) {
	env := protocol.NewEnvelope(protocol.TypeToolResult)
	env.AgentID = a.id
	if req != nil {
		env.ReqID = req.ReqID
		env.ReplyTo = req.ID
	}
	data := &protocol.ToolResult{CallID: callID, Result: result}
	if err != nil {
		data.Error = err.Error()
	}
	env.WithData(data)
	_ = a.send(env)
}

func mediaRefs(media []messages.Media) []protocol.MediaRef {
	out := make([]protocol.MediaRef, 0, len(media))
	for _, item := range media {
		ref := protocol.MediaRef{Type: item.Type, Mime: item.MimeType}
		if item.Metadata != nil {
			ref.FileID = item.Metadata.GetString("fileID")
			ref.Name = item.Metadata.FileName()
			ref.Size = int64(item.Metadata.GetInt("size"))
		}
		if ref.FileID == "" {
			continue
		}
		out = append(out, ref)
	}
	return out
}

func skillNames(skills []messages.Skill) []string {
	if len(skills) == 0 {
		return nil
	}
	out := make([]string, 0, len(skills))
	for _, skill := range skills {
		if skill.Name != "" {
			out = append(out, skill.Name)
		}
	}
	return out
}
