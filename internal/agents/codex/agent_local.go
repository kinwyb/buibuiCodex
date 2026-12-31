package codex

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents/codex/proc"
	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
	"github.com/kinwyb/buibuiCodex/internal/agents/tools"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

// LocalConfig 本机 app 执行 codex 的配置。
type LocalConfig struct {
	// Name profile 标识（用作 agent 名）
	Name string
	// BinPath codex 可执行文件路径，默认 "codex"
	BinPath string
	// ListenAddr 可选监听地址（host:port）；为空时自动选空闲端口
	ListenAddr string
	// ConfigPath 可选 --config 参数
	ConfigPath string
	// Env 追加给子进程的环境变量
	Env map[string]string
	// WorkDir 本机工作目录（thread workspace 与技能 cwd）
	WorkDir string
	// Model 可选模型名；为空时沿用本机 ~/.codex 配置
	Model string
	// Description 传给 codex 的 baseInstructions
	Description string
	// ProviderName / APIBaseURL / APIKey 可选：显式指定模型供应商
	ProviderName string
	APIBaseURL   string
	APIKey       string
	// ExtraSkillRoots 额外技能根目录（随本机 app 分发的内置技能）
	ExtraSkillRoots []string
}

// LocalAgent 本机 app 的 codex 执行器。
//
// Agent（服务器 Docker 模式）保持不变；LocalAgent 组合一个 Agent 复用它的
// 客户端、thread/turn、事件解析、动态工具与审批/取消逻辑，只替换：
//   - 进程初始化：proc.NewLocalProcessManager 启动本机 app-server（不走 Docker）
//   - 工作目录：thread workspace 与 skills cwd 使用 LocalConfig.WorkDir
//   - Prompt 的生命周期：不等待服务端 Stop 信号，直接响应 ctx 取消
type LocalAgent struct {
	core *Agent
	cfg  LocalConfig
}

// NewLocalAgent 创建本机 codex 执行器。
func NewLocalAgent(cfg LocalConfig) *LocalAgent {
	if strings.TrimSpace(cfg.WorkDir) == "" {
		cfg.WorkDir = "."
	}
	core := NewAgent(&common.AgentConfig{
		Name:        cfg.Name,
		Description: cfg.Description,
		Model:       cfg.Model,
		WorkSpace:   cfg.WorkDir,
	})
	return &LocalAgent{core: core, cfg: cfg}
}

// Init 启动本机 codex app-server 并建立连接。
func (a *LocalAgent) Init() error {
	return a.initLocalProcess()
}

func (a *LocalAgent) initLocalProcess() error {
	a.core.initMu.Lock()
	defer a.core.initMu.Unlock()
	if a.core.isInit && a.core.client != nil {
		select {
		case <-a.core.client.Done():
			slog.Warn("本机 codex 连接已断开，重建", "agent", a.cfg.Name)
			_ = a.core.client.Close()
			a.core.client = nil
			if a.core.process != nil {
				_ = a.core.process.Stop()
				a.core.process = nil
			}
		default:
			return nil
		}
	}

	if a.core.process == nil {
		pm, err := proc.NewLocalProcessManager(proc.LocalProcessConfig{
			BinPath:    a.cfg.BinPath,
			ListenAddr: a.cfg.ListenAddr,
			ConfigPath: a.cfg.ConfigPath,
			Env:        a.cfg.Env,
		})
		if err != nil {
			return fmt.Errorf("创建本机 codex 进程管理器失败: %w", err)
		}
		a.core.process = pm
	}
	startCtx, startCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer startCancel()
	startResult, err := a.core.process.Start(startCtx)
	if err != nil {
		a.core.process = nil
		return fmt.Errorf("codex 本机进程启动失败: %w", err)
	}
	clientObj, err := NewClient(startResult.WsUrl, startResult.Token)
	if err != nil {
		_ = a.core.process.Stop()
		a.core.process = nil
		return fmt.Errorf("连接 app-server 失败: %w", err)
	}
	clientObj.RegisterDefaultEventHandler(a.core.clientEvent)
	if len(a.cfg.ExtraSkillRoots) > 0 {
		skillsCtx, skillsCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := NewSkill(clientObj).SetExtraRoots(skillsCtx, a.cfg.ExtraSkillRoots); err != nil {
			slog.Warn("设置本机额外技能目录失败", "roots", a.cfg.ExtraSkillRoots, "error", err)
		}
		skillsCancel()
	}
	a.core.client = clientObj
	a.core.isInit = true
	return nil
}

// Skills 返回本机 codex 实际加载的技能（cwd 为本机工作目录）。
func (a *LocalAgent) Skills(ctx context.Context) ([]messages.Skill, error) {
	if err := a.initLocalProcess(); err != nil {
		return nil, err
	}
	clientObj := a.core.currentClient()
	if clientObj == nil {
		return nil, errors.New("codex client is not initialized")
	}
	items, err := NewSkill(clientObj).List(ctx, a.cfg.WorkDir)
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

// Prompt 在本机 codex 上执行一轮对话：复用 Agent 的 buildInput / 事件解析 / turn 登记。
func (a *LocalAgent) Prompt(ctx context.Context, state *common.AgentMessage) error {
	if state == nil || state.Input == nil {
		return errors.New("agent message is nil")
	}
	if err := a.initLocalProcess(); err != nil {
		return err
	}
	clientObj := a.core.currentClient()
	if clientObj == nil {
		return errors.New("codex client is not initialized")
	}
	thread, err := a.openThread(ctx, clientObj, state.Input)
	if err != nil {
		return err
	}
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
	turn.RegisterEventHandler(a.core.turnEventHandler(state, finish))

	inputs := a.core.buildInput(turn, state.Input)
	opts := []TurnStartOptions{
		TurnStartWithSandboxPolicy(rpcitem.SandboxPolicy{
			Type:          rpcitem.SandboxPolicyTypeDangerFullAccess,
			NetworkAccess: true,
		}),
		TurnStartWithApprovalPolicy(rpcitem.Never),
	}
	if err := turn.Start(ctx, inputs, opts...); err != nil {
		return fmt.Errorf("turn start fail: %w", err)
	}

	meta := state.Input.Metadata
	if meta == nil {
		meta = messages.NewMetaData()
		state.Input.Metadata = meta
	}
	rootTurnID := turn.RootTurnID()
	if rootTurnID == "" {
		rootTurnID = turn.TurnID()
	}
	meta.SetValue(messages.MetaDataTurnID, turn.TurnID())
	meta.SetValue(messages.MetaDataRootTurnID, rootTurnID)
	a.core.runMu.Lock()
	if a.core.turnRoots == nil {
		a.core.turnRoots = make(map[string]string)
	}
	a.core.turnRoots[turn.TurnID()] = rootTurnID
	a.core.runMu.Unlock()

	lt := &localTurn{thread: thread, turn: turn, state: state}
	a.core.registerTurn(state.SessionID, lt)
	defer a.core.unregisterTurn(state.SessionID, lt)

	select {
	case err = <-completed:
		return err
	case <-ctx.Done():
		state.Interrupted = true
		_ = turn.Interrupt(context.Background())
		return ctx.Err()
	}
}

// openThread 指定了 thread_id 就恢复，否则新建；恢复失败时回退新建。
func (a *LocalAgent) openThread(ctx context.Context, clientObj *client, input *messages.InputMessage) (*Thread, error) {
	threadID := strings.TrimSpace(input.ThreadID())
	if threadID != "" {
		thread := clientObj.Thread()
		if _, err := thread.ResumeWithThread(ctx, threadID); err == nil {
			return thread, nil
		} else {
			slog.Warn("恢复本机 codex thread 失败，改为新建", "threadID", threadID, "error", err)
		}
	}
	thread := clientObj.Thread()
	newID, err := thread.Start(ctx, *a.threadStartParams())
	if err != nil {
		return nil, fmt.Errorf("threadStart fail: %w", err)
	}
	if input.Metadata == nil {
		input.Metadata = messages.NewMetaData()
	}
	input.Metadata.SetThreadID(newID)
	return thread, nil
}

func (a *LocalAgent) threadStartParams() *rpcitem.StartThreadParams {
	cfg := &rpcitem.ThreadConfig{Model: a.cfg.Model}
	useProvider := a.cfg.ProviderName != "" && a.cfg.APIBaseURL != ""
	if useProvider {
		cfg.OpenAIBaseURL = a.cfg.APIBaseURL
		cfg.OpenAIAPIKey = a.cfg.APIKey
		cfg.ModelProviders = map[string]rpcitem.ModelProviderInfo{
			a.cfg.ProviderName: {
				BaseURL:            a.cfg.APIBaseURL,
				EnvKey:             "OPENAI_API_KEY_" + a.cfg.ProviderName,
				Name:               a.cfg.ProviderName,
				SupportsWebsockets: new(false),
			},
		}
	}
	opts := []ThreadStartOption{
		ThreadStartWithConfig(cfg),
		ThreadStartWithSendbox(rpcitem.SandboxModeDangerFullAccess),
	}
	if useProvider {
		opts = append(opts, ThreadStartWithModelProvider(a.cfg.ProviderName))
	}
	if dts := a.core.dynamicTools(); len(dts) > 0 {
		opts = append(opts, ThreadStartWithDynamicTool(dts...))
	}
	if a.cfg.Description != "" {
		opts = append(opts, ThreadStartWithInstructions(a.cfg.Description))
	}
	params := NewThreadStartParam(a.cfg.WorkDir, opts...)
	// codex 0.175 的 thread/start 以 cwd 为准，旧的 workspace 字段不再生效；
	// 不填 cwd 时本机线程 cwd 会落到进程启动目录（GUI 启动即 /）。
	params.Cwd = a.cfg.WorkDir
	return params
}

// Approve 提交审批结果（复用 Agent 的 client 应答）。
func (a *LocalAgent) Approve(approvalID any, approve messages.ApprovalDecision) error {
	return a.core.Approve(approvalID, approve)
}

// RequestBelongsTo 判断挂起请求是否属于指定会话（转交 codex 内核）。
func (a *LocalAgent) RequestBelongsTo(requestID any, sessionID string) bool {
	return a.core.RequestBelongsTo(requestID, sessionID)
}

// AnswerUserInput 提交结构化询问的作答；answers 为空表示跳过全部问题。
func (a *LocalAgent) AnswerUserInput(requestID any, answers map[string][]string) error {
	return a.core.AnswerUserInput(requestID, answers)
}

// Steer 向运行中的 turn 追加输入。
func (a *LocalAgent) Steer(ctx context.Context, state *common.AgentMessage) error {
	return a.core.Steer(ctx, state)
}

// Cancel 中断指定会话当前运行的 turn。
func (a *LocalAgent) Cancel(ctx context.Context, sessionID string) error {
	return a.core.Cancel(ctx, sessionID)
}

// RegisterTool 注册动态工具（模型通过 item/tool/call 调用）。
func (a *LocalAgent) RegisterTool(namespace, desc string, ts ...tools.Tool) {
	a.core.RegisterTool(namespace, desc, ts...)
}

// RegisterToolGroup 注册整组动态工具。
func (a *LocalAgent) RegisterToolGroup(group *tools.ToolGroup) {
	a.core.RegisterToolGroup(group)
}

// Stop 本机 codex 的停止语义与 Close 一致。
func (a *LocalAgent) Stop() error {
	return a.Close()
}

// Close 停止本机 codex：中断在途 turn，关闭连接与子进程。
func (a *LocalAgent) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	a.core.interruptActive(ctx)
	cancel()

	a.core.initMu.Lock()
	defer a.core.initMu.Unlock()
	var errs []error
	if a.core.client != nil {
		errs = append(errs, a.core.client.Close())
		a.core.client = nil
	}
	if a.core.process != nil {
		errs = append(errs, a.core.process.Stop())
		a.core.process = nil
	}
	a.core.isInit = false
	a.core.runMu.Lock()
	clear(a.core.turns)
	clear(a.core.pending)
	clear(a.core.turnRoots)
	a.core.runMu.Unlock()
	return errors.Join(errs...)
}
