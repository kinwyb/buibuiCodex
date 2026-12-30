// Package internal 汇总内部架构的各个功能层，并提供统一的管理入口。
//
// 各功能层各自独立成包：
//
//	db            会话 / 定时任务 / 配置持久化
//	common        消息总线、消息类型与调度基础
//	agents        agent 编排与扩展窗口（会话落库、历史注入、事件恢复 / 对账）
//	agents/tools  本地动态工具（send_file、界面操作工具）
//	channel       通道管理与具体渠道实现
//	cron          定时任务调度、触发路由与 agent 工具
//	delegation    数字分身接入层与任务收敛
//	files         容器路径映射与临时文件回收
//
// Manager 只做装配：按依赖顺序把上述组件串成完整服务，对外提供统一的访问点，
// 并负责 Start / Stop 生命周期。各组件自身的行为仍留在各自包里。
package internal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/agents/codex"
	"github.com/kinwyb/buibuiCodex/internal/agents/ext"
	"github.com/kinwyb/buibuiCodex/internal/agents/remote"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/channel"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/cron"
	"github.com/kinwyb/buibuiCodex/internal/db"
	"github.com/kinwyb/buibuiCodex/internal/delegation"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

// 对齐旧版默认行为：单会话 32 / 全局 1024 排队上限，历史注入 5 轮。
const (
	defaultBusBuffer        = 100
	defaultMaxPendingPerKey = 32
	defaultMaxPendingTotal  = 1024
	defaultHistoryTurns     = 5
)

// Options 是组装 Manager 的依赖与可调参数。零值可用：
// 内部会创建消息总线、空存储与默认扩展，按需再注入数据库、执行器等。
type Options struct {
	// Data 已打开的存储入口；非空时直接复用，Storage 会被忽略。
	// Manager 接管其生命周期，Stop 时关闭。
	Data *db.Data
	// Storage 数据库存储；Data 为空且 Storage 为 nil 时会话 / 定时任务 / 配置退化为空实现。
	// Manager 接管其生命周期，Stop 时关闭。
	Storage db.IStorage
	// Logger 日志器；nil 使用 slog.Default()。
	Logger *slog.Logger
	// BusBuffer 消息总线缓冲大小；<=0 使用默认值 100。
	BusBuffer int
	// Workers 并发处理的会话数；<=0 使用默认值 5。
	Workers int
	// MaxBurstPerKey 同一会话连续处理条数上限；<=0 使用默认值 10。
	MaxBurstPerKey int
	// WorkerLimits 排队上限；每项零值使用旧版默认（单会话 32 / 全局 1024），负数表示不限制。
	WorkerLimits common.WorkerLimits
	// CodexRoot Codex 会话文件根目录（sessions 所在目录），用于新 thread 首轮的历史摘要注入；
	// 为空时按各 agent 工作区推导 <WorkSpace>/root。HistoryTurns 为零时默认 5，负数关闭。
	CodexRoot string
	// HistoryTurns 历史摘要注入的最大轮数。
	HistoryTurns int
	// RecoveryGate 会话恢复扫描门闩：关闭前不扫描待恢复对话，
	// 由上层在 ws / 数字分身执行器就绪后放行；nil 表示立即扫描。
	RecoveryGate <-chan struct{}
	// DelegationTaskObserver 数字分身任务起止回调（如 twin runner 活动上报），可为空。
	DelegationTaskObserver delegation.TaskObserver
}

// ToolRegistrar 既能作为 agent 注册，也支持挂载本地动态工具（*codex.Agent 实现）。
type ToolRegistrar interface {
	common.IAgent
	RegisterTool(namespace, desc string, ts ...tools.Tool)
	RegisterToolGroup(group *tools.ToolGroup)
}

// Manager 是服务运行时的总管理器：组合存储、消息总线、agent 编排、
// 通道、数字分身与界面工具，并统一管理它们的启动与停止。
type Manager struct {
	data            *db.Data
	bus             *common.MessageBus
	agents          *agents.Manager
	channels        *channel.Manager
	cron            *cron.Manager
	delegation      *delegation.Bus // 执行器注册与路由
	tasks           *delegation.Manager
	uiBridge        *tools.UIBridge
	uiApproval      *tools.UIActionApprovalGate
	uiGroup         *tools.ToolGroup
	screenshotGroup *tools.ToolGroup
	supplement      *ext.EventSupplementExtension

	mu          sync.RWMutex
	pathMappers map[string]*files.PathMapper // agentID -> 容器/宿主机路径映射

	lifeMu  sync.Mutex
	started bool
	stopped bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// New 组装完整的运行时管理器。
//
// 装配内容：
//   - 存储：db.Data（会话 / 定时任务 / 配置），无数据库时为空实现；
//   - 总线：common.MessageBus，并注册审批回执的同步入口；
//   - agent：agents.Manager + 会话落库 / 历史 / 元数据 / 事件补充 / 事件恢复 /
//     恢复重跑 / 事件对账扩展；
//   - 通道：channel.Manager（具体渠道通过 InitializeChannels 按配置创建）；
//   - 数字分身：delegation.Bus（执行器在此注册）+ 任务管理器 + 入站接入层
//     （恢复适配层通过 SetDelegationResumer 构造后注入）；
//   - 界面工具：UIBridge、审批门与 ui 工具组，通过 AttachTools 挂到 agent。
func New(opts Options) *Manager {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	bufferSize := opts.BusBuffer
	if bufferSize <= 0 {
		bufferSize = defaultBusBuffer
	}

	data := opts.Data
	if data == nil {
		data = db.NewData(opts.Storage)
	}
	m := &Manager{
		data:        data,
		bus:         common.NewMessageBus(bufferSize),
		pathMappers: make(map[string]*files.PathMapper),
	}
	m.channels = channel.NewManager(m.bus)
	m.cron = cron.NewManager(m.data.Task(), m.bus)
	// 定时任务触发后经渠道入站链路回到常规流程（白名单、数字分身分流等）。
	m.cron.SetInboundRouter(m.channels)
	m.uiApproval = tools.NewUIActionApprovalGate(m.bus)
	m.uiBridge = tools.NewUIBridge()
	m.uiBridge.SetActionApprover(m.uiApproval)
	m.uiBridge.SetAgentTmpDir(m.AgentTmpDir)
	m.uiBridge.SetBus(m.bus)
	m.uiGroup = tools.UIGroup(m.uiBridge)
	m.screenshotGroup = tools.ScreenshotGroup(m.uiBridge)
	// 来源渠道的审批回执经总线 SyncInput 进来，这里转给界面动作审批门认领。
	_ = m.bus.RegisterSyncInput(m.handleSyncInput)

	workerLimits := opts.WorkerLimits
	if workerLimits.MaxPendingPerKey == 0 {
		workerLimits.MaxPendingPerKey = defaultMaxPendingPerKey
	}
	if workerLimits.MaxPendingTotal == 0 {
		workerLimits.MaxPendingTotal = defaultMaxPendingTotal
	}

	m.delegation = delegation.NewBus()
	m.agents = agents.NewManager(m.bus,
		agents.WithLogger(logger),
		agents.WithWorkers(opts.Workers),
		agents.WithMaxBurstPerKey(opts.MaxBurstPerKey),
		agents.WithWorkerLimits(workerLimits),
	)
	var taskOpts []delegation.ManagerOption
	if opts.DelegationTaskObserver != nil {
		taskOpts = append(taskOpts, delegation.WithTaskObserver(opts.DelegationTaskObserver))
	}
	m.tasks = delegation.NewManager(m.channels, m.agents, taskOpts...)
	layer := delegation.New(m.delegation, m.agents, m.channels, logger,
		delegation.WithTaskManager(m.tasks))

	store := m.data.Session()
	reconcile := ext.NewEventReconcileExtension(store, m.agents)
	// m.tasks 同时是数字分身任务的 Recovery 实现：恢复扫描经它确认执行器在线、
	// 重新登记任务并回发结果；执行器恢复适配层由上层通过 SetDelegationResumer 注入。
	recovery := ext.NewSessionRecoveryExtension(store, m.agents,
		ext.WithRecoveryGate(opts.RecoveryGate),
		ext.WithTurnReconciler(reconcile),
		ext.WithDelegationRecovery(m.tasks),
	)
	m.supplement = ext.NewEventSupplementExtension()

	// 扩展顺序即调用顺序：
	// 入站先由数字分身分流；BeforePrompt 先等同会话恢复完成，再落库 / 绑定 thread、注入历史；
	// 事件补充链先补元数据，再跟踪生命周期与自动应答。
	exts := []agents.Extension{
		// 页面事件先转成 ui_event 工具调用，后续扩展（落库/元数据）看到的就是转换后的形态。
		ext.NewUIEventExtension(),
		&agents.ExtensionFuncs{HandleInputFn: layer.Handle},
		recovery,
		ext.NewSessionExtension(store),
	}
	historyTurns := opts.HistoryTurns
	if historyTurns == 0 {
		historyTurns = defaultHistoryTurns
	}
	if historyTurns > 0 {
		exts = append(exts, ext.NewHistoryExtension(opts.CodexRoot, store, historyTurns))
	}
	exts = append(exts,
		ext.NewMetadataExtension(),
		m.supplement,
		ext.NewEventRecoveryExtension(),
		reconcile,
	)
	m.agents.RegisterExtension(exts...)
	return m
}

// DB 返回存储入口。
func (m *Manager) DB() *db.Data { return m.data }

// Bus 返回消息总线。
func (m *Manager) Bus() *common.MessageBus { return m.bus }

// Agents 返回 agent 管理器。
func (m *Manager) Agents() *agents.Manager { return m.agents }

// Channels 返回通道管理器。
func (m *Manager) Channels() *channel.Manager { return m.channels }

// CronManager 返回定时任务管理器，供管理端配置任务。
func (m *Manager) CronManager() *cron.Manager { return m.cron }

// Delegation 返回数字分身执行器总线；WebSocket 等执行器在此注册。
func (m *Manager) Delegation() *delegation.Bus { return m.delegation }

// DelegationTasks 返回数字分身任务管理器。
func (m *Manager) DelegationTasks() *delegation.Manager { return m.tasks }

// SetDelegationTaskObserver 设置数字分身任务起止观察者（构造后注入，如本机 runner 空闲关闭）。
func (m *Manager) SetDelegationTaskObserver(observer delegation.TaskObserver) {
	if m == nil || m.tasks == nil {
		return
	}
	m.tasks.SetTaskObserver(observer)
}

// BindRemoteAgents 绑定本机 agent 连接中心：未显式指定 agent 时按用户解析默认本机 profile。
func (m *Manager) BindRemoteAgents(hub *remote.Hub) {
	if m == nil || m.agents == nil || hub == nil {
		return
	}
	m.agents.SetUserDefaultAgentResolver(hub.DefaultAgentID)
}

// RegisterRemoteAgent 实现 remote.Registrar：本机 agent 只挂服务端界面工具（反向 tool.call），
// 不挂 send_file 与定时任务——本机产出的文件通过 /ws/agent/files 上传换 fileID。
func (m *Manager) RegisterRemoteAgent(agent *remote.Agent) {
	if m == nil || agent == nil {
		return
	}
	// 断线宽限期重连会复用同一个 remote.Agent 重新注册；工具组只挂一次，避免重复追加。
	if len(agent.ToolDefinitions()) == 0 {
		agent.RegisterToolGroup(m.uiGroup)
		agent.RegisterToolGroup(m.screenshotGroup)
	}
	m.agents.RegisterAgent(agent, false)
}

// UnregisterRemoteAgent 实现 remote.Registrar：本机连接断开时注销其全部 profile。
func (m *Manager) UnregisterRemoteAgent(agentID string) {
	if m == nil || m.agents == nil {
		return
	}
	m.agents.UnregisterAgent(agentID)
}

// SetDelegationResumer 注入数字分身执行器恢复适配层（ws / twinrunner 等）。
// 适配层通常依赖 Bus() / Agents()，只能在 New 之后创建，因此走构造后注入；
// 需要在恢复扫描门闩放行前调用，未注入时重启恢复无法重新投递任务。
func (m *Manager) SetDelegationResumer(resumer delegation.Resumer) {
	m.tasks.SetResumer(resumer)
}

// UIBridge 返回界面工具桥；ws 服务就绪后调用 SetTransport 注入传输层。
func (m *Manager) UIBridge() *tools.UIBridge { return m.uiBridge }

// UIApproval 返回界面动作审批门；ws 的审批入口调用 Resolve 认领界面动作审批。
func (m *Manager) UIApproval() *tools.UIActionApprovalGate { return m.uiApproval }

// InitializeChannels 按配置初始化通道并应用会话绑定。
func (m *Manager) InitializeChannels(ctx context.Context, cfg *channel.ChannelsConfig) error {
	return m.channels.InitializeFromConfig(ctx, cfg)
}

// InitFromConfig 按配置创建、挂载工具、设置路径映射并注册所有 Codex agent。
//
// 各 agent 的 app-server 进程由 Manager.Start 统一调用 Init 启动，
// 这样恢复扫描与事件对账开始时客户端已经就绪。
func (m *Manager) InitFromConfig(cfg *agents.ManagerConfig) error {
	if cfg == nil {
		return errors.New("agent config is nil")
	}
	if cfg.Workspace == "" {
		return errors.New("workspace is required")
	}
	if len(cfg.Agents) == 0 {
		return errors.New("no agents in config")
	}

	names := make([]string, 0, len(cfg.Agents))
	for _, agentCfg := range cfg.Agents {
		if agentCfg == nil || agentCfg.Name == "" {
			return errors.New("agent name is required")
		}
		if slices.Contains(names, agentCfg.Name) {
			return fmt.Errorf("agent name [%s] is duplicated", agentCfg.Name)
		}
		names = append(names, agentCfg.Name)
	}

	defaultName := cfg.Agent
	if defaultName == "" {
		defaultName = names[0]
	} else if !slices.Contains(names, defaultName) {
		return fmt.Errorf("default agent [%s] not found", defaultName)
	}

	for _, name := range names {
		resolved, err := cfg.ResolveAgentConfig(name)
		if err != nil {
			return err
		}
		workspaceDir := filepath.Join(resolved.WorkSpace, "workspace")
		tmpDir := filepath.Join(resolved.WorkSpace, "tmp")
		if err := os.MkdirAll(workspaceDir, 0755); err != nil {
			return fmt.Errorf("create agent workspace %s: %w", name, err)
		}
		if err := os.MkdirAll(tmpDir, 0755); err != nil {
			return fmt.Errorf("create agent tmp dir %s: %w", name, err)
		}
		m.SetPathMapper(resolved.Name, files.NewPathMapper(&files.PathMapConfig{
			Mappings: []files.PathMapping{
				{Host: workspaceDir, Container: "/workspace"},
				{Host: tmpDir, Container: "/tmp"},
			},
		}))
		ag := codex.NewAgent(resolved)
		m.AttachTools(ag)
		m.Agents().RegisterAgent(ag, resolved.Name == defaultName)
	}
	return nil
}

// MarkInteractive 标记具备结构化提问作答能力的渠道（如 ws 前端）。
// 其余渠道收到 user_input 时会自动以空答案落掉，避免 turn 挂死。
func (m *Manager) MarkInteractive(channel string) {
	m.supplement.MarkInteractive(channel)
}

// SetPathMapper 设置指定 agent 的容器/宿主机路径映射。
// 映射同时交给 agents.Manager 用于媒体路径转换，以及界面工具用于 *.page 落盘。
func (m *Manager) SetPathMapper(agentID string, mapper *files.PathMapper) {
	if agentID == "" {
		return
	}
	m.mu.Lock()
	m.pathMappers[agentID] = mapper
	m.mu.Unlock()
	m.agents.SetPathMapper(agentID, mapper)
}

// PathMapper 返回指定 agent 的路径映射；未配置时返回 nil。
func (m *Manager) PathMapper(agentID string) *files.PathMapper {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.pathMappers[agentID]
}

// AgentTmpDir 返回 agent 容器里 /tmp 对应的宿主机目录。
// 界面工具把 *.page 的超大 rows 写到这里，模型在容器内按 /tmp/... 读取。
func (m *Manager) AgentTmpDir(agentID string) (string, bool) {
	return tmpDirOf(m.PathMapper(agentID))
}

// AgentFS 返回某个 agent 工作区的容器视角文件视图，供 Web 前端浏览、上传、删除。
//
// 视图按该 agent 的路径映射构造：容器里的 /workspace、/tmp 各自对应宿主机目录。
// 越界与软链接逃逸由 files.AgentFS 判定；agent 未配置路径映射时返回 false。
func (m *Manager) AgentFS(agentID string) (*files.AgentFS, bool) {
	mapper := m.PathMapper(agentID)
	if mapper.IsNoop() {
		return nil, false
	}
	return files.NewAgentFS(mapper.Mappings()), true
}

// AttachTools 给 agent 挂载基础工具（send_file）、界面工具组（ui_observe / ui_act / ui_navigate）、
// 按需截图工具组（screenshot）与定时任务工具组（task_add / task_list / task_delete）。
func (m *Manager) AttachTools(agent ToolRegistrar) {
	if agent == nil {
		return
	}
	agent.RegisterTool("base", "提供运行所需的基础操作",
		tools.NewSendFileTool(m.bus, m.PathMapper(agent.AgentID())))
	agent.RegisterToolGroup(m.uiGroup)
	agent.RegisterToolGroup(m.screenshotGroup)
	if m.cron != nil {
		agent.RegisterToolGroup(m.cron.Tools())
	}
}

// ResolveApproval 把会话维度的审批决定交给界面动作审批门。
// handled=false 表示不属于界面动作，调用方应继续走 agent 自带的审批。
func (m *Manager) ResolveApproval(sessionID string, approvalID any, decision string) (bool, error) {
	return m.uiApproval.Resolve(sessionID, approvalID, decision)
}

// handleSyncInput 处理渠道回传的同步输入事件（来源渠道上的界面动作审批回执）。
func (m *Manager) handleSyncInput(_ context.Context, event *messages.InputEvent) (*messages.InputEventResult, error) {
	if event == nil {
		return nil, nil
	}
	result := &messages.InputEventResult{
		InputEventID: event.InputEventID,
		ApprovalID:   event.ApprovalID,
	}
	if event.EventType != messages.InputEventTypeApproval || event.Sender == nil {
		return result, nil
	}
	decision := event.ApprovalResult
	if decision == "" {
		if event.ApprovalDecision {
			decision = string(messages.ApprovalAccept)
		} else {
			decision = string(messages.ApprovalReject)
		}
	}
	handled, err := m.uiApproval.ResolveUIApproval(
		event.Sender.Channel, event.Sender.ChatID, event.Sender.SenderID, event.ApprovalID, decision)
	if err != nil {
		return result, err
	}
	result.ApprovalRecived = handled
	return result, nil
}

// Start 启动各组件：agent 调度与后台扩展 → 数字分身结果收敛与临时文件回收 → 通道 → 定时任务。
func (m *Manager) Start(ctx context.Context) error {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	if m.started {
		return errors.New("manager already started")
	}

	m.ctx, m.cancel = context.WithCancel(ctx)
	if err := m.agents.Start(m.ctx); err != nil {
		m.cancel()
		return err
	}

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.tasks.Run(m.ctx, m.bus)
	}()
	if dirs := m.agentTmpDirs(); len(dirs) > 0 {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			files.RunCleanup(m.ctx, dirs...)
		}()
	}

	if err := m.channels.StartAll(m.ctx); err != nil {
		m.cancel()
		_ = m.channels.StopAll()
		_ = m.agents.Stop()
		m.wg.Wait()
		return err
	}
	// 渠道已就绪后再启动定时任务，到点消息可以直接走渠道入站链路。
	if err := m.cron.Start(m.ctx); err != nil {
		m.cancel()
		m.cron.Stop()
		_ = m.channels.StopAll()
		_ = m.agents.Stop()
		m.wg.Wait()
		return err
	}
	m.started = true
	return nil
}

// Stop 逆序停止：定时任务 → 通道 → agent（含后台扩展）→ 数字分身 / 清理协程，最后关闭总线与存储。
// Stop 可重复调用，未启动时也会释放总线与存储。
func (m *Manager) Stop() error {
	m.lifeMu.Lock()
	if m.stopped {
		m.lifeMu.Unlock()
		return nil
	}
	m.stopped = true
	m.started = false
	cancel := m.cancel
	m.lifeMu.Unlock()

	// 先停定时任务，避免关闭过程中再触发新的入站消息。
	if m.cron != nil {
		m.cron.Stop()
	}
	if cancel != nil {
		cancel()
	}
	channelErr := m.channels.StopAll()
	agentErr := m.agents.Stop()
	m.wg.Wait()
	_ = m.bus.Close()
	m.data.Close()
	return errors.Join(channelErr, agentErr)
}

func (m *Manager) agentTmpDirs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	dirs := make([]string, 0, len(m.pathMappers))
	for _, mapper := range m.pathMappers {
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
