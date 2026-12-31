package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/proc"
	"github.com/kinwyb/buibuiCodex/internal/agents/codex/proc/docker"
	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

var errAgentStopping = errors.New("agent is stopping")

// defaultConcurrentTools 同一 agent 同时执行的动态工具上限。
const defaultConcurrentTools = 4

var _ common.IAgent = (*Agent)(nil)

// Agent 是单个 Codex agent 实例：负责 app-server 进程与客户端生命周期，
// 以及本地 thread / turn 的运行态。
//
// Agent 不管理会话生命周期：会话与 thread 的绑定、历史与恢复由上层负责。
// 上层通过输入消息的 thread_id 指定本轮使用的 thread；未指定时 Agent 新建 thread
// 并把新 thread ID 回写到输入元数据，供上层绑定。
type Agent struct {
	cfg     *common.AgentConfig
	process proc.Process
	tools   *tools.Registry

	initMu sync.Mutex
	client *client
	isInit bool

	// lifeMu 只保护 Agent 自身的启动/停止生命周期。
	lifeMu          sync.Mutex
	stopping        bool
	activeTurns     int
	drainCh         chan struct{}
	stopSignal      context.Context
	stopSignalClose context.CancelFunc
	stopDrain       time.Duration
	stopForceWait   time.Duration

	// toolSem 限制同一 agent 同时执行的动态工具数量。工具会等待浏览器回执、
	// 人工审批或远程下载，不能占用 RPC 读循环，也不能无限并发。
	toolSem chan struct{}

	// runMu 保护本地运行中的 turn、挂起的服务端请求与 run→root turn 映射。
	runMu     sync.Mutex
	turns     map[string]*localTurn           // sessionID -> 运行中的 turn
	pending   map[string]*common.AgentMessage // 挂起的审批/询问 requestID -> 发起该请求的消息
	turnRoots map[string]string               // runTurnID -> 逻辑 turn ID

	// rawHandler 由 agents.Manager 注册时注入，用于全量原始协议事件落库。
	rawHandlerMu sync.RWMutex
	rawHandler   common.RawEventHandler

	// unknownResolver 由 agents.Manager 注册时注入，用于给无法路由到运行中 turn 的事件重建状态。
	unknownResolverMu sync.RWMutex
	unknownResolver   common.UnknownTurnStateResolver
}

// localTurn 是本地正在运行的一个 turn。
type localTurn struct {
	thread *Thread
	turn   *Turn
	state  *common.AgentMessage
}

// NewAgent 创建 Agent
func NewAgent(cfg *common.AgentConfig) *Agent {
	a := &Agent{
		cfg:           cfg,
		tools:         tools.NewRegistry(),
		turns:         make(map[string]*localTurn),
		pending:       make(map[string]*common.AgentMessage),
		turnRoots:     make(map[string]string),
		stopDrain:     30 * time.Second,
		stopForceWait: 5 * time.Second,
		toolSem:       make(chan struct{}, defaultConcurrentTools),
	}
	a.resetStopSignal()
	return a
}

func (a *Agent) resetStopSignal() {
	a.stopSignal, a.stopSignalClose = context.WithCancel(context.Background())
}

func (a *Agent) beginTurn() error {
	a.lifeMu.Lock()
	defer a.lifeMu.Unlock()
	if a.stopping {
		return errAgentStopping
	}
	a.activeTurns++
	return nil
}

func (a *Agent) endTurn() {
	a.lifeMu.Lock()
	defer a.lifeMu.Unlock()
	if a.activeTurns > 0 {
		a.activeTurns--
	}
	if a.stopping && a.activeTurns == 0 && a.drainCh != nil {
		close(a.drainCh)
		a.drainCh = nil
	}
}

func (a *Agent) AgentID() string {
	return a.cfg.Name
}

// Info 返回 agent 展示信息，供 agent.list 按用户过滤与展示。
func (a *Agent) Info() common.AgentInfo {
	info := common.AgentInfo{ID: a.AgentID(), Kind: "codex"}
	if a.cfg != nil {
		info.Description = a.cfg.Description
	}
	return info
}

// WorkSpace 返回 agent 工作区根目录（宿主机路径），历史摘要读取等上层能力据此定位 codex 数据。
func (a *Agent) WorkSpace() string {
	if a.cfg == nil {
		return ""
	}
	return a.cfg.WorkSpace
}

// SetRawEventHandler 注册原始协议事件回调（由 agents.Manager 注册时接入）。
func (a *Agent) SetRawEventHandler(handler common.RawEventHandler) {
	a.rawHandlerMu.Lock()
	a.rawHandler = handler
	a.rawHandlerMu.Unlock()
}

func (a *Agent) currentRawEventHandler() common.RawEventHandler {
	a.rawHandlerMu.RLock()
	defer a.rawHandlerMu.RUnlock()
	return a.rawHandler
}

// SetUnknownTurnStateResolver 注册未知 turn 状态解析器（由 agents.Manager 注册时接入）。
func (a *Agent) SetUnknownTurnStateResolver(resolver common.UnknownTurnStateResolver) {
	a.unknownResolverMu.Lock()
	a.unknownResolver = resolver
	a.unknownResolverMu.Unlock()
}

func (a *Agent) currentUnknownTurnStateResolver() common.UnknownTurnStateResolver {
	a.unknownResolverMu.RLock()
	defer a.unknownResolverMu.RUnlock()
	return a.unknownResolver
}

// RegisterTool 在指定命名空间下注册本地动态工具，模型通过 item/tool/call 调用。
func (a *Agent) RegisterTool(namespace, desc string, ts ...tools.Tool) {
	if a.tools == nil {
		a.tools = tools.NewRegistry()
	}
	a.tools.Register(namespace, desc, ts...)
}

// RegisterToolGroup 注册整组动态工具。
func (a *Agent) RegisterToolGroup(group *tools.ToolGroup) {
	if a.tools == nil {
		a.tools = tools.NewRegistry()
	}
	a.tools.RegisterGroup(group)
}

// dynamicTools 把已注册的工具组转成 codex thread/start 需要的动态工具描述。
func (a *Agent) dynamicTools() []rpcitem.DynamicTool {
	if a.tools == nil {
		return nil
	}
	groups := a.tools.Groups()
	if len(groups) == 0 {
		return nil
	}
	ret := make([]rpcitem.DynamicTool, 0, len(groups))
	for _, group := range groups {
		dt := rpcitem.DynamicTool{
			Type:        "namespace",
			Name:        "heldiam" + group.Namespace,
			Description: group.Desc,
		}
		for _, t := range group.Tools {
			dt.Tools = append(dt.Tools, rpcitem.ToolDescription{
				Type:         "function",
				Name:         t.Name(),
				Description:  t.Description() + "【注意】调用时请指定正确的命名空间[" + dt.Name + "]",
				DeferLoading: false,
				InputSchema:  t.Parameters(),
			})
		}
		ret = append(ret, dt)
	}
	return ret
}

// Init 启动 app-server 进程并建立客户端连接，Stop 之后可以重新 Init。
func (a *Agent) Init() error {
	if a.cfg == nil {
		return errors.New("agent config is nil")
	}
	if a.cfg.DockerImage == "" {
		return errors.New("docker image is required")
	}
	// 允许 Stop 后重新 Init；正常运行时这里不会改变状态。
	a.lifeMu.Lock()
	a.stopping = false
	a.activeTurns = 0
	a.drainCh = nil
	a.resetStopSignal()
	a.lifeMu.Unlock()
	return a.initProcess()
}

// initProcess 确保进程与客户端可用；连接已断开时重建。
func (a *Agent) initProcess() error {
	// Stop 之后禁止重建（Init 会先显式重置 stopping 再走到这里）。
	a.lifeMu.Lock()
	stopping := a.stopping
	a.lifeMu.Unlock()
	if stopping {
		return errAgentStopping
	}
	a.initMu.Lock()
	defer a.initMu.Unlock()
	if a.isInit {
		if a.client != nil {
			select {
			case <-a.client.Done():
				// 与 app-server 的连接已死（容器重启 / 网络断开）：关掉旧 client 往下重建。
				// 容器若还在运行，proc.Start 会按名字复用；已退出则重新创建。
				slog.Warn("codex app-server connection lost, rebuilding client", "agent", a.cfg.Name)
				_ = a.client.Close()
			default:
				return nil
			}
		}
		a.isInit = false
	}
	// docker容器运行方式
	startParam := docker.StartParam{
		ContainerName: "codex_" + a.cfg.Name,
		ImageName:     a.cfg.DockerImage,
		WorkSpace:     filepath.Join(a.cfg.WorkSpace, "workspace"),
		TmpSpace:      filepath.Join(a.cfg.WorkSpace, "tmp"),
		CodexHome:     filepath.Join(a.cfg.WorkSpace, "root"),
		APIBaseURL:    a.cfg.Provider.APIBaseURL,
		SkillDir:      a.cfg.SkillDir,
		ModelProvider: a.cfg.ProviderName,
		Env: []string{
			"OPENAI_API_KEY_" + a.cfg.ProviderName + "=" + a.cfg.Provider.APIKey,
			"RUST_LOG=debug",
		},
		MCP:            make(map[string]docker.MCPServerConfig),
		ModelProviders: make(map[string]docker.ModelProvider),
		Memories:       a.cfg.EnableMemory,
	}
	startParam.ModelProviders[a.cfg.ProviderName] = docker.ModelProvider{
		BaseURL:            a.cfg.Provider.APIBaseURL,
		EnvKey:             "OPENAI_API_KEY_" + a.cfg.ProviderName,
		Name:               a.cfg.ProviderName,
		SupportsWebsockets: new(false),
	}

	for k, v := range a.cfg.MCPProvider {
		mcpServer := docker.MCPServerConfig{
			Args:    v.Args,
			Env:     v.Env,
			Headers: v.Headers,
		}
		if v.Command != "" {
			mcpServer.Command = new(v.Command)
		}
		if v.URL != "" {
			mcpServer.URL = new(v.URL)
		}
		if v.Auth != "" {
			mcpServer.Headers = make(map[string]string)
			mcpServer.Headers["Authorization"] = "Bearer " + v.Auth
		}
		startParam.MCP[k] = mcpServer
	}

	pm, err := proc.NewSafeProc(startParam)
	if err != nil {
		err = fmt.Errorf("proc new fail: %w", err)
		slog.Error(err.Error())
		return err
	}

	// 设置 10 秒启动超时
	startCtx, startCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer startCancel()
	startResult, err := pm.Start(startCtx)
	if err != nil {
		return fmt.Errorf("codex 进程启动失败: %w", err)
	}
	a.process = pm
	// 2. 初始化 Client 并建立 WebSocket 连接
	clientObj, err := NewClient(startResult.WsUrl, startResult.Token)
	if err != nil {
		return fmt.Errorf("连接 app-server 失败: %w", err)
	}
	clientObj.RegisterDefaultEventHandler(a.clientEvent)
	a.client = clientObj
	a.isInit = true
	// 禁用默认的图片生成skill
	skill := NewSkill(clientObj)
	if skillErr := skill.Disable(context.Background(), "/root/.codex/skills/.system/imagegen/SKILL.md"); skillErr != nil {
		slog.Error("disable system imagegen skill failed", "error", skillErr)
	}
	return nil
}

func (a *Agent) currentClient() *client {
	a.initMu.Lock()
	defer a.initMu.Unlock()
	return a.client
}

// Skills 返回该 Agent 的 Codex 实例实际加载的技能。
func (a *Agent) Skills(ctx context.Context) ([]messages.Skill, error) {
	if err := a.initProcess(); err != nil {
		return nil, err
	}
	clientObj := a.currentClient()
	if clientObj == nil {
		return nil, errors.New("codex client is not initialized")
	}
	items, err := NewSkill(clientObj).List(ctx, "/workspace")
	if err != nil {
		return nil, err
	}
	skills := make([]messages.Skill, 0, len(items))
	for _, item := range items {
		displayName := ""
		if item.Interface != nil {
			displayName = item.Interface.DisplayName
		}
		skills = append(skills, messages.Skill{
			Name:             item.Name,
			DisplayName:      displayName,
			Description:      item.Description,
			ShortDescription: item.ShortDescription,
			Path:             item.Path,
			Scope:            item.Scope,
			Enabled:          item.Enabled,
		})
	}
	return skills, nil
}

// Prompt 在本地 thread 上执行一轮对话，事件通过 state.EventHandler 下发，turn 结束后返回。
func (a *Agent) Prompt(ctx context.Context, state *common.AgentMessage) error {
	if state == nil || state.Input == nil {
		return errors.New("agent message is nil")
	}
	if err := a.beginTurn(); err != nil {
		return err
	}
	defer a.endTurn()

	if err := a.initProcess(); err != nil {
		return err
	}
	clientObj := a.currentClient()
	if clientObj == nil {
		return errors.New("codex client is not initialized")
	}

	thread, err := a.openThread(ctx, clientObj, state.Input)
	if err != nil {
		return err
	}
	// 确定本轮 thread 后立即通知上层绑定，保证本轮内的 MCP 工具调用能按 threadId 反查会话用户。
	if state.ThreadHandler != nil {
		state.ThreadHandler(thread.ThreadID())
	}

	turn, err := thread.Turn()
	if err != nil {
		return fmt.Errorf("thread build turn fail: %w", err)
	}

	completed := make(chan error, 1)
	finish := func(err error) {
		select {
		case completed <- err:
		default:
		}
	}
	turn.RegisterEventHandler(a.turnEventHandler(state, finish))

	inputs := a.buildInput(turn, state.Input)
	opts := []TurnStartOptions{
		TurnStartWithSandboxPolicy(rpcitem.SandboxPolicy{
			Type:          rpcitem.SandboxPolicyTypeDangerFullAccess,
			NetworkAccess: true,
		}),
		TurnStartWithApprovalPolicy(rpcitem.Never),
	}
	// 会话恢复续跑：把新 turn 挂回原逻辑 turn，并在 start 前就带上逻辑 TurnID，
	// 避免 turn/started 等早到事件只能拿到新的 RunTurnID。
	if meta := state.Input.Metadata; meta != nil {
		if recoveryTurnID := meta.GetString(messages.MetaDataRecoveryTurnID); recoveryTurnID != "" {
			meta.SetValue(messages.MetaDataRootTurnID, recoveryTurnID)
			opts = append(opts, TurnStartWithRecoveryLink(recoveryTurnID, recoveryTurnID))
		}
	}
	if err := turn.Start(ctx, inputs, opts...); err != nil {
		return fmt.Errorf("turn start fail: %w", err)
	}
	// 回写逻辑 TurnID（首次问答的 codex turn ID，恢复时沿用原值）与实际 RunTurnID：
	// 上层会话扩展据此按旧语义保存 TurnID / RunTurnID。
	meta := state.Input.Metadata
	if meta == nil {
		meta = messages.NewMetaData()
		state.Input.Metadata = meta
	}
	rootTurnID := turn.RootTurnID()
	if recoveryTurnID := meta.GetString(messages.MetaDataRecoveryTurnID); recoveryTurnID != "" {
		rootTurnID = recoveryTurnID
	}
	if rootTurnID == "" {
		rootTurnID = turn.TurnID()
	}
	meta.SetValue(messages.MetaDataTurnID, turn.TurnID())
	meta.SetValue(messages.MetaDataRootTurnID, rootTurnID)
	a.runMu.Lock()
	if a.turnRoots == nil {
		a.turnRoots = make(map[string]string)
	}
	a.turnRoots[turn.TurnID()] = rootTurnID
	a.runMu.Unlock()

	lt := &localTurn{thread: thread, turn: turn, state: state}
	a.registerTurn(state.SessionID, lt)
	defer a.unregisterTurn(state.SessionID, lt)

	select {
	case err = <-completed:
	case <-ctx.Done():
		// 服务停机时 m.ctx 被取消：不再无限等待 app-server 收尾，交给 Stop 中断 turn。
		state.Interrupted = true
		err = ctx.Err()
	case <-a.stopSignal.Done():
		// 只有 Stop 超时或强制退出时才会触发。正常关闭会等待 turn 自己完成。
		state.Interrupted = true
		err = errAgentStopping
	}
	return err
}

// openThread 打开本轮使用的本地 thread：指定了 thread_id 就恢复，否则新建。
//
// thread 订阅会一直保留在 client 上（与旧版一致）：同一 thread 后续到达的迟到/未知 turn 事件
// 走 SubUnknowTurnEvent，交给上层按历史轮次重建状态后再处理。
func (a *Agent) openThread(ctx context.Context, clientObj *client, input *messages.InputMessage) (*Thread, error) {
	thread := clientObj.Thread()
	thread.SubUnknowTurnEvent(a.unknownTurnEventHandler)
	threadID := strings.TrimSpace(input.ThreadID())
	if threadID != "" {
		if _, err := thread.ResumeWithThread(ctx, threadID); err != nil {
			// 会话最近使用的 thread 可能已被清理（如容器/rollout 重建）：
			// 自动选中的 thread 恢复失败时回退新建，显式指定的 thread 仍按旧语义报错。
			if isAutoThread(input) && isNoRolloutError(err) {
				slog.Warn("auto-selected thread has no rollout, creating a new one",
					"threadID", threadID, "error", err)
				if input.Metadata != nil {
					input.Metadata.SetThreadID("")
				}
				return a.startThread(ctx, clientObj, input)
			}
			return nil, fmt.Errorf("恢复 thread %s 失败: %w", threadID, err)
		}
		return thread, nil
	}
	return a.startThread(ctx, clientObj, input)
}

// isAutoThread 判断 thread_id 是否由上层从会话最近记录中自动选出。
func isAutoThread(input *messages.InputMessage) bool {
	return input != nil && input.Metadata != nil && input.Metadata.GetBool(messages.MetaDataAutoThread)
}

func isNoRolloutError(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "no rollout found for thread id")
}

// startThread 新建一个 thread，并把新 thread ID 回写给上层会话层绑定。
func (a *Agent) startThread(ctx context.Context, clientObj *client, input *messages.InputMessage) (*Thread, error) {
	thread := clientObj.Thread()
	thread.SubUnknowTurnEvent(a.unknownTurnEventHandler)
	cfg := &rpcitem.ThreadConfig{
		Model:          a.cfg.Model,
		OpenAIBaseURL:  a.cfg.Provider.APIBaseURL,
		OpenAIAPIKey:   a.cfg.Provider.APIKey,
		ModelProviders: make(map[string]rpcitem.ModelProviderInfo),
	}
	cfg.ModelProviders[a.cfg.ProviderName] = rpcitem.ModelProviderInfo{
		BaseURL:            a.cfg.Provider.APIBaseURL,
		EnvKey:             "OPENAI_API_KEY_" + a.cfg.ProviderName,
		Name:               a.cfg.ProviderName,
		SupportsWebsockets: new(false),
	}
	opts := []ThreadStartOption{
		ThreadStartWithConfig(cfg),
		ThreadStartWithSendbox(rpcitem.SandboxModeDangerFullAccess),
		ThreadStartWithModelProvider(a.cfg.ProviderName),
	}
	if dts := a.dynamicTools(); len(dts) > 0 {
		opts = append(opts, ThreadStartWithDynamicTool(dts...))
	}
	if a.cfg.Description != "" {
		opts = append(opts, ThreadStartWithInstructions(a.cfg.Description))
	}
	workspace := filepath.Join(a.cfg.WorkSpace, "workspace")
	params := NewThreadStartParam(workspace, opts...)
	threadID, err := thread.Start(ctx, *params)
	if err != nil {
		return nil, fmt.Errorf("threadStart fail: %w", err)
	}
	slog.Debug("thread started", "threadID", threadID)
	// 新建的 thread ID 回写给上层会话层绑定
	if input.Metadata == nil {
		input.Metadata = messages.NewMetaData()
	}
	input.Metadata.SetThreadID(threadID)
	return thread, nil
}

func (a *Agent) registerTurn(sessionID string, lt *localTurn) {
	a.runMu.Lock()
	if a.turns == nil {
		a.turns = make(map[string]*localTurn)
	}
	a.turns[sessionID] = lt
	a.runMu.Unlock()
}

func (a *Agent) unregisterTurn(sessionID string, lt *localTurn) {
	a.runMu.Lock()
	if a.turns[sessionID] == lt {
		delete(a.turns, sessionID)
	}
	for key, state := range a.pending {
		if state == lt.state {
			delete(a.pending, key)
		}
	}
	a.runMu.Unlock()
}

func (a *Agent) buildInput(turn *Turn, message *messages.InputMessage, inputs ...rpcitem.InputItem) []rpcitem.InputItem {
	result := inputs
	for _, skill := range message.Skills {
		result = turn.BuildInputWithSkill(skill.Name, skill.Path, result...)
	}
	if message.Content != "" {
		result = turn.BuildInputWithText(message.Content, result...)
	}
	for _, item := range message.Media {
		if item.Type == messages.MediaTypeImage {
			if item.URL != "" {
				if strings.HasPrefix(item.URL, "http") {
					result = turn.BuildInputWithImage(item.URL, result...)
				} else {
					result = turn.BuildInputWithLocalImage(item.URL, result...)
				}
			} else if item.Base64 != "" {
				result = turn.BuildInputWithImage("data:"+item.MimeType+";base64,"+item.Base64, result...)
			}
		} else if item.Type == messages.MediaTypeFile {
			// metadata 可能为空：外部渠道未必填 filename，缺了就按路径末段或随机名兜底。
			filename := ""
			if item.Metadata != nil {
				filename = item.Metadata.FileName()
			}
			if filename == "" && item.URL != "" && !strings.HasPrefix(item.URL, "http") {
				filename = filepath.Base(item.URL)
			}
			if filename == "" {
				filename = uuid.NewV4().String()
			}
			if item.URL != "" {
				result = turn.BuildInputWithText(rpcitem.FileInputText(filename, item.URL), result...)
			}
		}
	}
	// 回复语言指令放在最后一条：取值已在入口校验，回显侧按前缀过滤，不会出现在用户消息里
	if message.Metadata != nil {
		if locale := message.Metadata.Locale(); locale != "" {
			if language, ok := messages.LocaleLanguages[locale]; ok {
				result = turn.BuildInputWithText(rpcitem.LocaleInputText(language), result...)
			}
		}
	}
	return result
}

// RequestBelongsTo 判断挂起的审批/提问请求是否属于指定会话。
func (a *Agent) RequestBelongsTo(requestID any, sessionID string) bool {
	key := fmt.Sprint(requestID)
	a.runMu.Lock()
	state := a.pending[key]
	a.runMu.Unlock()
	return state != nil && state.SessionID == sessionID
}

// Approve 提交审批结果
func (a *Agent) Approve(approvalID any, approve messages.ApprovalDecision) error {
	clientObj := a.currentClient()
	if clientObj == nil {
		return errors.New("codex client is not initialized")
	}
	if err := clientObj.Response(approvalID, &rpcitem.ApprovalResult{Decision: string(approve)}); err != nil {
		slog.Error("response approve request error", "error", err)
		return err
	}
	return nil
}

// AnswerUserInput 提交结构化询问的作答；answers 为空表示跳过全部问题。
func (a *Agent) AnswerUserInput(requestID any, answers map[string][]string) error {
	clientObj := a.currentClient()
	if clientObj == nil {
		return errors.New("codex client is not initialized")
	}
	result := &rpcitem.UserInputResult{Answers: make(map[string]rpcitem.UserInputAnswer, len(answers))}
	for questionID, ans := range answers {
		result.Answers[questionID] = rpcitem.UserInputAnswer{Answers: ans}
	}
	if err := clientObj.Response(requestID, result); err != nil {
		slog.Error("response user input request error", "error", err)
		return err
	}
	return nil
}

// Steer 向运行中的 turn 追加输入
func (a *Agent) Steer(ctx context.Context, state *common.AgentMessage) error {
	if state == nil || state.Input == nil {
		return errors.New("agent message is nil")
	}
	a.runMu.Lock()
	lt, ok := a.turns[state.SessionID]
	a.runMu.Unlock()
	if !ok || lt.turn == nil {
		return fmt.Errorf("no running turn for session %s", state.SessionID)
	}
	inputs := a.buildInput(lt.turn, state.Input)
	if err := lt.turn.Steer(ctx, inputs); err != nil {
		return fmt.Errorf("turn steer fail: %w", err)
	}
	return nil
}

// Cancel 中断指定会话当前运行的 turn
func (a *Agent) Cancel(ctx context.Context, sessionID string) error {
	a.runMu.Lock()
	lt, ok := a.turns[sessionID]
	a.runMu.Unlock()
	if !ok || lt.turn == nil {
		return nil
	}
	return lt.turn.Interrupt(ctx)
}

// Stop 先停止接收新任务，再等待当前活跃 turn 结束；超过宽限期后中断并强制退出。
func (a *Agent) Stop() error {
	a.lifeMu.Lock()
	a.stopping = true
	var drain <-chan struct{}
	if a.activeTurns > 0 {
		ch := make(chan struct{})
		a.drainCh = ch
		drain = ch
	} else {
		closed := make(chan struct{})
		close(closed)
		drain = closed
	}
	a.lifeMu.Unlock()

	timer := time.NewTimer(a.stopDrain)
	defer timer.Stop()
	forced := false
	select {
	case <-drain:
	case <-timer.C:
		slog.Warn("agent stop drain timeout, interrupting active turns")
		ctx, cancel := context.WithTimeout(context.Background(), a.stopForceWait)
		a.interruptActive(ctx)
		cancel()

		// 给 Interrupt 一个短暂的收敛窗口，之后主动解除 Prompt 的等待，
		// 防止 app-server 已经失联时整个进程永远停在 Stop。
		forceTimer := time.NewTimer(a.stopForceWait)
		select {
		case <-drain:
			forceTimer.Stop()
		case <-forceTimer.C:
			forced = true
			slog.Error("agent stop force timeout, abandoning active turns")
			a.stopSignalClose()
		}
	}

	a.initMu.Lock()
	defer a.initMu.Unlock()
	var errs []error
	if a.client != nil {
		errs = append(errs, a.client.Close())
		a.client = nil
	}
	if a.process != nil {
		errs = append(errs, a.process.Stop())
		a.process = nil
	}
	a.isInit = false
	a.runMu.Lock()
	clear(a.turns)
	clear(a.pending)
	clear(a.turnRoots)
	a.runMu.Unlock()
	if forced {
		errs = append(errs, errAgentStopping)
	}
	return errors.Join(errs...)
}

func (a *Agent) interruptActive(ctx context.Context) {
	a.runMu.Lock()
	turns := make([]*Turn, 0, len(a.turns))
	for _, lt := range a.turns {
		if lt.turn != nil {
			turns = append(turns, lt.turn)
		}
	}
	a.runMu.Unlock()
	for _, turn := range turns {
		if err := turn.Interrupt(ctx); err != nil {
			slog.Warn("interrupt active turn failed", "turnID", turn.TurnID(), "error", err.Error())
		}
	}
}

// InspectTurn 恢复 thread 并回读指定 turn 的状态（会话恢复扩展判定用）。
func (a *Agent) InspectTurn(ctx context.Context, threadID, runTurnID string) (*common.TurnState, error) {
	if err := a.initProcess(); err != nil {
		return nil, err
	}
	clientObj := a.currentClient()
	if clientObj == nil {
		return nil, errors.New("codex client is not initialized")
	}
	thread := clientObj.Thread()
	thread.SubUnknowTurnEvent(a.unknownTurnEventHandler)
	resumed, err := thread.ResumeWithThread(ctx, threadID)
	if err != nil {
		return nil, err
	}

	var last *rpcitem.Turn
	for i := len(resumed.Turns) - 1; i >= 0; i-- {
		if resumed.Turns[i].TurnID == runTurnID {
			last = &resumed.Turns[i]
			break
		}
	}
	if last == nil {
		return nil, fmt.Errorf("app-server 中未找到 turn %s", runTurnID)
	}
	state := &common.TurnState{
		Status: last.Status,
		Active: resumed.Status.Type == "active",
		Answer: answerFromTurn(last),
	}
	if last.Error != nil {
		state.Error = last.Error.Message
	}
	return state, nil
}

// ReadTurnSnapshot 回读 app-server 上指定 turn 的状态与 item 事件快照（事件对账用）。
func (a *Agent) ReadTurnSnapshot(ctx context.Context, threadID, turnID string) (*common.TurnSnapshot, error) {
	if err := a.initProcess(); err != nil {
		return nil, err
	}
	clientObj := a.currentClient()
	if clientObj == nil {
		return nil, errors.New("codex client is not initialized")
	}
	turn, err := clientObj.ReadTurn(ctx, threadID, turnID)
	if err != nil {
		return nil, err
	}
	return &common.TurnSnapshot{
		Status: turn.Status,
		Items:  turn.Items,
		Events: parseTurnItems(turn.Items, threadID, turnID),
	}, nil
}

// ReadTurnEvents 回读 app-server 上指定 turn 的 items 并转成 completed 消息事件（事件恢复用）。
func (a *Agent) ReadTurnEvents(ctx context.Context, threadID, turnID string) ([]*messages.Event, error) {
	snapshot, err := a.ReadTurnSnapshot(ctx, threadID, turnID)
	if err != nil {
		return nil, err
	}
	return snapshot.Events, nil
}

// answerFromTurn 从 app-server turn items 中取最后一条 agentMessage 文本。
func answerFromTurn(turn *rpcitem.Turn) string {
	if turn == nil {
		return ""
	}
	for i := len(turn.Items) - 1; i >= 0; i-- {
		var item struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(turn.Items[i], &item) == nil &&
			item.Type == string(rpcitem.AgentMessage) && item.Text != "" {
			return item.Text
		}
	}
	return ""
}
