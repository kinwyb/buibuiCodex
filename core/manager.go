package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
	"uuid"

	"github.com/kinwyb/buibuiCodex/codex/cdm"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/cron"
	"github.com/kinwyb/buibuiCodex/internal/db"
	"github.com/kinwyb/buibuiCodex/internal/delegation"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

// RouterAgentResult agent 路由处理结果。
type RouterAgentResult struct {
	TargetAgent string `description:"目标agent"`   //如果agent存在会以这个agent作为处理目标,如果不存在或者为空按原逻辑agent处理
	SkipAgent   bool   `description:"跳过agent处理"` //如果这个为true，不会再进行后续处理
}

// AgentProcessHandler agent处理前的拦截器
type AgentProcessHandler interface {
	// RouterAgent agent路由处理
	RouterAgent(msg *messages.InputMessage) *RouterAgentResult
	// BeforeAgent agent处理之前调用。
	// 返回 skip=true 时跳过大模型处理，直接把 reply 作为最终响应返回给用户。
	BeforeAgent(ctx context.Context, state *common.AgentMessage) (skip bool, reply string, err error)
	// AfterAgent agent处理之后调用, 如果返回false代表后续处理中断，不再继续后续流程
	AfterAgent(ctx context.Context, state *common.AgentMessage, err error) bool
}

// Manager 管理多个 Agent 实例
type Manager struct {
	agents          map[string]common.IAgent // agentID -> Agent
	defaultAgent    common.IAgent            // 默认 Agent
	bus             *common.MessageBus
	workspace       string // 工作区根目录
	mu              sync.RWMutex
	cancelCh        chan string // sessionID 取消信号 channel
	ctx             context.Context
	cancel          context.CancelFunc
	wg              sync.WaitGroup
	sequence        *sessionSequence
	sessionAgentMux sync.Mutex
	sessionAgent    map[string]string //session当前运行的agent
	dataStorage     *db.Data
	pathMapper      map[string]*files.PathMapper // 路径映射器
	agHandler       []AgentProcessHandler        // agent处理拦截器
	cronManager     *cron.Manager
	// interactiveChannels 具备结构化作答能力的渠道（ws 前端），mu 保护。
	// 其余渠道收到 user_input 时自动以空答案落掉，避免 turn 挂死。
	interactiveChannels map[string]bool
	// recoveryGate 关闭前各 Agent 不扫描待恢复对话，等 ws/runner 链路就绪后由 main 放行。
	recoveryGate       <-chan struct{}
	delegationRecovery delegation.Recovery
	// inboundFilter 入站消息前置过滤器（如数字分身分流），返回 true 表示已被消费。
	inboundFilter func(ctx context.Context, msg *messages.InputMessage) bool
}

// NewManager 创建 Agent 管理器
func NewManager(msgBus *common.MessageBus, dbStorage *db.Data) *Manager {
	if dbStorage == nil {
		dbStorage = db.NewData(nil)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ret := &Manager{
		agents:              make(map[string]common.IAgent),
		bus:                 msgBus,
		ctx:                 ctx,
		cancel:              cancel,
		cancelCh:            make(chan string, 10),
		pathMapper:          make(map[string]*files.PathMapper),
		dataStorage:         dbStorage,
		sessionAgent:        make(map[string]string),
		interactiveChannels: make(map[string]bool),
	}
	return ret
}

// MarkInteractive 标记渠道具备结构化提问的作答能力（ws 服务启动后调用）。
func (m *Manager) MarkInteractive(channel string) {
	m.mu.Lock()
	m.interactiveChannels[channel] = true
	m.mu.Unlock()
}

// MessageBus 消息总线
func (m *Manager) MessageBus() *common.MessageBus {
	return m.bus
}

// SetRecoveryGate 设置所有 Agent 的恢复扫描门闩，必须在 InitFromConfig 之前调用。
func (m *Manager) SetRecoveryGate(gate <-chan struct{}) {
	m.mu.Lock()
	m.recoveryGate = gate
	m.mu.Unlock()
}

// SetInboundFilter 注入入站消息前置过滤器（如数字分身分流）。
// 返回 true 表示消息已被消费，不再进入常规会话调度。
func (m *Manager) SetInboundFilter(fn func(ctx context.Context, msg *messages.InputMessage) bool) {
	m.mu.Lock()
	m.inboundFilter = fn
	m.mu.Unlock()
}

func (m *Manager) filterInbound(ctx context.Context, msg *messages.InputMessage) bool {
	m.mu.RLock()
	fn := m.inboundFilter
	m.mu.RUnlock()
	return fn != nil && fn(ctx, msg)
}

// SetDelegationRecovery 注入数字分身恢复协调器，必须在放行恢复门闩之前调用。
func (m *Manager) SetDelegationRecovery(rec delegation.Recovery) {
	m.mu.Lock()
	m.delegationRecovery = rec
	agents := make([]*cdm.Agent, 0, len(m.agents))
	for _, ag := range m.agents {
		if a, ok := ag.(*cdm.Agent); ok {
			agents = append(agents, a)
		}
	}
	m.mu.Unlock()
	for _, a := range agents {
		a.SetDelegationRecovery(rec)
	}
}

// CronManager 返回定时任务管理器，供管理端配置任务。
func (m *Manager) CronManager() *cron.Manager {
	return m.cronManager
}

// log 发布日志到总线
func (m *Manager) log(ctx context.Context, level, source, message string) {
	if m.bus == nil {
		return
	}
	event := &messages.LogMessage{
		Level:     level,
		Source:    source,
		Message:   message,
		Timestamp: time.Now(),
	}
	_ = m.bus.PushLog(ctx, event)
}

// RegisterAgent 注册 Agent
func (m *Manager) RegisterAgent(agentID string, agent common.IAgent, isDefault bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.agents[agentID] = agent
	if isDefault {
		m.defaultAgent = agent
	}
}

// RegisterHandler 注册agent处理拦截器
func (m *Manager) RegisterHandler(aghandler ...AgentProcessHandler) {
	m.agHandler = append(m.agHandler, aghandler...)
}

// InitFromConfig 根据配置自动注册所有 agent
// 处理子 agent 依赖关系，确保子 agent 先于父 agent 创建
func (m *Manager) InitFromConfig(ctx context.Context, cfg *config.ManagerConfig) error {
	if cfg.Workspace == "" {
		return errors.New("workspace is required")
	}
	if cfg == nil || len(cfg.Agents) == 0 {
		return errors.New("no agents in config")
	}

	m.cronManager = cron.NewManager(m.dataStorage.Task(), m.bus)
	cronGroup := m.cronManager.Tools()
	RegisterToolGroup(cronGroup.Namespace, cronGroup.Desc, cronGroup.Tools...)

	// 解析所有 agent 配置
	agentNames := make([]string, 0, len(cfg.Agents))
	resolvedConfigs := make(map[string]*config.AgentConfig)
	for _, agentCfg := range cfg.Agents {
		if slices.Contains(agentNames, agentCfg.Name) {
			return errors.New("agent name [" + agentCfg.Name + "] is duplicated")
		}
		agentNames = append(agentNames, agentCfg.Name)
		resolvedConfigs[agentCfg.Name] = agentCfg
	}

	// 按顺序创建和注册 agent
	createdAgents := make(map[string]common.IAgent)
	defaultAgentName := cfg.Agent
	if defaultAgentName == "" {
		defaultAgentName = agentNames[0]
		cfg.Agent = defaultAgentName
	}

	tGroups := GetToolGroups()

	for _, name := range agentNames {
		resolved, err := cfg.ResolveAgentConfig(name)

		if err != nil {
			return fmt.Errorf("failed to resolve agent config: %w", err)
		}

		// 创建工作区文件夹
		workspace := resolved.WorkSpace
		if _, err = os.Stat(workspace); os.IsNotExist(err) {
			_ = os.MkdirAll(workspace, 0755)
		}
		workspacetmp := filepath.Join(workspace, "tmp")
		if _, err = os.Stat(workspacetmp); os.IsNotExist(err) {
			_ = os.MkdirAll(workspacetmp, 0755)
		}
		resolved.SessionDB = m.dataStorage.Session()

		// 初始化路径映射器
		agentPathMapper := files.NewPathMapper(&files.PathMapConfig{
			Mappings: []files.PathMapping{
				{
					Host:      filepath.Join(resolved.WorkSpace, "workspace"),
					Container: "/workspace",
				},
				{
					Host:      filepath.Join(resolved.WorkSpace, "tmp"),
					Container: "/tmp",
				},
			},
		})
		m.pathMapper[resolved.Name] = agentPathMapper
		// 创建 Agent
		ag := cdm.NewAgent(resolved, 5)
		// 恢复扫描与数字分身恢复依赖 ws/runner 链路先就绪，由 main 在启动完成后放行。
		m.mu.RLock()
		recoveryGate := m.recoveryGate
		delegationRecovery := m.delegationRecovery
		m.mu.RUnlock()
		ag.SetRecoveryGate(recoveryGate)
		ag.SetDelegationRecovery(delegationRecovery)
		ag.SetRecoverySessionTracker(func(sessionID, agentID string, active bool) {
			m.sessionAgentMux.Lock()
			if active {
				m.sessionAgent[sessionID] = agentID
			} else if m.sessionAgent[sessionID] == agentID {
				delete(m.sessionAgent, sessionID)
			}
			m.sessionAgentMux.Unlock()
		})
		// 恢复 turn 没有原始 Prompt 调用栈，需要把事件重新接回 Manager 的出口。
		recoverySeq := 0
		ag.SetRecoveryNotifier(func(event *messages.Event) {
			if event == nil {
				return
			}
			recoverySeq++
			m.handleAgentEvent(context.Background(), event, recoverySeq, ag.AgentID())
		})

		baseToolGroup := GetToolGroupByName("base")
		if baseToolGroup == nil {
			baseToolGroup = &tools.ToolGroup{
				Namespace: "base",
				Desc:      "提供运行所需的基础操作",
			}
		}
		baseTools := append(baseToolGroup.Tools, NewSendFileTool(m.bus, agentPathMapper))
		ag.RegisterTool(baseToolGroup.Namespace, baseToolGroup.Desc, baseTools...)

		for _, group := range tGroups {
			if group.Namespace == "base" || len(group.Tools) < 1 {
				continue
			}
			ag.RegisterTool(group.Namespace, group.Desc, group.Tools...)
		}

		createdAgents[name] = ag

		// 注册到 Manager
		isDefault := name == defaultAgentName
		m.RegisterAgent(name, ag, isDefault)
		// agent初始化
		ag.Init()
		m.log(ctx, messages.LogLevelInfo, "manager", fmt.Sprintf("Agent '%s' registered (default=%v)", name, isDefault))
	}

	return nil
}

// GetAgent 获取 Agent
func (m *Manager) GetAgent(agentID string) (common.IAgent, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	agent, ok := m.agents[agentID]
	return agent, ok
}

// GetDefaultAgent 获取默认 Agent
func (m *Manager) GetDefaultAgent() common.IAgent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.defaultAgent
}

// ListAgents 列出所有 Agent ID
func (m *Manager) ListAgents() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	ids := make([]string, 0, len(m.agents))
	for id := range m.agents {
		ids = append(ids, id)
	}
	return ids
}

// AgentSkills 返回指定 Agent 实际加载的技能。
func (m *Manager) AgentSkills(ctx context.Context, agentID string) ([]messages.Skill, error) {
	m.mu.RLock()
	agent, ok := m.agents[agentID]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("agent '%s' not found", agentID)
	}
	return agent.Skills(ctx)
}

// SessionStatus 返回指定 sessionID 当前的运行与排队状态。
//
// Running 反映消息是否正在 Manager/Agent 链路中处理；即使 Agent 尚未完成
// resolveAgent，只要消息已被序列接受，也会返回 true。Pending 是同一 sessionID
// 仍在等待调度的消息数。
func (m *Manager) SessionStatus(sessionID string) SessionStatus {
	status := SessionStatus{SessionID: sessionID}
	if m == nil || sessionID == "" {
		return status
	}
	if m.sequence != nil {
		status = m.sequence.SessionStatus(sessionID)
	}
	return status
}

// IsSessionRunning 返回指定 sessionID 当前是否正在执行。
func (m *Manager) IsSessionRunning(sessionID string) bool {
	return m.SessionStatus(sessionID).Running
}

// AgentFS 返回某个 agent 工作区的文件视图，供 Web 前端浏览、上传、删除。
//
// 视图按该 agent 的路径映射构造：容器里的 /workspace、/tmp 各自对应
// 宿主机的 <WorkSpace>/workspace、<WorkSpace>/tmp。前端只用容器路径表达，
// 越界与软链接逃逸的判定都在 internal/files 里做。
//
// agent 不存在、或没有配置路径映射时返回 false——宁可什么都不给，
// 也不要退化成放开整个文件系统。
func (m *Manager) AgentFS(agentName string) (*files.AgentFS, bool) {
	m.mu.RLock()
	mapper, ok := m.pathMapper[agentName]
	m.mu.RUnlock()
	if !ok || mapper.IsNoop() {
		return nil, false
	}
	return files.NewAgentFS(mapper.Mappings()), true
}

// AgentTmpDir 返回 agent 容器里 /tmp 对应的宿主机目录。
//
// 界面工具把 *.page 的超大 rows 写到这里：容器把该目录挂到 /tmp，
// 模型在自己的 shell 里可以直接按 /tmp/... 读取。
func (m *Manager) AgentTmpDir(agentName string) (string, bool) {
	m.mu.RLock()
	mapper, ok := m.pathMapper[agentName]
	m.mu.RUnlock()
	if !ok {
		return "", false
	}
	return tmpDirOf(mapper)
}

// agentTmpDirs 返回所有 agent 的 /tmp 宿主机目录，供统一回收使用。
func (m *Manager) agentTmpDirs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	dirs := make([]string, 0, len(m.pathMapper))
	for _, mapper := range m.pathMapper {
		if dir, ok := tmpDirOf(mapper); ok {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

func tmpDirOf(mapper *files.PathMapper) (string, bool) {
	if mapper == nil || mapper.IsNoop() {
		return "", false
	}
	for _, mapping := range mapper.Mappings() {
		if mapping.Container == "/tmp" {
			return mapping.Host, true
		}
	}
	return "", false
}

// Start 启动消息处理器
func (m *Manager) Start(ctx context.Context) error {
	// 使用传入的 ctx 作为父 context，这样 Gateway 取消时会传递到这里
	m.ctx, m.cancel = context.WithCancel(ctx)

	// 启动消息处理器
	inBoundSub, err := m.bus.SubInputMessage()
	if err != nil {
		slog.Warn("Failed to consume inbound messages", "error", err)
		return err
	}
	m.sequence = newSessionSequence(m.ctx, inBoundSub)
	// 启动消息处理队列
	go m.sequence.Start(m)
	// 启动取消信号处理器
	m.wg.Add(1)
	go m.processCancel()

	// agent 的 /tmp 下会积累附件和 ui_data，统一按 TTL 回收。
	if dirs := m.agentTmpDirs(); len(dirs) > 0 {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			files.RunCleanup(m.ctx, dirs...)
		}()
	}

	if m.cronManager != nil {
		if err := m.cronManager.Start(m.ctx); err != nil {
			return fmt.Errorf("start cron manager: %w", err)
		}
	}

	return nil
}

// Stop 停止所有 Agent
func (m *Manager) Stop() error {

	if m.cronManager != nil {
		m.cronManager.Stop()
	}

	// 先取消 context，让 processMessages 和 scheduler 退出
	if m.cancel != nil {
		m.cancel()
	}

	// 先停止接收和排队，不等待正在执行的 Prompt。Agent.Stop 需要在这个状态下
	// 自己等待活跃 turn，并在超时后中断它们；最后再由 sequence.Wait 收口。
	if m.sequence != nil {
		m.sequence.BeginStop()
	}

	// 等待 Manager 自身 goroutine 退出（processCancel、调度器）。
	m.wg.Wait()

	// 停止所有 agents。Agent.Stop 内部有 drain timeout，不会无限等待单个卡死的 turn。
	m.mu.RLock()
	for id, agent := range m.agents {
		if err := agent.Stop(); err != nil {
			m.log(context.Background(), messages.LogLevelError, "manager", fmt.Sprintf("Failed to stop agent %s: %v", id, err))
		}
	}
	m.mu.RUnlock()

	// Agent 已保证活跃 Prompt 要么自然结束，要么被强制解除等待，此时可以安全收口。
	if m.sequence != nil {
		m.sequence.Wait()
	}

	if m.dataStorage != nil {
		m.dataStorage.Close()
	}
	return nil
}

// processCancel 处理取消信号（独立 goroutine，不被 Prompt() 阻塞）
func (m *Manager) processCancel() {
	defer m.wg.Done()
	for {
		select {
		case <-m.ctx.Done():
			return
		case sessionID := <-m.cancelCh:
			m.CancelSession(sessionID)
		}
	}
}

// Cancel 向取消 channel 发送取消信号，非阻塞
// 供 channel 等外部调用，所有来源的停止请求都走这个入口
func (m *Manager) Cancel(sessionID string) {
	select {
	case m.cancelCh <- sessionID:
	default:
		slog.Warn("cancel channel full, dropping cancel request", "sessionID", sessionID)
	}
}

// CancelSession 取消指定 sessionID 对应的运行中 agent 会话
func (m *Manager) CancelSession(sessionID string) bool {
	// 要从sequence中获取到运行的状态，进行取消
	slog.Info("取消 agent 会话", "sessionID", sessionID)
	status := m.SessionStatus(sessionID)
	agent := m.defaultAgent
	m.sessionAgentMux.Lock()
	agentName := m.sessionAgent[sessionID]
	m.sessionAgentMux.Unlock()
	if agentName != "" {
		if ag, exists := m.agents[agentName]; exists {
			agent = ag
		}
	}
	if agent != nil {
		if err := agent.Cancel(m.ctx, sessionID); err != nil {
			m.log(m.ctx, messages.LogLevelError, "manager", fmt.Sprintf("Failed to cancel agent session %s: %v", sessionID, err))
			return false
		}
		// 用户主动停止后，逻辑轮次立即收尾；不能等 app-server 的终态帧才落库，
		// 否则进程恰好在此时重启会把已停止的轮次当成未完成恢复。
		if status.ReqID != "" {
			if err := m.dataStorage.Session().TurnSave(context.Background(), &db.SessionTurn{
				ReqID:          status.ReqID,
				SessionID:      sessionID,
				IsCompleted:    true,
				CompletedAt:    new(time.Now()),
				RecoveryStatus: db.RecoveryStatusInterrupted,
			}); err != nil {
				slog.Error("fail to save cancelled turn", "error", err.Error(), "reqID", status.ReqID)
			}
		}
	}
	return true
}

// Approve 把审批决定回传给指定会话正在运行的 agent。
//
// 会话归属与决定取值由 ws 命令层校验；这里只负责按 sessionID 找到当时跑这轮的
// agent（与 CancelSession 同一套 sessionAgent 映射），找不到就退回默认 agent。
// approvalID 已由命令层还原成上游期望的类型，直接透传给 agent。
func (m *Manager) Approve(sessionID string, approvalID any, decision string) error {
	var dec messages.ApprovalDecision
	switch decision {
	case "accept":
		dec = messages.ApprovalAccept
	case "decline":
		dec = messages.ApprovalReject
	default:
		return fmt.Errorf("invalid approval decision: %s", decision)
	}

	agent := m.agentForSession(sessionID)
	if agent == nil {
		return errors.New("no agent available to approve")
	}
	return agent.Approve(approvalID, dec)
}

// AnswerUserInput 把结构化提问的作答回传给指定会话正在运行的 agent。
// 会话归属由 ws 命令层校验；answers 为空表示跳过全部问题。
func (m *Manager) AnswerUserInput(sessionID string, requestID any, answers map[string][]string) error {
	agent := m.agentForSession(sessionID)
	if agent == nil {
		return errors.New("no agent available to answer user input")
	}
	return agent.AnswerUserInput(requestID, answers)
}

// agentForSession 按 sessionID 找到当时跑这轮的 agent（与 CancelSession 同一套
// sessionAgent 映射），找不到就退回默认 agent。
func (m *Manager) agentForSession(sessionID string) common.IAgent {
	m.sessionAgentMux.Lock()
	agentName := m.sessionAgent[sessionID]
	m.sessionAgentMux.Unlock()

	agent := m.defaultAgent
	if agentName != "" {
		if ag, exists := m.agents[agentName]; exists {
			agent = ag
		}
	}
	return agent
}

func (m *Manager) messageHandler(ctx context.Context, state *common.AgentMessage) {
	// 保存session信息
	dbErr := m.dataStorage.Session().SessionSave(ctx, &db.Session{
		SessionID: state.SessionID,
		Channel:   state.Input.Sender.Channel,
		AccountID: state.Input.Sender.AccountID,
		UserID:    state.Input.Sender.SenderID,
		ChatID:    state.Input.Sender.ChatID,
	})
	if dbErr != nil {
		slog.Error("failed to save session", "error", dbErr)
	}
	msg := state.Input

	// 仅在 agent 选择阶段持有读锁，避免在 handleInboundMessage（含 agent.Prompt）期间阻塞 RegisterAgent
	agent, skipAgent, err := m.resolveAgent(ctx, msg)
	if err != nil {
		slog.Error("Failed to resolve agent", "error", err)
		return
	}
	if skipAgent {
		return
	}
	// 入站路径转换：本地路径 -> 宿主机路径（LLM 可见）
	m.mapMediaToContainer(agent.AgentID(), state.Input)

	// 处理消息
	m.agentDo(ctx, state, agent)
}

func (m *Manager) busyNotification(ctx context.Context, msg *messages.InputMessage, isStore bool) {
	outbound := &messages.Event{
		EventID: "busy_" + msg.ID,
		ReqID:   msg.ID,
		Type:    messages.EventError,
		Sender:  msg.Sender,
		Message: &messages.Message{
			Role:             messages.RoleSystem,
			IsDetla:          false,
			ReasoningContent: "",
			Content:          "请求繁忙,请稍后再试",
			ToolCalls:        nil,
			Media:            nil,
		},
		Metadata:  nil,
		Terminal:  !isStore,
		Timestamp: time.Now(),
	}
	if isStore {
		outbound.Message.Content = "上一任务处理中,本次请求已进入队列等待后续执行..."
	}
	_ = m.bus.PushEvent(ctx, outbound)
}

// resolveAgent 在持有读锁期间选择目标 Agent，返回 (agent, skipAgent, error)
// 锁仅在选择阶段持有，不会延续到后续的 handleInboundMessage
func (m *Manager) resolveAgent(ctx context.Context, msg *messages.InputMessage) (agent common.IAgent, skipAgent bool, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// 选择 Agent
	agent = m.defaultAgent

	// 拦截器处理
	for _, h := range m.agHandler {
		rs := h.RouterAgent(msg)
		if rs == nil {
			continue
		}
		if rs.TargetAgent != "" {
			msg.AgentName = rs.TargetAgent
		}
		if rs.SkipAgent {
			slog.Info("agent handler skip agent")
			return nil, true, nil
		}
	}

	if msg.AgentName != "" {
		if ag, exists := m.agents[msg.AgentName]; exists {
			agent = ag
		} else {
			m.log(ctx, messages.LogLevelWarn, "manager", fmt.Sprintf("Target agent '%s' not found, using default", msg.AgentName))
		}
	}

	if agent == nil {
		return nil, false, fmt.Errorf("no agent available")
	}
	// 修正agent名称
	msg.AgentName = agent.AgentID()

	return agent, false, nil
}

// agent执行
func (m *Manager) agentDo(ctx context.Context, state *common.AgentMessage, agent common.IAgent) error {
	m.sessionAgentMux.Lock()
	m.sessionAgent[state.SessionID] = agent.AgentID()
	m.sessionAgentMux.Unlock()
	defer func() {
		m.sessionAgentMux.Lock()
		delete(m.sessionAgent, state.SessionID)
		m.sessionAgentMux.Unlock()
	}()
	// 保存请求信息
	quest := state.Input.Content
	if quest == "" {
		questV, _ := json.Marshal(state.Input.Media)
		quest = string(questV)
	}
	sourceChannel := ""
	sourceAccountID := ""
	delegationJSON := ""
	if state.Input.Delegation != nil && state.Input.Delegation.Origin != nil {
		sourceChannel = state.Input.Delegation.Origin.Channel
		sourceAccountID = state.Input.Delegation.Origin.AccountID
		if data, err := json.Marshal(state.Input.Delegation); err == nil {
			delegationJSON = string(data)
		} else {
			slog.Warn("序列化委派上下文失败", "sessionID", state.SessionID, "error", err.Error())
		}
	}
	dbErr := m.dataStorage.Session().RequestSave(
		ctx,
		state.SessionID,
		state.ReqID,
		quest,
		agent.AgentID(),
		sourceChannel,
		sourceAccountID,
		delegationJSON,
	)
	if dbErr != nil {
		slog.Error("failed to save request", "error", dbErr)
	}

	for _, h := range m.agHandler {
		skip, reply, err := h.BeforeAgent(ctx, state)
		if err != nil {
			slog.Error("Failed to before agent handler", "sessionID", state.SessionID, "error", err)
			return err
		}
		if skip {
			// 跳过大模型处理，直接发布最终响应；不走 AfterAgent 保存
			outbound := state.BuildEvent()
			outbound.EventID = uuid.NewV4().String()
			outbound.Type = messages.EventMessageCompleted
			outbound.Message = &messages.Message{
				Role:    messages.RoleSystem,
				IsDetla: false,
				Content: reply,
			}
			_ = m.bus.PushEvent(ctx, outbound)
			dbErr = m.dataStorage.Session().TurnSave(ctx, &db.SessionTurn{
				ReqID:       state.ReqID,
				SessionID:   state.SessionID,
				Answer:      "handler拦截返回:" + reply,
				IsCompleted: true,
				CompletedAt: new(time.Now()),
			})
			if dbErr != nil {
				slog.Error("fail to save db completed turn ", "error", dbErr.Error())
			}

			return nil
		}
	}

	// 注册回调，通过闭包携带 msg 和 agentName 信息
	eventSeq := 0
	state.EventHandler = func(event *messages.Event) {
		if event == nil {
			return
		}
		eventSeq++
		m.handleAgentEvent(ctx, event, eventSeq, agent.AgentID())
	}

	// 使用 Agent 处理消息
	err := agent.Prompt(ctx, state)
	eventSeq++

	// 保存进数据库turn完成
	answer := state.LastMessage()
	if err != nil {
		answer = "错误：" + err.Error()
	}
	dbErr = m.dataStorage.Session().TurnSave(ctx, &db.SessionTurn{
		ReqID:       state.ReqID,
		SessionID:   state.SessionID,
		Answer:      answer,
		IsCompleted: true,
		CompletedAt: new(time.Now()),
	})
	if dbErr != nil {
		slog.Error("fail to save db completed turn ", "error", dbErr.Error())
	}

	for _, h := range m.agHandler {
		isContinue := h.AfterAgent(ctx, state, err)
		if !isContinue {
			slog.Warn("stop continue to execute agent handler", "sessionID", state.SessionID, "error", err)
			return err
		}
	}

	if err != nil {
		// 同时发布 OutboundMessage，确保调用方能收到响应不会卡住
		outBound := state.BuildEvent()
		outBound.Type = messages.EventError
		outBound.Terminal = true
		outBound.Message = &messages.Message{
			Role:    messages.RoleSystem,
			Content: "失败：" + err.Error(),
		}
		if pubErr := m.bus.PushEvent(ctx, outBound); pubErr != nil {
			m.log(ctx, messages.LogLevelError, "manager", fmt.Sprintf("Failed to publish error outbound: %v", pubErr))
		}
		return err
	}
	// 发布完成事件
	outBound := state.BuildEvent()
	outBound.Type = messages.EventFinished
	outBound.Message = &messages.Message{
		Role: messages.RoleSystem,
	}
	if pubErr := m.bus.PushEvent(ctx, outBound); pubErr != nil {
		m.log(ctx, messages.LogLevelError, "manager", fmt.Sprintf("Failed to publish error outbound: %v", pubErr))
	}
	return err
}

// agentSteer 把附加输入注入当前运行轮次。
// steer 是控制输入，不创建独立 SessionTurn；否则历史里会出现一条有问无答的轮次。
func (m *Manager) agentSteer(ctx context.Context, state *common.AgentMessage) {
	msg := state.Input
	agent := m.defaultAgent
	m.sessionAgentMux.Lock()
	agentName := m.sessionAgent[state.SessionID]
	m.sessionAgentMux.Unlock()
	if agentName != "" {
		if ag, exists := m.agents[agentName]; exists {
			agent = ag
		} else {
			m.log(ctx, messages.LogLevelWarn, "manager", fmt.Sprintf("Target agent '%s' not found, using default", msg.AgentName))
		}
	}

	// 入站路径转换：本地路径 -> 宿主机路径（LLM 可见）
	m.mapMediaToContainer(agent.AgentID(), state.Input)

	// 使用 Agent 处理消息
	if err := agent.Steer(ctx, state); err != nil {
		// 同时发布 OutboundMessage，确保调用方能收到响应不会卡住
		outBound := state.BuildEvent()
		outBound.Type = messages.EventError
		outBound.Message = &messages.Message{
			Role:    messages.RoleSystem,
			Content: "失败：" + err.Error(),
		}
		if pubErr := m.bus.PushEvent(ctx, outBound); pubErr != nil {
			m.log(ctx, messages.LogLevelError, "manager", fmt.Sprintf("Failed to publish error outbound: %v", pubErr))
		}
	}
}

// agentUIEventSteer 把页面事件作为普通 user input 注入当前正在运行的 turn。
//
// 这里不单独保存 SessionTurn：事件会随当前 Codex turn 的 userMessage item 落库，
// 历史回放再把它还原成界面事件工具步骤。
func (m *Manager) agentUIEventSteer(ctx context.Context, state *common.AgentMessage) bool {
	agent := m.defaultAgent
	m.sessionAgentMux.Lock()
	agentName := m.sessionAgent[state.SessionID]
	m.sessionAgentMux.Unlock()
	if agentName != "" {
		if ag, exists := m.agents[agentName]; exists {
			agent = ag
		}
	}
	if agent == nil {
		return false
	}
	if err := agent.Steer(ctx, state); err != nil {
		slog.Warn("UI event steer failed; queued as next turn", "sessionID", state.SessionID, "error", err)
		return false
	}
	return true
}

// handleAgentEvent 处理 Agent 事件，转发到消息总线
// 使用 firstStart 标记确保每个请求只发送一次 start 状态
func (m *Manager) handleAgentEvent(ctx context.Context, event *messages.Event, seq int, agentName string) {
	event.ChunkIndex = seq
	// 非交互渠道无法作答结构化提问：直接以空答案落掉，事件照常下发供展示。
	if event.Type == messages.EventUserInput && event.Message != nil && event.Message.UserInput != nil {
		channel := ""
		if event.Sender != nil {
			channel = event.Sender.Channel
		}
		m.mu.RLock()
		interactive := m.interactiveChannels[channel]
		m.mu.RUnlock()
		if !interactive {
			if ag, exists := m.agents[agentName]; exists {
				if err := ag.AnswerUserInput(event.Message.UserInput.ID, nil); err != nil {
					slog.Error("auto skip user input failed", "error", err.Error(), "sessionID", event.SessionID())
				}
			}
		}
	}
	// 出站路径转换：宿主机路径（LLM 产生） -> 本地路径（channel 可用）
	m.mapEventMediaToHost(agentName, event)
	_ = m.bus.PushEvent(ctx, event)
}

// mapMediaToContainer 将入站消息中的本地路径转换为宿主机路径（供 LLM 使用）
func (m *Manager) mapMediaToContainer(agentName string, msg *messages.InputMessage) {
	if mapper, ok := m.pathMapper[agentName]; ok {
		if mapper.IsNoop() || msg == nil {
			return
		}
		for i := range msg.Media {
			if msg.Media[i].URL != "" {
				msg.Media[i].URL = mapper.MoveFileToContainer(msg.Media[i].URL, "/tmp")
			}
		}
	}
}

// mapEventMediaToHost 将出站事件中的宿主机路径转换为本地路径（供 channel 使用）
func (m *Manager) mapEventMediaToHost(agentName string, event *messages.Event) {
	if event == nil || event.Message == nil {
		return
	}
	if mapper, ok := m.pathMapper[agentName]; ok {
		if mapper.IsNoop() {
			return
		}
		for i := range event.Message.Media {
			if event.Message.Media[i].URL != "" {
				event.Message.Media[i].URL = mapper.ToHost(event.Message.Media[i].URL)
			}
		}
	}
}
