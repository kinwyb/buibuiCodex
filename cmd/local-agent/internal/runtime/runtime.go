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
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/agentconn"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/driver"
	"github.com/kinwyb/buibuiCodex/cmd/local-agent/internal/settings"
	agentprotocol "github.com/kinwyb/buibuiCodex/internal/agents/remote/protocol"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
)

const (
	httpTimeout     = 15 * time.Second
	fileTimeout     = 5 * time.Minute
	toolCallTimeout = 10 * time.Minute
)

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

// Options 构造运行时依赖。
type Options struct {
	BaseURL  string
	Token    string
	UserID   string
	Settings settings.Settings
	// FilesDir 入站文件本机暂存根目录
	FilesDir string
	OnState  func(State)
	Logger   *slog.Logger
	// NewDriver 测试可注入；为空时按 profile.Driver 创建真实 driver
	NewDriver func(profile settings.Profile, upload driver.UploadFunc) (driver.Driver, error)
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

// Runtime 本机执行运行时。
type Runtime struct {
	opts Options
	api  *api.Client
	log  *slog.Logger

	mu       sync.Mutex
	state    State
	profiles map[string]driverEntry      // profileID -> entry（连接前）
	byAgent  map[string]*driverEntry     // agentID -> entry（hello.ack 后）
	missing  map[string]settings.Profile // profileID -> 尚未绑定 agentID 的 profile
	hello    []agentprotocol.AgentProfile
	conn     *agentconn.Client

	runMu sync.Mutex
	turns map[string]*activeTurn                    // reqID -> turn
	tools map[string]chan *agentprotocol.ToolResult // callID -> waiter
	seq   atomic.Int64

	connCtx    context.Context
	connCancel context.CancelFunc
}

// New 创建运行时。
func New(opts Options) *Runtime {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.NewDriver == nil {
		opts.NewDriver = defaultNewDriver
	}
	return &Runtime{
		opts:     opts,
		api:      api.New(opts.BaseURL, httpTimeout),
		log:      opts.Logger,
		profiles: make(map[string]driverEntry),
		byAgent:  make(map[string]*driverEntry),
		missing:  make(map[string]settings.Profile),
		turns:    make(map[string]*activeTurn),
		tools:    make(map[string]chan *agentprotocol.ToolResult),
	}
}

func defaultNewDriver(p settings.Profile, upload driver.UploadFunc) (driver.Driver, error) {
	switch p.Driver {
	case settings.DriverCodex, "":
		return driver.NewCodex(driver.CodexConfig{
			ProfileID:   p.ID,
			Model:       p.Model,
			CodexBin:    p.CodexBin,
			WorkDir:     p.WorkDir,
			Description: p.Description,
			Env:         p.Env,
			UploadFile:  upload,
		}), nil
	default:
		return nil, fmt.Errorf("暂不支持的 driver: %s", p.Driver)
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

	wsURL, err := r.api.AgentWSURL(r.opts.Token)
	if err != nil {
		cancel()
		closeDrivers(profiles)
		return err
	}

	r.mu.Lock()
	r.profiles = profiles
	r.hello = helloAgents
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
	r.mu.Lock()
	cancel := r.connCancel
	conn := r.conn
	profiles := r.profiles
	r.conn = nil
	r.connCtx = nil
	r.connCancel = nil
	r.profiles = make(map[string]driverEntry)
	r.byAgent = make(map[string]*driverEntry)
	r.missing = make(map[string]settings.Profile)
	r.hello = nil
	r.state = State{}
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if conn != nil {
		conn.Close()
	}
	closeDrivers(profiles)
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
		Version: agentprotocol.Version,
		Agents:  append([]agentprotocol.AgentProfile(nil), r.hello...),
		Runner:  &agentprotocol.RunnerState{Enabled: cfg.RunnerEnabled, TwinProfile: cfg.TwinProfile},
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

	for _, binding := range ack.Agents {
		r.registerServerTools(binding)
	}
	r.notify()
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
	drv.SetServerTools(binding.Tools, r)
}

// OnTurnStart 处理新的一轮（异步执行，不阻塞读循环）。
func (r *Runtime) OnTurnStart(env *agentprotocol.Envelope, data agentprotocol.TurnStart) {
	r.mu.Lock()
	entry := r.byAgent[env.AgentID]
	r.mu.Unlock()
	if entry == nil {
		if conn := r.currentConn(); conn != nil {
			_ = conn.SendTurnCompleted(env.AgentID, env.ReqID, fmt.Errorf("未知 agent: %s", env.AgentID))
		}
		return
	}
	go r.runTurn(entry, env, data)
}

func (r *Runtime) OnTurnSteer(env *agentprotocol.Envelope, data agentprotocol.TurnSteer) {
	entry := r.turnEntry(env.ReqID)
	if entry == nil {
		return
	}
	if err := entry.drv.Steer(context.Background(), env.ReqID, data.Content); err != nil {
		r.log.Warn("steer failed", "reqID", env.ReqID, "error", err)
	}
}

func (r *Runtime) OnTurnCancel(env *agentprotocol.Envelope) {
	entry := r.turnEntry(env.ReqID)
	if entry == nil {
		return
	}
	if err := entry.drv.Cancel(context.Background(), env.ReqID); err != nil {
		r.log.Warn("cancel failed", "reqID", env.ReqID, "error", err)
	}
}

func (r *Runtime) OnApprovalRespond(env *agentprotocol.Envelope, data agentprotocol.ApprovalRespond) {
	entry := r.turnEntry(env.ReqID)
	if entry == nil {
		return
	}
	decision := messages.ApprovalDecision(data.Decision)
	if err := entry.drv.Approve(requestIDValue(data.RequestID), decision); err != nil {
		r.log.Warn("approval respond failed", "reqID", env.ReqID, "error", err)
	}
}

func (r *Runtime) OnUserInputRespond(env *agentprotocol.Envelope, data agentprotocol.UserInputRespond) {
	entry := r.turnEntry(env.ReqID)
	if entry == nil {
		return
	}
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

// OnExecutorOpen / OnExecutorClose / OnExecutorSessions：本机 runner 在 P3 接入，P2 先留空。
func (r *Runtime) OnExecutorOpen(env *agentprotocol.Envelope, data agentprotocol.ExecutorOpen) {
	r.log.Info("executor.open ignored (runner not implemented yet)", "mode", data.Mode)
}

func (r *Runtime) OnExecutorClose(env *agentprotocol.Envelope, data agentprotocol.ExecutorClose) {
	r.log.Info("executor.close ignored (runner not implemented yet)", "reason", data.Reason)
}

func (r *Runtime) OnExecutorSessions() []agentprotocol.ExecutorSession {
	return nil
}

// OnDisconnected 断线：结束在途 turn 与等待中的工具调用，等待自动重连。
func (r *Runtime) OnDisconnected(err error) {
	r.runMu.Lock()
	turns := make([]*activeTurn, 0, len(r.turns))
	for _, turn := range r.turns {
		turns = append(turns, turn)
	}
	clear(r.turns)
	for callID, waiter := range r.tools {
		close(waiter)
		delete(r.tools, callID)
	}
	r.runMu.Unlock()
	for _, turn := range turns {
		turn.cancel()
	}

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
		r.runMu.Unlock()
	}()

	media, cleanup, err := r.downloadMedia(turnCtx, env.ReqID, data.Media)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		if conn := r.currentConn(); conn != nil {
			_ = conn.SendTurnCompleted(env.AgentID, env.ReqID, fmt.Errorf("下载附件失败: %w", err))
		}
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
		conn := r.currentConn()
		if conn == nil {
			return
		}
		if err := conn.SendTurnEvent(env.AgentID, env.ReqID, ev); err != nil {
			r.log.Warn("send turn event failed", "reqID", env.ReqID, "error", err)
		}
	}
	err = entry.drv.StartTurn(turnCtx, req, emit)
	if conn := r.currentConn(); conn != nil {
		if sendErr := conn.SendTurnCompleted(env.AgentID, env.ReqID, err); sendErr != nil {
			r.log.Warn("send turn completed failed", "reqID", env.ReqID, "error", sendErr)
		}
	}
}

func (r *Runtime) downloadMedia(ctx context.Context, reqID string, refs []agentprotocol.MediaRef) ([]messages.Media, func(), error) {
	if len(refs) == 0 {
		return nil, nil, nil
	}
	dir := filepath.Join(r.opts.FilesDir, safeSegment(reqID))
	cleanup := func() { _ = os.RemoveAll(dir) }
	out := make([]messages.Media, 0, len(refs))
	for _, ref := range refs {
		if ref.FileID == "" {
			continue
		}
		name := filepath.Base(strings.TrimSpace(ref.Name))
		if name == "" || name == "." || name == string(filepath.Separator) {
			name = ref.FileID
		}
		dst := filepath.Join(dir, name)
		dlCtx, cancel := context.WithTimeout(ctx, fileTimeout)
		err := r.api.DownloadFile(dlCtx, r.opts.Token, ref.FileID, dst)
		cancel()
		if err != nil {
			cleanup()
			return nil, nil, err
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
	return out, cleanup, nil
}

// CallTool 实现 driver.ToolInvoker：调用服务端动态工具并等待 tool.result。
func (r *Runtime) CallTool(ctx context.Context, reqID, name string, args map[string]any) (string, error) {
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
