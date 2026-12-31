package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

const (
	defaultWorkers        = 5
	defaultMaxBurstPerKey = 10
	// defaultInputWorkers 入站处理并发度：入站处理多数是策略判断与入队，
	// 但数字分身委派可能要等待执行器上线十几秒，不能用一个协程串起所有会话。
	defaultInputWorkers = 8
)

// Manager 是 agent 的上层编排器。
//
// 它只负责核心编排：
//   - 注册/查询 agent，转发 Skills 请求；
//   - 订阅总线入站消息，按会话串行调度（不同会话并发）；
//   - 解析目标 agent，调用 Agent.Prompt，把事件发布回总线；
//   - 按会话路由 Cancel / Approve / AnswerUserInput / Steer。
//
// 会话存储（sessionDB）、历史注入（history）、事件补充等具体逻辑不在 Manager 内，
// 而是通过 Extension 窗口挂载，见 extension.go。
type Manager struct {
	bus    *common.MessageBus
	logger *slog.Logger

	mu           sync.RWMutex
	agents       map[string]common.IAgent
	defaultAgent common.IAgent
	// userDefaultAgent 用户级默认 agent 解析（如本机默认 profile）；返回空串回退 defaultAgent。
	userDefaultAgent func(userID string) string
	exts             []Extension

	runMu        sync.RWMutex
	running      map[string]*turnRun    // sessionID -> 正在运行的轮次
	pending      map[string]int         // sessionID -> 排队中的消息数
	sessionTurns map[string]trackedTurn // sessionID -> 恢复续跑等非 Worker 入口登记的 turn

	pathMapperMu sync.RWMutex
	pathMappers  map[string]*files.PathMapper // agentID -> 工作区路径映射

	lifeMu   sync.Mutex
	started  bool
	stopping atomic.Bool
	ctx      context.Context
	cancel   context.CancelFunc
	sub      common.InputMessageSubscriber
	worker   *common.Worker[*common.AgentMessage]
	// inputWorker 入站处理：按会话串行、跨会话并行，消费协程只负责分发。
	inputWorker *common.Worker[*messages.InputMessage]
	wg          sync.WaitGroup

	cancelMu      sync.Mutex
	cancelPending map[string]struct{}
	cancelNotify  chan struct{}
	workers       int
	maxBurst      int
	workerLimits  common.WorkerLimits
}

// turnRun 是一轮正在处理的会话上下文。
type turnRun struct {
	state *common.AgentMessage
	agent common.IAgent
	seq   atomic.Int64
}

// trackedTurn 是非 Worker 入口（恢复续跑、未知 turn）登记的会话当前处理上下文。
type trackedTurn struct {
	agent     common.IAgent
	threadKey string
}

// Option 是 Manager 的构造选项。
type Option func(*Manager)

// WithLogger 指定 Manager 日志器。
func WithLogger(logger *slog.Logger) Option {
	return func(m *Manager) {
		if logger != nil {
			m.logger = logger
		}
	}
}

// WithWorkers 设置并发处理的会话数（Worker 线程数），<=0 时取默认值。
func WithWorkers(n int) Option {
	return func(m *Manager) {
		if n > 0 {
			m.workers = n
		}
	}
}

// WithMaxBurstPerKey 设置同一会话连续处理的条数上限，<=0 时取默认值。
func WithMaxBurstPerKey(n int) Option {
	return func(m *Manager) {
		if n > 0 {
			m.maxBurst = n
		}
	}
}

// WithWorkerLimits 设置 Worker 的排队上限；零值表示不限制（默认）。
// 对齐旧 sessionSequence 的限流时使用 {MaxPendingPerKey: 32, MaxPendingTotal: 1024}。
func WithWorkerLimits(limits common.WorkerLimits) Option {
	return func(m *Manager) {
		m.workerLimits = limits
	}
}

// WithExtension 注册扩展窗口，多个扩展按注册顺序调用。
func WithExtension(ext ...Extension) Option {
	return func(m *Manager) {
		m.RegisterExtension(ext...)
	}
}

// NewManager 创建 agent 管理器。
func NewManager(bus *common.MessageBus, opts ...Option) *Manager {
	m := &Manager{
		bus:           bus,
		logger:        slog.Default(),
		agents:        make(map[string]common.IAgent),
		running:       make(map[string]*turnRun),
		pending:       make(map[string]int),
		sessionTurns:  make(map[string]trackedTurn),
		pathMappers:   make(map[string]*files.PathMapper),
		cancelPending: make(map[string]struct{}),
		cancelNotify:  make(chan struct{}, 1),
		workers:       defaultWorkers,
		maxBurst:      defaultMaxBurstPerKey,
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// RegisterAgent 注册 agent。同一个 AgentID 重复注册会覆盖之前的实例。
func (m *Manager) RegisterAgent(agent common.IAgent, isDefault bool) {
	if agent == nil {
		return
	}
	m.mu.Lock()
	m.agents[agent.AgentID()] = agent
	if isDefault {
		m.defaultAgent = agent
	}
	m.mu.Unlock()
	agent.SetRawEventHandler(m.RecordRawEvent)
	if setter, ok := agent.(common.UnknownTurnStateResolverSetter); ok {
		setter.SetUnknownTurnStateResolver(func(turnID, runTurnID string) *common.AgentMessage {
			return m.resolveUnknownTurnState(agent, turnID, runTurnID)
		})
	}
}

// UnregisterAgent 注销 agent（用于本机 agent 断开连接）。
//
// 只有不在执行中的 agent 才应注销：调用方先让 Agent.Stop/Disconnect 结束在途轮次。
func (m *Manager) UnregisterAgent(agentID string) {
	if agentID == "" {
		return
	}
	m.mu.Lock()
	if m.defaultAgent != nil && m.defaultAgent.AgentID() == agentID {
		m.defaultAgent = nil
	}
	delete(m.agents, agentID)
	m.mu.Unlock()
}

// SetUserDefaultAgentResolver 注入用户级默认 agent 解析：普通对话未显式指定 agent 时，
// 先取用户自己的默认 agent（如本机默认 profile），没有则回退全局默认。
func (m *Manager) SetUserDefaultAgentResolver(fn func(userID string) string) {
	m.mu.Lock()
	m.userDefaultAgent = fn
	m.mu.Unlock()
}

// ListAgentsFor 列出指定用户可见的 agent：服务端共享 agent + 归属该用户的动态 agent。
func (m *Manager) ListAgentsFor(userID string) []common.AgentInfo {
	m.mu.RLock()
	out := make([]common.AgentInfo, 0, len(m.agents))
	for _, agent := range m.agents {
		info := agentInfoOf(agent)
		if info.Owner != "" && info.Owner != userID {
			continue
		}
		out = append(out, info)
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// DefaultAgentFor 返回某用户未显式指定 agent 时的默认 agent ID。
func (m *Manager) DefaultAgentFor(userID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if userID != "" && m.userDefaultAgent != nil {
		if id := m.userDefaultAgent(userID); id != "" {
			if agent, ok := m.agents[id]; ok && agentUsableBy(agent, userID) {
				return id
			}
		}
	}
	if m.defaultAgent != nil {
		return m.defaultAgent.AgentID()
	}
	return ""
}

// agentInfoOf 读取 agent 的展示信息；未实现 AgentInfoProvider 的按 ID 兜底。
func agentInfoOf(agent common.IAgent) common.AgentInfo {
	if provider, ok := agent.(common.AgentInfoProvider); ok {
		return provider.Info()
	}
	return common.AgentInfo{ID: agent.AgentID()}
}

// agentUsableBy 校验动态 agent 的归属：共享 agent（Owner 为空）所有人可用，
// 本机等动态 agent 只允许 Owner 本人使用。
func agentUsableBy(agent common.IAgent, userID string) bool {
	if agent == nil {
		return false
	}
	owner := agentInfoOf(agent).Owner
	return owner == "" || owner == userID
}

// resolveUnknownTurnState 让扩展从历史记录重建未知 turn 的消息状态，并接上统一事件出口。
func (m *Manager) resolveUnknownTurnState(agent common.IAgent, turnID, runTurnID string) *common.AgentMessage {
	var state *common.AgentMessage
	for _, ext := range m.extensions() {
		provider, ok := ext.(UnknownTurnStateProvider)
		if !ok {
			continue
		}
		if state = provider.ResolveUnknownTurnState(turnID, runTurnID); state != nil {
			break
		}
	}
	if state == nil {
		return nil
	}
	if state.Input != nil && agent != nil {
		state.Input.AgentName = agent.AgentID()
	}
	// 未知 turn 不在运行态，审批/提问/取消仍要按发起它的 agent 路由。
	if agent != nil && state.SessionID != "" {
		m.TrackSessionTurn(state.SessionID, agent, messages.ThreadKey(state.SessionID, state.Input))
	}
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	var seq atomic.Int64
	state.EventHandler = func(event *messages.Event) {
		if event == nil {
			return
		}
		if event.Type != "" {
			event.ChunkIndex = int(seq.Add(1))
		}
		m.EmitEvent(ctx, state, agent, event)
	}
	return state
}

// RecordRawEvent 把 agent 的原始协议事件分发给实现 RawEventRecorder 的扩展。
// 这条链路只用于原始事件落库，不发布到总线。
func (m *Manager) RecordRawEvent(event *common.RawEvent) {
	if m == nil || event == nil {
		return
	}
	for _, ext := range m.extensions() {
		if rec, ok := ext.(RawEventRecorder); ok {
			rec.RecordRawEvent(event)
		}
	}
}

// GetAgent 获取指定 agent。
func (m *Manager) GetAgent(agentID string) (common.IAgent, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	agent, ok := m.agents[agentID]
	return agent, ok
}

// DefaultAgent 获取默认 agent。
func (m *Manager) DefaultAgent() common.IAgent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.defaultAgent
}

// Agents 返回已注册的 agent 实例（供恢复等扩展使用）。
func (m *Manager) Agents() []common.IAgent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]common.IAgent, 0, len(m.agents))
	for _, agent := range m.agents {
		out = append(out, agent)
	}
	return out
}

// ListAgents 列出所有 agent ID。
func (m *Manager) ListAgents() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.agents))
	for id := range m.agents {
		ids = append(ids, id)
	}
	return ids
}

// AgentSkills 返回指定 agent 实际加载的技能。
func (m *Manager) AgentSkills(ctx context.Context, agentID string) ([]messages.Skill, error) {
	agent, ok := m.GetAgent(agentID)
	if !ok {
		return nil, fmt.Errorf("agent '%s' not found", agentID)
	}
	return agent.Skills(ctx)
}

// SetPathMapper 设置指定 agent 的容器/宿主机路径映射。
// Manager 在 Prompt 前把入站媒体路径转成容器路径，在事件发布前把出站媒体路径转回宿主机路径。
func (m *Manager) SetPathMapper(agentID string, mapper *files.PathMapper) {
	if agentID == "" {
		return
	}
	m.pathMapperMu.Lock()
	if m.pathMappers == nil {
		m.pathMappers = make(map[string]*files.PathMapper)
	}
	m.pathMappers[agentID] = mapper
	m.pathMapperMu.Unlock()
}

func (m *Manager) pathMapper(agentID string) *files.PathMapper {
	m.pathMapperMu.RLock()
	defer m.pathMapperMu.RUnlock()
	return m.pathMappers[agentID]
}

// RegisterExtension 注册扩展窗口，多个扩展按注册顺序调用。
func (m *Manager) RegisterExtension(ext ...Extension) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range ext {
		if e != nil {
			m.exts = append(m.exts, e)
		}
	}
}

// SessionStatus 返回会话当前的运行与排队状态快照。
type SessionStatus struct {
	SessionID string
	Running   bool
	ReqID     string
	Pending   int
}

// Busy 表示会话正在运行或仍有待处理消息。
func (s SessionStatus) Busy() bool {
	return s.Running || s.Pending > 0
}

// SessionStatus 返回指定 sessionID 当前的运行与排队状态。
func (m *Manager) SessionStatus(sessionID string) SessionStatus {
	status := SessionStatus{SessionID: sessionID}
	m.runMu.RLock()
	if run := m.running[sessionID]; run != nil {
		status.Running = true
		status.ReqID = run.state.ReqID
	}
	status.Pending = m.pending[sessionID]
	m.runMu.RUnlock()
	return status
}

// IsSessionRunning 返回指定 sessionID 当前是否正在执行。
func (m *Manager) IsSessionRunning(sessionID string) bool {
	return m.SessionStatus(sessionID).Running
}

// Start 订阅入站消息并启动调度。
func (m *Manager) Start(ctx context.Context) error {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	if m.started {
		return errors.New("manager already started")
	}
	if m.bus == nil {
		return errors.New("message bus is required")
	}
	// 先建立运行上下文：agent 初始化期间就可能收到协议事件，未知 turn 处理器需要它。
	m.ctx, m.cancel = context.WithCancel(ctx)
	// 先初始化所有 agent，确保后续恢复扫描/对账一定能拿到 app-server 客户端。
	for id, agent := range m.snapshotAgents() {
		if err := agent.Init(); err != nil {
			m.cancel()
			return fmt.Errorf("init agent %s: %w", id, err)
		}
	}
	sub, err := m.bus.SubInputMessage()
	if err != nil {
		m.cancel()
		return err
	}
	m.sub = sub
	m.stopping.Store(false)
	m.worker = common.NewWorker[*common.AgentMessage](m.process, common.WithWorkerLimits(m.workerLimits))
	m.worker.Start(m.workers, m.maxBurst)
	m.inputWorker = common.NewWorker[*messages.InputMessage](func(msg *messages.InputMessage) {
		m.processInput(m.ctx, msg)
	})
	m.inputWorker.Start(defaultInputWorkers, m.maxBurst)
	m.started = true

	m.wg.Add(2)
	go m.consume(m.ctx, sub)
	go m.processCancel(m.ctx)
	for _, ext := range m.extensions() {
		if bg, ok := ext.(Background); ok {
			if err := bg.Start(m.ctx); err != nil {
				m.logger.Error("start background extension failed", "error", err)
			}
		}
	}
	return nil
}

// Stop 停止接收新消息，等待活跃 turn 结束（由各 Agent.Stop 负责 drain / 中断），
// 最后停止所有 agent。
func (m *Manager) Stop() error {
	m.lifeMu.Lock()
	if !m.started {
		m.lifeMu.Unlock()
		return nil
	}
	m.started = false
	m.stopping.Store(true)
	cancel, sub, worker, inputWorker := m.cancel, m.sub, m.worker, m.inputWorker
	agents := m.snapshotAgents()
	m.lifeMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if sub != nil {
		sub.Close()
	}
	// 后台扩展（如会话恢复）先停止接收新任务，避免 Stop 期间再发起新的 turn
	exts := m.extensions()
	for _, ext := range exts {
		if bg, ok := ext.(Background); ok {
			bg.BeginStop()
		}
	}

	// Worker.Close 会停止取新任务并等待进行中的任务返回；与 agent.Stop 并发执行，
	// 否则卡住的 turn 会让 Close 一直等下去。
	workerDone := make(chan struct{})
	if worker != nil || inputWorker != nil {
		go func() {
			// 先停入站分发，避免 Stop 期间继续往会话队列里塞任务
			if inputWorker != nil {
				inputWorker.Close(false)
			}
			if worker != nil {
				worker.Close(false)
			}
			close(workerDone)
		}()
	}

	// 各 agent 的 drain 互不依赖，串行执行时停机时间会随 agent 数线性增长。
	var (
		errsMu sync.Mutex
		errs   []error
		stopWG sync.WaitGroup
	)
	for id, agent := range agents {
		stopWG.Add(1)
		go func(id string, agent common.IAgent) {
			defer stopWG.Done()
			if err := agent.Stop(); err != nil {
				m.logger.Error("stop agent failed", "agent", id, "error", err)
				errsMu.Lock()
				errs = append(errs, err)
				errsMu.Unlock()
			}
		}(id, agent)
	}
	stopWG.Wait()
	if worker != nil || inputWorker != nil {
		<-workerDone
	}
	for _, ext := range exts {
		if bg, ok := ext.(Background); ok {
			bg.Wait()
		}
	}
	m.wg.Wait()
	m.runMu.Lock()
	clear(m.running)
	clear(m.pending)
	clear(m.sessionTurns)
	m.runMu.Unlock()
	return errors.Join(errs...)
}

func (m *Manager) snapshotAgents() map[string]common.IAgent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]common.IAgent, len(m.agents))
	for id, agent := range m.agents {
		out[id] = agent
	}
	return out
}

func (m *Manager) extensions() []Extension {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.exts) == 0 {
		return nil
	}
	return append([]Extension(nil), m.exts...)
}

// consume 消费入站消息：只做校验与分发。
//
// 扩展入站窗口（数字分身委派）可能等待执行器上线十几秒，留在消费协程会让所有渠道
// 所有用户的新消息一起停住，因此交给按会话串行的 inputWorker。
func (m *Manager) consume(ctx context.Context, sub common.InputMessageSubscriber) {
	defer m.wg.Done()
	for {
		msg, ok := sub.Consume(ctx)
		if !ok {
			return
		}
		if msg == nil {
			continue
		}
		if msg.Sender == nil {
			m.logger.Warn("drop inbound message without sender", "msgID", msg.ID)
			continue
		}
		m.inputWorker.Push(msg)
	}
}

// processInput 在 inputWorker 里处理一条入站消息：先走扩展的入站窗口，再按会话入队。
func (m *Manager) processInput(ctx context.Context, msg *messages.InputMessage) {
	if msg == nil || msg.Sender == nil {
		return
	}
	if m.stopping.Load() {
		return
	}
	if m.handleInput(ctx, msg) {
		return
	}
	if text, ok := parseSteerCommand(msg.Content); ok {
		msg.Content = text
		m.steerInbound(ctx, common.NewAgentMessage(msg))
		return
	}
	// 页面事件是当前轮的附加输入，不是新的对话轮次：会话运行中直接 Steer 进当前 turn，
	// 失败再按普通消息排队（排队时不做 busy 提示）。
	if messages.HasUIEventContent(msg.Content) && m.IsSessionRunning(msg.Sender.SessionID()) {
		state := common.NewAgentMessage(msg)
		if m.steerUIEvent(ctx, state) {
			return
		}
		m.enqueue(state)
		return
	}
	m.enqueue(common.NewAgentMessage(msg))
}

func (m *Manager) handleInput(ctx context.Context, msg *messages.InputMessage) bool {
	for _, ext := range m.extensions() {
		if ext.HandleInput(ctx, msg) {
			return true
		}
	}
	return false
}

// parseSteerCommand 解析 /steer 命令：/steer 后的内容作为当前 turn 的附加输入。
func parseSteerCommand(content string) (string, bool) {
	after, ok := strings.CutPrefix(content, "/steer")
	if !ok {
		return "", false
	}
	return strings.TrimSpace(after), true
}

// steerInbound 把 /steer 命令直接注入当前运行的 turn，不进入消息队列。
func (m *Manager) steerInbound(ctx context.Context, state *common.AgentMessage) {
	if err := m.Steer(ctx, state); err != nil {
		event := state.BuildEvent()
		event.Type = messages.EventError
		event.Message = &messages.Message{
			Role:    messages.RoleSystem,
			Content: "失败：" + err.Error(),
		}
		m.publishEvent(ctx, event)
	}
}

// steerUIEvent 把页面事件作为普通 user input 注入当前正在运行的 turn。
//
// 事件随当前 Codex turn 的 userMessage item 落库，不单独创建轮次；
// steer 失败回到 enqueue 排队，避免事件丢失。
func (m *Manager) steerUIEvent(ctx context.Context, state *common.AgentMessage) bool {
	agent := m.agentForSession(state.SessionID)
	if agent == nil {
		return false
	}
	if err := agent.Steer(ctx, state); err != nil {
		m.logger.Warn("UI event steer failed; queued as next turn",
			"sessionID", state.SessionID, "error", err)
		return false
	}
	return true
}

// enqueue 把消息交给按会话串行的 Worker；同会话有运行中或排队消息时先发排队提示。
// 页面事件排队时不提示请求繁忙，避免用户点一个确认按钮却看到无关错误；
// Worker 配置了排队上限且已满时拒绝入队，回一条终态的「请求繁忙」提示。
func (m *Manager) enqueue(state *common.AgentMessage) {
	isUIEvent := state.Input != nil && messages.HasUIEventContent(state.Input.Content)
	m.runMu.Lock()
	busy := m.running[state.SessionID] != nil || m.pending[state.SessionID] > 0
	queued := m.worker.Push(state)
	if queued {
		m.pending[state.SessionID]++
	}
	m.runMu.Unlock()
	if !queued {
		m.publishBusyRejected(state)
		return
	}
	if busy && !isUIEvent {
		m.publishBusyNotice(state)
	}
}

func (m *Manager) publishBusyNotice(state *common.AgentMessage) {
	event := state.BuildEvent()
	event.EventID = "busy_" + state.ReqID
	event.Type = messages.EventError
	event.Message = &messages.Message{
		Role:    messages.RoleSystem,
		Content: "上一任务处理中,本次请求已进入队列等待后续执行...",
	}
	m.publishEvent(m.ctx, event)
}

// publishBusyRejected 排队已满、请求被直接拒绝时发布终态繁忙提示。
func (m *Manager) publishBusyRejected(state *common.AgentMessage) {
	event := state.BuildEvent()
	event.EventID = "busy_" + state.ReqID
	event.Type = messages.EventError
	event.Terminal = true
	event.Message = &messages.Message{
		Role:    messages.RoleSystem,
		Content: "请求繁忙,请稍后再试",
	}
	m.publishEvent(m.ctx, event)
}

// process 是 Worker 的会话处理入口：解析 agent → 扩展窗口 → Agent.Prompt → 事件与收尾。
func (m *Manager) process(state *common.AgentMessage) {
	if state == nil {
		return
	}
	if m.stopping.Load() {
		return
	}
	m.leavePending(state.SessionID)

	agent, err := m.resolveAgent(state.Input)
	if err != nil {
		m.logger.Error("resolve agent failed", "sessionID", state.SessionID, "error", err)
		m.publishError(m.ctx, state, err)
		return
	}

	// 入站媒体路径转换：宿主机路径 -> 容器路径（模型可见）
	m.mapInputMedia(agent.AgentID(), state.Input)

	run := &turnRun{state: state, agent: agent}
	m.markRunning(run)
	defer m.clearRunning(run)

	state.EventHandler = func(event *messages.Event) {
		m.handleEvent(m.ctx, run, event)
	}
	state.ThreadHandler = func(threadID string) {
		if threadID == "" {
			return
		}
		for _, ext := range m.extensions() {
			if observer, ok := ext.(ThreadBoundObserver); ok {
				observer.ThreadBound(m.ctx, state, agent, threadID)
			}
		}
	}

	if err := m.beforePrompt(m.ctx, run); err != nil {
		m.afterPrompt(m.ctx, run, err)
		m.finishTurn(run, err)
		return
	}

	err = agent.Prompt(m.ctx, state)

	m.afterPrompt(m.ctx, run, err)
	m.finishTurn(run, err)
}

func (m *Manager) resolveAgent(msg *messages.InputMessage) (common.IAgent, error) {
	userID := senderUserID(msg)
	var agent common.IAgent
	m.mu.RLock()
	if msg.AgentName != "" {
		if ag, ok := m.agents[msg.AgentName]; ok && agentUsableBy(ag, userID) {
			agent = ag
		} else {
			m.logger.Warn("target agent not found or not owned, using default", "agent", msg.AgentName, "user", userID)
		}
	}
	if agent == nil && userID != "" && m.userDefaultAgent != nil {
		if id := m.userDefaultAgent(userID); id != "" {
			if ag, ok := m.agents[id]; ok && agentUsableBy(ag, userID) {
				agent = ag
			}
		}
	}
	if agent == nil {
		agent = m.defaultAgent
	}
	m.mu.RUnlock()
	if agent == nil {
		return nil, errors.New("no agent available")
	}
	msg.AgentName = agent.AgentID()
	return agent, nil
}

// senderUserID 返回消息归属的用户标识；它与 agent 归属校验、用户级默认 agent 共用。
func senderUserID(msg *messages.InputMessage) string {
	if msg == nil || msg.Sender == nil {
		return ""
	}
	return msg.Sender.SenderID
}

func (m *Manager) beforePrompt(ctx context.Context, run *turnRun) error {
	for _, ext := range m.extensions() {
		if err := ext.BeforePrompt(ctx, run.state, run.agent); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) afterPrompt(ctx context.Context, run *turnRun, err error) {
	for _, ext := range m.extensions() {
		ext.AfterPrompt(ctx, run.state, run.agent, err)
	}
}

// handleEvent 给对外事件编号，经扩展补充窗口后发布到总线。
// Type 为空的是仅供落库的内部原始事件，不参与编号与对外发布。
func (m *Manager) handleEvent(ctx context.Context, run *turnRun, event *messages.Event) {
	if event == nil {
		return
	}
	if event.Type != "" {
		event.ChunkIndex = int(run.seq.Add(1))
	}
	m.EmitEvent(ctx, run.state, run.agent, event)
}

// EmitEvent 把扩展（如会话恢复）产生的事件送入统一事件链路：媒体路径转换、事件补充、发布。
// 事件编号（ChunkIndex）由调用方负责；Type 为空的事件只走扩展落库，不发布到总线。
func (m *Manager) EmitEvent(ctx context.Context, state *common.AgentMessage, agent common.IAgent, event *messages.Event) {
	if event == nil {
		return
	}
	if agent != nil {
		m.mapEventMedia(agent.AgentID(), event)
	}
	for _, ext := range m.extensions() {
		ext.SupplementEvent(ctx, state, agent, event)
	}
	if event.Type == "" {
		return
	}
	m.publishEvent(ctx, event)
}

// finishTurn 发布本轮终态：失败发 error（Terminal），成功发 finished。
func (m *Manager) finishTurn(run *turnRun, err error) {
	if err != nil {
		event := run.state.BuildEvent()
		event.Type = messages.EventError
		event.Terminal = true
		event.Message = &messages.Message{
			Role:    messages.RoleSystem,
			Content: "失败：" + err.Error(),
		}
		m.handleEvent(m.ctx, run, event)
		return
	}
	event := run.state.BuildEvent()
	event.Type = messages.EventFinished
	event.Message = &messages.Message{Role: messages.RoleSystem}
	m.handleEvent(m.ctx, run, event)
}

func (m *Manager) publishError(ctx context.Context, state *common.AgentMessage, err error) {
	event := state.BuildEvent()
	event.Type = messages.EventError
	event.Terminal = true
	event.Message = &messages.Message{
		Role:    messages.RoleSystem,
		Content: "失败：" + err.Error(),
	}
	m.publishEvent(ctx, event)
}

// mapInputMedia 把入站媒体路径转成容器路径，并把文件搬进容器挂载目录。
func (m *Manager) mapInputMedia(agentID string, input *messages.InputMessage) {
	mapper := m.pathMapper(agentID)
	if mapper == nil || mapper.IsNoop() || input == nil {
		return
	}
	for i := range input.Media {
		if input.Media[i].URL != "" {
			input.Media[i].URL = mapper.MoveFileToContainer(input.Media[i].URL, "/tmp")
		}
	}
}

// mapEventMedia 把出站事件里的容器路径转回宿主机路径。
func (m *Manager) mapEventMedia(agentID string, event *messages.Event) {
	mapper := m.pathMapper(agentID)
	if mapper == nil || mapper.IsNoop() || event == nil || event.Message == nil {
		return
	}
	for i := range event.Message.Media {
		if event.Message.Media[i].URL != "" {
			event.Message.Media[i].URL = mapper.ToHost(event.Message.Media[i].URL)
		}
	}
}

func (m *Manager) publishEvent(ctx context.Context, event *messages.Event) {
	if event == nil {
		return
	}
	if err := m.bus.PushEvent(ctx, event); err != nil {
		m.logger.Warn("publish event failed", "error", err)
	}
}

func (m *Manager) markRunning(run *turnRun) {
	m.runMu.Lock()
	m.running[run.state.SessionID] = run
	m.runMu.Unlock()
}

func (m *Manager) clearRunning(run *turnRun) {
	m.runMu.Lock()
	if m.running[run.state.SessionID] == run {
		delete(m.running, run.state.SessionID)
	}
	m.runMu.Unlock()
}

func (m *Manager) leavePending(sessionID string) {
	m.runMu.Lock()
	if m.pending[sessionID] > 0 {
		m.pending[sessionID]--
		if m.pending[sessionID] == 0 {
			delete(m.pending, sessionID)
		}
	}
	m.runMu.Unlock()
}

// TrackSessionTurn 登记非 Worker 入口（恢复续跑等）当前处理 turn 的 agent 与线程作用域；
// agent 为 nil 时清除登记。
func (m *Manager) TrackSessionTurn(sessionID string, agent common.IAgent, threadKey string) {
	if sessionID == "" {
		return
	}
	m.runMu.Lock()
	defer m.runMu.Unlock()
	if agent == nil {
		delete(m.sessionTurns, sessionID)
		return
	}
	if m.sessionTurns == nil {
		m.sessionTurns = make(map[string]trackedTurn)
	}
	m.sessionTurns[sessionID] = trackedTurn{agent: agent, threadKey: threadKey}
}

// agentForSession 按 sessionID 找到正在处理该会话的 agent，找不到时退回默认 agent。
func (m *Manager) agentForSession(sessionID string) common.IAgent {
	m.runMu.RLock()
	run := m.running[sessionID]
	tracked := m.sessionTurns[sessionID]
	m.runMu.RUnlock()
	if run != nil && run.agent != nil {
		return run.agent
	}
	if tracked.agent != nil {
		return tracked.agent
	}
	return m.DefaultAgent()
}

// CancelThread 只取消指定会话里属于该 threadKey 的任务：
// 运行中的 turn 匹配则中断，队列中的匹配项移除，非 Worker 入口（恢复续跑）的匹配 turn 也中断；
// 同 session 下其他 thread 不受影响。返回是否命中。
func (m *Manager) CancelThread(sessionID, threadKey string) bool {
	if sessionID == "" || threadKey == "" {
		return false
	}
	hit := false
	if m.worker != nil {
		removed := m.worker.Remove(sessionID, func(state *common.AgentMessage) bool {
			return threadKeyOfState(state) == threadKey
		})
		if removed > 0 {
			hit = true
			m.runMu.Lock()
			if m.pending[sessionID] > removed {
				m.pending[sessionID] -= removed
			} else {
				delete(m.pending, sessionID)
			}
			m.runMu.Unlock()
		}
	}
	m.runMu.RLock()
	run := m.running[sessionID]
	tracked := m.sessionTurns[sessionID]
	m.runMu.RUnlock()
	if run != nil && threadKeyOfState(run.state) == threadKey {
		m.Cancel(sessionID)
		return true
	}
	if tracked.agent != nil && tracked.threadKey == threadKey {
		m.Cancel(sessionID)
		return true
	}
	return hit
}

func threadKeyOfState(state *common.AgentMessage) string {
	if state == nil {
		return ""
	}
	return messages.ThreadKey(state.SessionID, state.Input)
}

// Cancel 接口实现：登记取消请求并唤醒处理协程，同一会话的重复请求会合并。
// 供 channel / 数字分身等外部调用，所有来源的停止请求都走这个入口。
// 取消是用户可见的操作，队列满也不能丢，因此用集合而不是有界 channel。
func (m *Manager) Cancel(sessionID string) {
	if sessionID == "" {
		return
	}
	m.cancelMu.Lock()
	m.cancelPending[sessionID] = struct{}{}
	m.cancelMu.Unlock()
	select {
	case m.cancelNotify <- struct{}{}:
	default:
	}
}

// CancelSession 同步取消指定 sessionID 当前运行的 turn。
func (m *Manager) CancelSession(sessionID string) bool {
	agent := m.agentForSession(sessionID)
	if agent == nil {
		return true
	}
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := agent.Cancel(ctx, sessionID); err != nil {
		m.logger.Error("cancel session failed", "sessionID", sessionID, "error", err)
		return false
	}
	m.runMu.RLock()
	run := m.running[sessionID]
	m.runMu.RUnlock()
	if run != nil {
		for _, ext := range m.extensions() {
			ext.OnCancel(ctx, run.state, run.agent)
		}
	}
	return true
}

func (m *Manager) processCancel(ctx context.Context) {
	defer m.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.cancelNotify:
		}
		for {
			m.cancelMu.Lock()
			sessionID := ""
			for id := range m.cancelPending {
				sessionID = id
				delete(m.cancelPending, id)
				break
			}
			m.cancelMu.Unlock()
			if sessionID == "" {
				break
			}
			m.CancelSession(sessionID)
		}
	}
}

// sessionScopedRequest 由能判断挂起请求归属的 agent 实现，避免同一用户多个会话共用 agent 时串号。
type sessionScopedRequest interface {
	RequestBelongsTo(requestID any, sessionID string) bool
}

// Approve 把审批决定回传给指定会话正在运行的 agent。
func (m *Manager) Approve(sessionID string, approvalID any, decision messages.ApprovalDecision) error {
	switch decision {
	case messages.ApprovalAccept, messages.ApprovalReject:
	default:
		return fmt.Errorf("invalid approval decision: %s", decision)
	}
	agent := m.agentForSession(sessionID)
	if agent == nil {
		return errors.New("no agent available to approve")
	}
	if scope, ok := agent.(sessionScopedRequest); ok && !scope.RequestBelongsTo(approvalID, sessionID) {
		return errors.New("审批请求不属于当前会话")
	}
	return agent.Approve(approvalID, decision)
}

// AnswerUserInput 把结构化提问的作答回传给指定会话正在运行的 agent。
// answers 为空表示跳过全部问题。
func (m *Manager) AnswerUserInput(sessionID string, requestID any, answers map[string][]string) error {
	agent := m.agentForSession(sessionID)
	if agent == nil {
		return errors.New("no agent available to answer user input")
	}
	if scope, ok := agent.(sessionScopedRequest); ok && !scope.RequestBelongsTo(requestID, sessionID) {
		return errors.New("提问请求不属于当前会话")
	}
	return agent.AnswerUserInput(requestID, answers)
}

// Steer 把附加输入注入指定会话当前运行的 turn。
func (m *Manager) Steer(ctx context.Context, state *common.AgentMessage) error {
	if state == nil || state.Input == nil {
		return errors.New("steer message is nil")
	}
	agent := m.agentForSession(state.SessionID)
	if agent == nil {
		return errors.New("no agent available to steer")
	}
	return agent.Steer(ctx, state)
}
