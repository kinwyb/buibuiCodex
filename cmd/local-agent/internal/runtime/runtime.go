// Package runtime 编排本机 agent 的执行流程：
//
//	settings → 启动 Driver（codex）→ 连接 /ws/agent（hello/ack）→
//	接收 turn.start → 下载入站文件 → 调 Driver 执行 → 回传事件 → turn.completed
//
// 同时处理 steer / cancel / approval / user_input、反向 tool.call 与服务端工具结果。
package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/agentconn"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/driver"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/runner"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/settings"
	agentprotocol "github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/files"
)

const (
	httpTimeout      = 15 * time.Second
	fileTimeout      = 5 * time.Minute
	toolCallTimeout  = 10 * time.Minute
	twinOpenTimeout  = 30 * time.Second
	twinCloseTimeout = 10 * time.Second
)

// disconnectCancelTimeout 本机等待重连的上限：略长于服务端 60s 宽限期，
// 超时后服务端必然已放弃本轮，本机也应停止仍在执行的任务，避免断网后继续跑。
var disconnectCancelTimeout = 90 * time.Second

// AgentState 已连接的本机 agent 摘要（展示用）。
type AgentState struct {
	AgentID string
	Profile string
	Name    string
}

// State 运行时连接状态快照。
type State struct {
	Connecting bool
	Connected  bool
	Error      string
	Agents     []AgentState
}

// TwinRunner 本机数字分身页面执行器（runner.Runner 实现）。
type TwinRunner interface {
	Open(ctx context.Context, opts runner.OpenOptions) error
	Close(ctx context.Context) error
	Sessions() []runner.Session
}

// Options 构造运行时依赖。
type Options struct {
	BaseURL  string
	Token    string
	UserID   string
	Settings settings.Settings
	// FilesDir 入站文件本机暂存根目录
	FilesDir string
	// SkillDir 随 app 分发的内置技能根目录（含 digital-twin-response）
	SkillDir string
	OnState  func(State)
	Logger   *slog.Logger
	// NewDriver 测试可注入；为空时按 profile.Driver 创建真实 driver
	NewDriver func(profile settings.Profile, upload driver.UploadFunc) (driver.Driver, error)
	// NewTwinRunner 测试可注入；为空时用本机浏览器 runner
	NewTwinRunner func(runner.Config) TwinRunner
}

type driverEntry struct {
	profile settings.Profile
	drv     driver.Driver
	skills  []messages.Skill
	// serverToolsSet 避免重连 hello.ack 时重复注册同名动态工具
	serverToolsSet bool
}

type activeTurn struct {
	reqID     string
	agentID   string
	sessionID string
	cancel    context.CancelFunc
}

// turnOutbox 一轮从首帧到 turn.completed 的出站帧缓存。
// 断线期间继续留在内存里，重连后从头重投，服务端按 Seq 去重；收到 turn.ack 或 turn.abort 后释放。
type turnOutbox struct {
	frames  []*agentprotocol.Envelope
	sent    int  // 当前连接已写出的前缀长度
	aborted bool // 服务端已无此轮，不再投递
}

// Runtime 本机执行运行时。
type Runtime struct {
	opts Options
	api  *api.Client
	log  *slog.Logger
	// clientID 本机进程标识，重连握手沿用，服务端据此复用原连接的在途 turn
	clientID string

	mu       sync.Mutex
	state    State
	profiles map[string]driverEntry      // profileID -> entry（连接前）
	byAgent  map[string]*driverEntry     // agentID -> entry（hello.ack 后）
	missing  map[string]settings.Profile // profileID -> 尚未绑定 agentID 的 profile
	hello    []agentprotocol.AgentProfile
	conn     *agentconn.Client
	twin     TwinRunner

	runMu  sync.Mutex
	turns  map[string]*activeTurn                    // reqID -> turn
	tools  map[string]chan *agentprotocol.ToolResult // callID -> waiter
	outbox map[string]*turnOutbox                    // reqID -> 未确认出站帧
	// offlineTimer 断线后等待重连的超时，重连成功或主动断开时停止
	offlineTimer *time.Timer
	seq          atomic.Int64

	connCtx    context.Context
	connCancel context.CancelFunc
}

// New 创建运行时。
func New(opts Options) *Runtime {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.NewDriver == nil {
		opts.NewDriver = defaultNewDriver(opts.SkillDir)
	}
	if opts.NewTwinRunner == nil {
		opts.NewTwinRunner = func(cfg runner.Config) TwinRunner { return runner.New(cfg) }
	}
	return &Runtime{
		opts:     opts,
		api:      api.New(opts.BaseURL, httpTimeout),
		log:      opts.Logger,
		clientID: agentprotocol.NewClientID(),
		profiles: make(map[string]driverEntry),
		byAgent:  make(map[string]*driverEntry),
		missing:  make(map[string]settings.Profile),
		turns:    make(map[string]*activeTurn),
		tools:    make(map[string]chan *agentprotocol.ToolResult),
		outbox:   make(map[string]*turnOutbox),
	}
}

func defaultNewDriver(skillDir string) func(settings.Profile, driver.UploadFunc) (driver.Driver, error) {
	skillDir = strings.TrimSpace(skillDir)
	return func(p settings.Profile, upload driver.UploadFunc) (driver.Driver, error) {
		extraSkillRoots := make([]string, 0, 2)
		if skillDir != "" {
			extraSkillRoots = append(extraSkillRoots, skillDir)
		}
		if p.SkillDir != "" && p.SkillDir != skillDir {
			extraSkillRoots = append(extraSkillRoots, p.SkillDir)
		}
		switch p.Driver {
		case settings.DriverCodex, "":
			return driver.NewCodex(driver.CodexConfig{
				ProfileID:       p.ID,
				Model:           p.Model,
				CodexBin:        p.CodexBin,
				WorkDir:         p.WorkDir,
				Description:     p.Description,
				Env:             p.Env,
				ExtraSkillRoots: extraSkillRoots,
				UploadFile:      upload,
			}), nil
		default:
			return nil, fmt.Errorf("暂不支持的 driver: %s", p.Driver)
		}
	}
}

// currentConn 返回当前连接（可能为空）。
func (r *Runtime) currentConn() *agentconn.Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conn
}

// State 返回当前连接状态快照。
func (r *Runtime) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.state
	state.Agents = append([]AgentState(nil), state.Agents...)
	return state
}

// Connect 启动各 profile 的 driver 并连接 /ws/agent（异步等待 hello.ack）。
func (r *Runtime) Connect(parent context.Context) error {
	r.mu.Lock()
	if r.conn != nil {
		r.mu.Unlock()
		return nil
	}
	cfg := r.opts.Settings.Normalize()
	r.mu.Unlock()

	ctx, cancel := context.WithCancel(parent)
	if strings.TrimSpace(r.opts.FilesDir) != "" {
		go files.RunCleanup(ctx, r.opts.FilesDir)
	}
	var helloAgents []agentprotocol.AgentProfile
	profiles := make(map[string]driverEntry)
	upload := func(ctx context.Context, name string, reader io.Reader) (*api.UploadedFile, error) {
		return r.api.UploadFile(ctx, r.opts.Token, name, reader)
	}

	for _, p := range cfg.Profiles {
		if !p.Enabled {
			continue
		}
		drv, err := r.opts.NewDriver(p, upload)
		if err != nil {
			cancel()
			return err
		}
		if err := drv.Start(ctx); err != nil {
			_ = drv.Close()
			cancel()
			return fmt.Errorf("启动本机 %s 失败: %w", p.ID, err)
		}
		skills, err := drv.Skills(ctx)
		if err != nil {
			r.log.Warn("load local skills failed", "profile", p.ID, "error", err)
			skills = nil
		}
		profiles[p.ID] = driverEntry{profile: p, drv: drv, skills: skills}
		helloAgents = append(helloAgents, agentprotocol.AgentProfile{
			Profile:      p.ID,
			Name:         p.Name,
			Driver:       p.Driver,
			Model:        p.Model,
			Description:  p.Description,
			Skills:       skills,
			Capabilities: drv.Capabilities(),
			Default:      p.ID == cfg.DefaultProfile,
		})
	}
	if len(helloAgents) == 0 {
		cancel()
		return errors.New("没有启用的本机 agent profile")
	}
	r.log.Info("连接服务端", "profiles", len(helloAgents), "runner", cfg.RunnerEnabled)

	wsURL, err := r.api.AgentWSURL(r.opts.Token)
	if err != nil {
		cancel()
		closeDrivers(profiles)
		return err
	}

	var twin TwinRunner
	if cfg.RunnerEnabled {
		if strings.TrimSpace(cfg.FrontendURL) == "" {
			cancel()
			closeDrivers(profiles)
			return errors.New("已启用数字分身，但未填写数字分身前端地址")
		}
		pageWS, err := r.api.PageWSURL()
		if err != nil {
			cancel()
			closeDrivers(profiles)
			return err
		}
		twin = r.opts.NewTwinRunner(runner.Config{
			FrontendURL: cfg.FrontendURL,
			AgentWSURL:  pageWS,
			BrowserPath: cfg.BrowserPath,
			ShowWindow:  cfg.ShowWindow,
			Logger:      r.log,
		})
	}

	r.mu.Lock()
	r.profiles = profiles
	r.hello = helloAgents
	r.twin = twin
	r.connCtx = ctx
	r.connCancel = cancel
	r.conn = agentconn.New(wsURL, r, r.log)
	r.state = State{Connecting: true}
	r.mu.Unlock()
	r.notify()

	go func() {
		err := r.conn.Run(ctx)
		if err != nil && ctx.Err() == nil {
			r.setStateError(err)
		}
	}()
	return nil
}

// Disconnect 断开连接并停止全部 driver。
func (r *Runtime) Disconnect() {
	r.log.Info("断开服务端连接")
	r.mu.Lock()
	cancel := r.connCancel
	conn := r.conn
	profiles := r.profiles
	twin := r.twin
	r.conn = nil
	r.connCtx = nil
	r.connCancel = nil
	r.profiles = make(map[string]driverEntry)
	r.byAgent = make(map[string]*driverEntry)
	r.missing = make(map[string]settings.Profile)
	r.hello = nil
	r.twin = nil
	r.state = State{}
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if conn != nil {
		conn.Close()
	}
	closeDrivers(profiles)
	r.runMu.Lock()
	if r.offlineTimer != nil {
		r.offlineTimer.Stop()
		r.offlineTimer = nil
	}
	clear(r.outbox)
	for callID, waiter := range r.tools {
		close(waiter)
		delete(r.tools, callID)
	}
	r.runMu.Unlock()
	if twin != nil {
		ctx, cancel := context.WithTimeout(context.Background(), twinCloseTimeout)
		_ = twin.Close(ctx)
		cancel()
	}
	r.notify()
}

func closeDrivers(profiles map[string]driverEntry) {
	for _, entry := range profiles {
		_ = entry.drv.Close()
	}
}

// ---- agentconn.Handler ----

// Hello 握手信息：启用的 profile、技能与能力。
func (r *Runtime) Hello() *agentprotocol.Hello {
	r.mu.Lock()
	defer r.mu.Unlock()
	cfg := r.opts.Settings.Normalize()
	return &agentprotocol.Hello{
		Version:  agentprotocol.Version,
		ClientID: r.clientID,
		Agents:   append([]agentprotocol.AgentProfile(nil), r.hello...),
		Runner:   &agentprotocol.RunnerState{Enabled: cfg.RunnerEnabled, TwinProfile: cfg.TwinProfile},
	}
}

// OnHelloAck 记录服务端分配的 agentID，并把服务端工具注册到对应 driver。
func (r *Runtime) OnHelloAck(ack *agentprotocol.HelloAck) {
	if ack == nil {
		return
	}
	r.mu.Lock()
	agents := make([]AgentState, 0, len(ack.Agents))
	for _, binding := range ack.Agents {
		entry, ok := r.profiles[binding.Profile]
		if !ok {
			continue
		}
		e := entry
		r.byAgent[binding.AgentID] = &e
		agents = append(agents, AgentState{
			AgentID: binding.AgentID,
			Profile: binding.Profile,
			Name:    e.profile.Name,
		})
	}
	r.state = State{Connected: true, Agents: agents}
	r.mu.Unlock()

	agentIDs := make([]string, 0, len(agents))
	for _, agent := range agents {
		agentIDs = append(agentIDs, agent.AgentID)
	}
	r.log.Info("服务端握手完成", "agents", agentIDs)

	for _, binding := range ack.Agents {
		r.registerServerTools(binding)
	}
	r.runMu.Lock()
	if r.offlineTimer != nil {
		r.offlineTimer.Stop()
		r.offlineTimer = nil
	}
	r.runMu.Unlock()
	r.replayOutbox()
	r.notify()
}

// replayOutbox 重连后把未确认的出站帧从头重投；服务端按 Seq 去重，补齐断线窗口内丢掉的帧。
func (r *Runtime) replayOutbox() {
	r.runMu.Lock()
	defer r.runMu.Unlock()
	for _, out := range r.outbox {
		if out.aborted {
			continue
		}
		out.sent = 0
		r.flushOutboxLocked(out)
	}
}

// enqueueTurnFrame 给本轮出站帧编号、记入 outbox 并尽力写出；断线时留在 outbox 等重连重投。
func (r *Runtime) enqueueTurnFrame(agentID, reqID string, env *agentprotocol.Envelope) {
	r.runMu.Lock()
	defer r.runMu.Unlock()
	out := r.outbox[reqID]
	if out == nil {
		out = &turnOutbox{}
		r.outbox[reqID] = out
	}
	if out.aborted {
		return
	}
	env.AgentID = agentID
	env.ReqID = reqID
	env.Seq = int64(len(out.frames) + 1)
	out.frames = append(out.frames, env)
	r.flushOutboxLocked(out)
}

func (r *Runtime) flushOutboxLocked(out *turnOutbox) {
	conn := r.currentConn()
	if conn == nil {
		return
	}
	for out.sent < len(out.frames) {
		if err := conn.SendEnvelope(out.frames[out.sent]); err != nil {
			return
		}
		out.sent++
	}
}

func (r *Runtime) registerServerTools(binding agentprotocol.AgentBinding) {
	// 标记放在 r.profiles 的原条目上：byAgent 里的条目每次 hello.ack 都会重建，
	// 自动重连后会重复把同一批服务端工具注册进 driver（动态工具按名追加，不覆盖）。
	r.mu.Lock()
	entry, ok := r.profiles[binding.Profile]
	if !ok || entry.serverToolsSet {
		r.mu.Unlock()
		return
	}
	entry.serverToolsSet = true
	r.profiles[binding.Profile] = entry
	drv := entry.drv
	r.mu.Unlock()
	toolNames := make([]string, 0, len(binding.Tools))
	for _, tool := range binding.Tools {
		toolNames = append(toolNames, tool.Name)
	}
	r.log.Info("注册服务端工具", "profile", binding.Profile, "agentID", binding.AgentID, "tools", toolNames)
	drv.SetServerTools(binding.Tools, r)
}

// OnTurnStart 处理新的一轮（异步执行，不阻塞读循环）。
func (r *Runtime) OnTurnStart(env *agentprotocol.Envelope, data agentprotocol.TurnStart) {
	r.mu.Lock()
	entry := r.byAgent[env.AgentID]
	r.mu.Unlock()
	if entry == nil {
		done := agentprotocol.NewEnvelope(agentprotocol.TypeTurnCompleted)
		done.WithData(&agentprotocol.TurnCompleted{Error: fmt.Sprintf("未知 agent: %s", env.AgentID)})
		r.enqueueTurnFrame(env.AgentID, env.ReqID, done)
		return
	}
	go r.runTurn(entry, env, data)
}

func (r *Runtime) OnTurnSteer(env *agentprotocol.Envelope, data agentprotocol.TurnSteer) {
	entry := r.turnEntry(env.ReqID)
	if entry == nil {
		return
	}
	r.log.Info("turn.steer", "reqID", env.ReqID, "content", oneLine(data.Content, 200))
	if err := entry.drv.Steer(context.Background(), env.ReqID, data.Content); err != nil {
		r.log.Warn("steer failed", "reqID", env.ReqID, "error", err)
	}
}

func (r *Runtime) OnTurnCancel(env *agentprotocol.Envelope) {
	entry := r.turnEntry(env.ReqID)
	if entry == nil {
		return
	}
	r.log.Info("turn.cancel", "reqID", env.ReqID)
	if err := entry.drv.Cancel(context.Background(), env.ReqID); err != nil {
		r.log.Warn("cancel failed", "reqID", env.ReqID, "error", err)
	}
}

// OnTurnAck 服务端确认本轮已收尾，释放该轮 outbox。
func (r *Runtime) OnTurnAck(env *agentprotocol.Envelope) {
	if env == nil || env.ReqID == "" {
		return
	}
	r.runMu.Lock()
	delete(r.outbox, env.ReqID)
	r.runMu.Unlock()
}

// OnTurnAbort 服务端已无此轮（宽限期过期/服务重启）：停止本地执行并丢弃 outbox。
func (r *Runtime) OnTurnAbort(env *agentprotocol.Envelope, data agentprotocol.TurnAbort) {
	if env == nil || env.ReqID == "" {
		return
	}
	r.log.Warn("turn.abort", "reqID", env.ReqID, "reason", data.Reason)
	r.runMu.Lock()
	if out := r.outbox[env.ReqID]; out != nil {
		out.aborted = true
		out.frames = nil
		out.sent = 0
	}
	turn := r.turns[env.ReqID]
	if turn == nil {
		delete(r.outbox, env.ReqID)
	}
	r.runMu.Unlock()
	if turn != nil {
		turn.cancel()
	}
}

func (r *Runtime) OnApprovalRespond(env *agentprotocol.Envelope, data agentprotocol.ApprovalRespond) {
	entry := r.turnEntry(env.ReqID)
	if entry == nil {
		return
	}
	decision := messages.ApprovalDecision(data.Decision)
	r.log.Info("approval.respond", "reqID", env.ReqID, "requestID", data.RequestID, "decision", data.Decision)
	if err := entry.drv.Approve(requestIDValue(data.RequestID), decision); err != nil {
		r.log.Warn("approval respond failed", "reqID", env.ReqID, "error", err)
	}
}

func (r *Runtime) OnUserInputRespond(env *agentprotocol.Envelope, data agentprotocol.UserInputRespond) {
	entry := r.turnEntry(env.ReqID)
	if entry == nil {
		return
	}
	r.log.Info("user_input.respond", "reqID", env.ReqID, "requestID", data.RequestID,
		"answers", oneLine(compactJSON(data.Answers), 200))
	if err := entry.drv.AnswerUserInput(requestIDValue(data.RequestID), data.Answers); err != nil {
		r.log.Warn("user input respond failed", "reqID", env.ReqID, "error", err)
	}
}

func (r *Runtime) OnToolResult(_ *agentprotocol.Envelope, data agentprotocol.ToolResult) {
	r.runMu.Lock()
	waiter := r.tools[data.CallID]
	delete(r.tools, data.CallID)
	r.runMu.Unlock()
	if waiter == nil {
		return
	}
	select {
	case waiter <- &data:
	default:
	}
}

// OnExecutorOpen 拉起本机数字分身页面（异步，避免阻塞读循环）。
func (r *Runtime) OnExecutorOpen(_ *agentprotocol.Envelope, data agentprotocol.ExecutorOpen) {
	r.mu.Lock()
	twin := r.twin
	r.mu.Unlock()
	if twin == nil {
		r.log.Warn("executor.open ignored: 数字分身未启用", "mode", data.Mode)
		return
	}
	r.log.Info("executor.open", "viewerID", data.ViewerID, "mode", data.Mode)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), twinOpenTimeout)
		defer cancel()
		if err := twin.Open(ctx, runner.OpenOptions{
			Token:    r.opts.Token,
			ViewerID: data.ViewerID,
			Mode:     data.Mode,
		}); err != nil {
			r.log.Warn("打开数字分身页面失败", "mode", data.Mode, "viewerID", data.ViewerID, "error", err)
		}
	}()
}

// OnExecutorClose 关闭本机数字分身页面。
func (r *Runtime) OnExecutorClose(_ *agentprotocol.Envelope, data agentprotocol.ExecutorClose) {
	r.mu.Lock()
	twin := r.twin
	r.mu.Unlock()
	if twin == nil {
		return
	}
	r.log.Info("executor.close", "reason", data.Reason)
	ctx, cancel := context.WithTimeout(context.Background(), twinCloseTimeout)
	defer cancel()
	if err := twin.Close(ctx); err != nil {
		r.log.Warn("关闭数字分身页面失败", "reason", data.Reason, "error", err)
	}
}

// OnExecutorSessions 返回本机当前打开的数字分身页面。
func (r *Runtime) OnExecutorSessions() []agentprotocol.ExecutorSession {
	r.mu.Lock()
	twin := r.twin
	r.mu.Unlock()
	if twin == nil {
		return nil
	}
	sessions := twin.Sessions()
	out := make([]agentprotocol.ExecutorSession, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, agentprotocol.ExecutorSession{
			ViewerID:     s.ViewerID,
			Mode:         s.Mode,
			State:        s.State,
			Busy:         s.Busy,
			OpenedAt:     s.OpenedAt,
			LastActiveAt: s.LastActiveAt,
		})
	}
	return out
}

// OnFilesList 列出本机 profile 工作目录（容器路径 /workspace、/tmp）。
func (r *Runtime) OnFilesList(env *agentprotocol.Envelope, data agentprotocol.FilesListRequest) agentprotocol.FilesListResult {
	fs, err := r.agentFileFS(env)
	if err != nil {
		return agentprotocol.FilesListResult{Error: fileWireError(err)}
	}
	roots := fs.Roots()
	dir := strings.TrimSpace(data.Path)
	if dir == "" && len(roots) > 0 {
		dir = roots[0].Container
	}
	cleaned := path.Clean(dir)
	items, err := fs.List(cleaned)
	if err != nil {
		return agentprotocol.FilesListResult{Roots: roots, Path: cleaned, Error: fileWireError(err)}
	}
	return agentprotocol.FilesListResult{Roots: roots, Path: cleaned, Items: items}
}

// OnFilesStat 查询本机 profile 工作目录中的路径元信息。
func (r *Runtime) OnFilesStat(env *agentprotocol.Envelope, data agentprotocol.FilesStatRequest) agentprotocol.FilesStatResult {
	fs, err := r.agentFileFS(env)
	if err != nil {
		return agentprotocol.FilesStatResult{Error: fileWireError(err)}
	}
	entry, err := fs.Stat(data.Path)
	if err != nil {
		return agentprotocol.FilesStatResult{Error: fileWireError(err)}
	}
	return agentprotocol.FilesStatResult{Entry: &entry}
}

// OnFilesRead 打开本机文件并上传到服务端 filestore，只回传 fileID。
func (r *Runtime) OnFilesRead(env *agentprotocol.Envelope, data agentprotocol.FilesReadRequest) agentprotocol.FilesReadResult {
	fs, err := r.agentFileFS(env)
	if err != nil {
		return agentprotocol.FilesReadResult{Error: fileWireError(err)}
	}
	file, entry, err := fs.Open(data.Path)
	if err != nil {
		return agentprotocol.FilesReadResult{Error: fileWireError(err)}
	}
	defer file.Close()

	// 空文件无法上传到 filestore（它会拒绝 0 字节），服务端会按空内容返回。
	if entry.Size == 0 {
		return agentprotocol.FilesReadResult{Entry: &entry}
	}
	ctx, cancel := context.WithTimeout(context.Background(), fileTimeout)
	defer cancel()
	uploaded, err := r.api.UploadFile(ctx, r.opts.Token, entry.Name, file)
	if err != nil {
		return agentprotocol.FilesReadResult{Entry: &entry, Error: fileWireError(err)}
	}
	return agentprotocol.FilesReadResult{Entry: &entry, FileID: uploaded.ID}
}

func (r *Runtime) agentFileFS(env *agentprotocol.Envelope) (*files.AgentFS, error) {
	if env == nil || env.AgentID == "" {
		return nil, errors.New("缺少 agentID")
	}
	r.mu.Lock()
	entry := r.byAgent[env.AgentID]
	r.mu.Unlock()
	if entry == nil {
		return nil, fmt.Errorf("未知 agent: %s", env.AgentID)
	}
	mappings := make([]files.PathMapping, 0, 2)
	if dir := strings.TrimSpace(entry.profile.WorkDir); dir != "" {
		mappings = append(mappings, files.PathMapping{Host: dir, Container: "/workspace"})
	}
	if dir := strings.TrimSpace(r.opts.FilesDir); dir != "" {
		mappings = append(mappings, files.PathMapping{Host: dir, Container: "/tmp"})
	}
	if len(mappings) == 0 {
		return nil, errors.New("未配置工作目录")
	}
	return files.NewAgentFS(mappings), nil
}

func fileWireError(err error) *agentprotocol.FileError {
	if err == nil {
		return nil
	}
	code := agentprotocol.FileErrInternal
	switch {
	case errors.Is(err, files.ErrNotFound):
		code = agentprotocol.FileErrNotFound
	case errors.Is(err, files.ErrOutOfScope):
		code = agentprotocol.FileErrOutOfScope
	case errors.Is(err, files.ErrNotAbsolute):
		code = agentprotocol.FileErrNotAbsolute
	case errors.Is(err, files.ErrIsDir):
		code = agentprotocol.FileErrIsDirectory
	case errors.Is(err, files.ErrNotDir):
		code = agentprotocol.FileErrNotDirectory
	case errors.Is(err, files.ErrTooLarge):
		code = agentprotocol.FileErrTooLarge
	case errors.Is(err, files.ErrRootProtected):
		code = agentprotocol.FileErrRootProtected
	}
	return &agentprotocol.FileError{Code: code, Message: err.Error()}
}

// OnDisconnected 断线：等待中的工具调用直接失败；在途 turn 不取消，
// 由 outbox 留住后续事件，自动重连后重投（服务端宽限期内保留本轮）。
func (r *Runtime) OnDisconnected(err error) {
	r.runMu.Lock()
	for _, out := range r.outbox {
		out.sent = 0
	}
	for callID, waiter := range r.tools {
		close(waiter)
		delete(r.tools, callID)
	}
	if r.offlineTimer == nil {
		r.offlineTimer = time.AfterFunc(disconnectCancelTimeout, r.cancelTurnsOnOfflineTimeout)
	}
	r.runMu.Unlock()

	r.mu.Lock()
	if r.state.Connecting || r.state.Connected {
		r.state.Connected = false
		// 自动重连期间保持“连接中”状态，避免 UI 误以为已断开而重复发起连接
		r.state.Connecting = true
		if err != nil {
			r.state.Error = "连接已断开，正在重连：" + err.Error()
		} else {
			r.state.Error = "连接已断开，正在重连"
		}
	}
	r.mu.Unlock()
	r.notify()
}

// cancelTurnsOnOfflineTimeout 断线超过等待上限仍未重连：停止本地在途 turn 并丢弃对应 outbox。
func (r *Runtime) cancelTurnsOnOfflineTimeout() {
	r.runMu.Lock()
	r.offlineTimer = nil
	for _, out := range r.outbox {
		out.aborted = true
		out.frames = nil
		out.sent = 0
	}
	turns := make([]*activeTurn, 0, len(r.turns))
	for _, turn := range r.turns {
		turns = append(turns, turn)
	}
	r.runMu.Unlock()
	for _, turn := range turns {
		turn.cancel()
	}
}

// ---- 一轮执行 ----

func (r *Runtime) runTurn(entry *driverEntry, env *agentprotocol.Envelope, data agentprotocol.TurnStart) {
	r.mu.Lock()
	baseCtx := r.connCtx
	r.mu.Unlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	turnCtx, cancel := context.WithCancel(baseCtx)
	defer cancel()

	turn := &activeTurn{reqID: env.ReqID, agentID: env.AgentID, sessionID: data.SessionID, cancel: cancel}
	r.runMu.Lock()
	r.turns[env.ReqID] = turn
	r.runMu.Unlock()
	defer func() {
		r.runMu.Lock()
		if r.turns[env.ReqID] == turn {
			delete(r.turns, env.ReqID)
		}
		if out := r.outbox[env.ReqID]; out != nil && out.aborted {
			delete(r.outbox, env.ReqID)
		}
		r.runMu.Unlock()
	}()

	media, err := r.downloadMedia(turnCtx, data.SessionID, env.ReqID, data.Media)
	if err != nil {
		r.log.Warn("turn.failed", "reqID", env.ReqID, "error", fmt.Errorf("下载附件失败: %w", err))
		done := agentprotocol.NewEnvelope(agentprotocol.TypeTurnCompleted)
		done.WithData(&agentprotocol.TurnCompleted{Error: "下载附件失败: " + err.Error()})
		r.enqueueTurnFrame(env.AgentID, env.ReqID, done)
		return
	}
	skills := resolveSkills(entry.skills, data.Skills)
	req := driver.TurnRequest{
		UserID:    r.opts.UserID,
		SessionID: data.SessionID,
		ReqID:     env.ReqID,
		ThreadID:  data.ThreadID,
		Content:   data.Content,
		Media:     media,
		Skills:    skills,
		Metadata:  data.Metadata,
	}
	emit := func(ev *messages.Event) {
		if ev == nil {
			return
		}
		logTurnEvent(r.log, env.ReqID, ev)
		frame := agentprotocol.NewEnvelope(agentprotocol.TypeTurnEvent)
		frame.WithData(&agentprotocol.TurnEvent{Event: ev})
		r.enqueueTurnFrame(env.AgentID, env.ReqID, frame)
	}
	r.log.Info("turn.start",
		"reqID", env.ReqID,
		"agentID", env.AgentID,
		"sessionID", data.SessionID,
		"threadID", data.ThreadID,
		"content", oneLine(data.Content, 200),
		"media", len(data.Media),
		"skills", skillNames(skills),
	)
	err = entry.drv.StartTurn(turnCtx, req, emit)
	if err != nil {
		r.log.Warn("turn.completed", "reqID", env.ReqID, "error", err)
	} else {
		r.log.Info("turn.completed", "reqID", env.ReqID)
	}
	done := agentprotocol.NewEnvelope(agentprotocol.TypeTurnCompleted)
	if err != nil {
		done.WithData(&agentprotocol.TurnCompleted{Error: err.Error()})
	}
	r.enqueueTurnFrame(env.AgentID, env.ReqID, done)
}

func (r *Runtime) downloadMedia(ctx context.Context, sessionID, reqID string, refs []agentprotocol.MediaRef) ([]messages.Media, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	sessionKey := strings.TrimSpace(sessionID)
	if sessionKey == "" {
		sessionKey = reqID
	}
	sessionDir := filepath.Join(r.opts.FilesDir, "sessions", safeSegment(sessionKey))
	out := make([]messages.Media, 0, len(refs))
	for _, ref := range refs {
		if ref.FileID == "" {
			continue
		}
		name := filepath.Base(strings.TrimSpace(ref.Name))
		if name == "" || name == "." || name == ".." || name == string(filepath.Separator) {
			name = ref.FileID
		}
		dir := filepath.Join(sessionDir, safeSegment(ref.FileID))
		dst := filepath.Join(dir, name)
		if info, err := os.Stat(dst); err != nil || info.IsDir() || (ref.Size > 0 && info.Size() != ref.Size) {
			dlCtx, cancel := context.WithTimeout(ctx, fileTimeout)
			err := r.api.DownloadFile(dlCtx, r.opts.Token, ref.FileID, dst)
			cancel()
			if err != nil {
				return nil, err
			}
		}
		meta := messages.NewMediaMetaData()
		meta.SetFileName(name)
		meta.SetValue("fileID", ref.FileID)
		meta.SetValue("size", ref.Size)
		out = append(out, messages.Media{
			Type:     ref.Type,
			URL:      dst,
			MimeType: ref.Mime,
			Metadata: meta,
		})
	}
	return out, nil
}

// CallTool 实现 driver.ToolInvoker：调用服务端动态工具并等待 tool.result。
func (r *Runtime) CallTool(ctx context.Context, reqID, name string, args map[string]any) (result string, err error) {
	r.log.Info("tool.call", "reqID", reqID, "name", name, "args", oneLine(compactJSON(args), 200))
	defer func() {
		if err != nil {
			r.log.Warn("tool.result", "reqID", reqID, "name", name, "error", err)
			return
		}
		r.log.Info("tool.result", "reqID", reqID, "name", name, "result", oneLine(result, 200))
	}()

	r.runMu.Lock()
	turn := r.turns[reqID]
	r.runMu.Unlock()
	if turn == nil {
		return "", fmt.Errorf("no active turn for request %s", reqID)
	}
	callID := fmt.Sprintf("%s-%d", reqID, r.seq.Add(1))
	waiter := make(chan *agentprotocol.ToolResult, 1)
	r.runMu.Lock()
	r.tools[callID] = waiter
	r.runMu.Unlock()
	defer func() {
		r.runMu.Lock()
		delete(r.tools, callID)
		r.runMu.Unlock()
	}()

	conn := r.currentConn()
	if conn == nil {
		return "", agentconn.ErrNotConnected
	}
	if err := conn.SendToolCall(turn.agentID, reqID, &agentprotocol.ToolCall{
		CallID: callID,
		Name:   name,
		Args:   args,
	}); err != nil {
		return "", err
	}
	callCtx, cancel := context.WithTimeout(ctx, toolCallTimeout)
	defer cancel()
	select {
	case res, ok := <-waiter:
		if !ok || res == nil {
			return "", errors.New("连接已断开")
		}
		if res.Error != "" {
			return "", errors.New(res.Error)
		}
		return res.Result, nil
	case <-callCtx.Done():
		return "", callCtx.Err()
	}
}

func (r *Runtime) turnEntry(reqID string) *driverEntry {
	r.runMu.Lock()
	turn := r.turns[reqID]
	r.runMu.Unlock()
	if turn == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byAgent[turn.agentID]
}

func (r *Runtime) setStateError(err error) {
	r.mu.Lock()
	r.state.Connecting = false
	r.state.Connected = false
	r.state.Error = err.Error()
	r.mu.Unlock()
	r.notify()
}

func (r *Runtime) notify() {
	if r.opts.OnState != nil {
		r.opts.OnState(r.State())
	}
}

func resolveSkills(available []messages.Skill, names []string) []messages.Skill {
	if len(names) == 0 {
		return nil
	}
	index := make(map[string]messages.Skill, len(available))
	for _, skill := range available {
		index[skill.Name] = skill
	}
	out := make([]messages.Skill, 0, len(names))
	for _, name := range names {
		if skill, ok := index[name]; ok {
			out = append(out, skill)
			continue
		}
		out = append(out, messages.Skill{Name: name, Enabled: true})
	}
	return out
}

// requestIDValue 把协议里的字符串 requestID 还原成 codex 期望的类型（数字 ID 用 int64）。
func requestIDValue(id string) any {
	if id == "" {
		return id
	}
	if n, err := strconv.ParseInt(id, 10, 64); err == nil {
		return n
	}
	return id
}

func safeSegment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "turn"
	}
	var b strings.Builder
	for _, ch := range s {
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', ch == '-', ch == '_':
			b.WriteRune(ch)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}
