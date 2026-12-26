package ext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
	"github.com/kinwyb/buibuiCodex/internal/delegation"
)

const (
	// recoveryConcurrency 启动时同时恢复的会话数。
	recoveryConcurrency = 4

	defaultRecoveryScanAge     = 7 * 24 * time.Hour
	defaultRecoveryMaxAttempts = 3
	defaultRecoveryScanLimit   = 200

	// recoveryPrompt 与 Codex 自身的 daemon recovery 提示保持一致：
	// 要求模型先检查当前状态，避免把已经完成的工具操作再执行一遍。
	recoveryPrompt = "The server restarted and interrupted the previous turn. " +
		"Continue the unfinished work from the saved conversation. " +
		"Check the current state before repeating actions that may already have completed."
)

// RecoveryHost 是会话恢复扩展依赖的 manager 能力。
type RecoveryHost interface {
	// Agents 返回已注册的 agent 实例。
	Agents() []common.IAgent
	// EmitEvent 走 manager 的统一事件链路（路径转换、事件补充、发布）。
	EmitEvent(ctx context.Context, state *common.AgentMessage, agent common.IAgent, event *messages.Event)
	// TrackSessionTurn 在恢复续跑期间登记 session 当前 turn 的 agent 与线程作用域；
	// agent 为 nil 时清除，供审批/取消/steer 路由与按线程取消使用。
	TrackSessionTurn(sessionID string, agent common.IAgent, threadKey string)
}

// TurnInspector 由支持回读历史 turn 状态的 agent 实现（如 codex.Agent）。
type TurnInspector interface {
	InspectTurn(ctx context.Context, threadID, runTurnID string) (*common.TurnState, error)
}

// TurnReconciler 对账并补齐指定逻辑轮次缺失的 completed 事件（由 EventReconcileExtension 实现）。
type TurnReconciler interface {
	ReconcileTurn(ctx context.Context, agent common.IAgent, threadID, logicalTurnID, runTurnID string)
}

var _ agents.Extension = (*SessionRecoveryExtension)(nil)
var _ agents.Background = (*SessionRecoveryExtension)(nil)

// SessionRecoveryExtension 会话恢复扩展：启动时扫描上次异常退出 / 停止时未完成的轮次并自动续跑。
//
// 判定逻辑沿用旧 recovery：
//   - completed：补写最终答案并标记完成，不再启动新 turn；
//   - failed：标记失败；
//   - inProgress 且 thread 仍 active：跳过（其他客户端还在执行）；
//   - interrupted / 残留 inProgress：用恢复提示词启动续跑，并挂回原逻辑 turn。
//
// 同一 session 的恢复期间，普通消息会在 BeforePrompt 里等待，避免与恢复 turn 争用同一 thread。
type SessionRecoveryExtension struct {
	agents.BaseExtension
	store db.ISession
	host  RecoveryHost
	now   func() time.Time

	scanAge       time.Duration
	maxAttempts   int
	gate          <-chan struct{}
	reconciler    TurnReconciler
	delegationRec delegation.Recovery

	mu        sync.Mutex
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	running   bool
	ready     chan struct{}
	readyDone bool
	sessions  map[string]chan struct{} // sessionID -> 恢复完成信号
}

// RecoveryOption 是 SessionRecoveryExtension 的构造选项。
type RecoveryOption func(*SessionRecoveryExtension)

// WithRecoveryGate 设置恢复扫描门闩：门闩关闭前不扫描待恢复对话（等 ws / runner 等上层就绪）。
func WithRecoveryGate(gate <-chan struct{}) RecoveryOption {
	return func(e *SessionRecoveryExtension) {
		e.gate = gate
	}
}

// WithRecoveryMaxAttempts 设置单个轮次的最大恢复次数，<=0 时使用默认值 3。
func WithRecoveryMaxAttempts(n int) RecoveryOption {
	return func(e *SessionRecoveryExtension) {
		if n > 0 {
			e.maxAttempts = n
		}
	}
}

// WithRecoveryScanAge 设置恢复扫描的时间窗口，<=0 时使用默认值 7 天。
func WithRecoveryScanAge(d time.Duration) RecoveryOption {
	return func(e *SessionRecoveryExtension) {
		if d > 0 {
			e.scanAge = d
		}
	}
}

// WithTurnReconciler 注入事件对账器：收尾或续跑前先补齐旧 run 缺失的 completed 事件。
func WithTurnReconciler(r TurnReconciler) RecoveryOption {
	return func(e *SessionRecoveryExtension) {
		e.reconciler = r
	}
}

// WithDelegationRecovery 注入数字分身恢复协调器：恢复委派任务并回发结果/失败原因。
func WithDelegationRecovery(rec delegation.Recovery) RecoveryOption {
	return func(e *SessionRecoveryExtension) {
		e.delegationRec = rec
	}
}

// NewSessionRecoveryExtension 创建会话恢复扩展。
// host 通常传入 *agents.Manager；store 为会话存储。
func NewSessionRecoveryExtension(store db.ISession, host RecoveryHost, opts ...RecoveryOption) *SessionRecoveryExtension {
	e := &SessionRecoveryExtension{
		store:       store,
		host:        host,
		now:         time.Now,
		scanAge:     defaultRecoveryScanAge,
		maxAttempts: defaultRecoveryMaxAttempts,
		sessions:    make(map[string]chan struct{}),
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// Start 启动恢复扫描（Background 窗口）。
func (e *SessionRecoveryExtension) Start(ctx context.Context) error {
	if e == nil || e.store == nil || e.host == nil {
		return nil
	}
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return nil
	}
	e.ctx, e.cancel = context.WithCancel(ctx)
	e.running = true
	e.ready = make(chan struct{})
	e.readyDone = false
	e.wg.Add(1)
	e.mu.Unlock()
	go e.loop()
	return nil
}

// BeginStop 停止扫描新任务，但不等待已启动的续跑（由 agent.Stop 负责收口）。
func (e *SessionRecoveryExtension) BeginStop() {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.running = false
	cancel := e.cancel
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Wait 等待恢复 goroutine 退出（Background 窗口）。
func (e *SessionRecoveryExtension) Wait() {
	if e == nil {
		return
	}
	e.wg.Wait()
}

// BeforePrompt 等同一 session 的恢复完成后再开始普通对话，避免恢复 turn 与新 turn 争用同一 thread。
func (e *SessionRecoveryExtension) BeforePrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent) error {
	if e == nil || state == nil {
		return nil
	}
	return e.WaitSession(ctx, state.SessionID)
}

// WaitSession 等待同一 session 的恢复结束。
func (e *SessionRecoveryExtension) WaitSession(ctx context.Context, sessionID string) error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	ready := e.ready
	e.mu.Unlock()
	if ready != nil {
		select {
		case <-ready:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	e.mu.Lock()
	ch := e.sessions[sessionID]
	e.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *SessionRecoveryExtension) loop() {
	defer e.wg.Done()
	defer e.markReady()
	if !e.waitGate() {
		return
	}

	type recoveryTask struct {
		row   db.SessionTurn
		agent common.IAgent
	}
	var tasks []recoveryTask
	since := e.now().Add(-e.scanAge)
	for _, agent := range e.host.Agents() {
		if e.ctx == nil || e.ctx.Err() != nil {
			return
		}
		rows, err := e.store.TurnListRecoverableByAgent(e.ctx, agent.AgentID(), since, defaultRecoveryScanLimit)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				slog.Error("扫描待恢复对话失败", "agent", agent.AgentID(), "error", err)
			}
			continue
		}
		for _, row := range e.latestPerThread(rows) {
			e.markSession(row.SessionID)
			tasks = append(tasks, recoveryTask{row: row, agent: agent})
		}
	}
	// 先把所有待恢复 session 标记出来再执行，新 Prompt 在 WaitSession 里不会抢跑。
	e.markReady()

	// 不同 session 的恢复互不影响，有界并发执行：串行时一个长 turn 会拖住全部待恢复会话。
	sem := make(chan struct{}, recoveryConcurrency)
	var wg sync.WaitGroup
	for _, task := range tasks {
		if e.ctx == nil || e.ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(row db.SessionTurn, agent common.IAgent) {
			defer wg.Done()
			defer func() { <-sem }()
			e.recoverOne(row, agent)
		}(task.row, task.agent)
	}
	wg.Wait()
}

// latestPerThread 同一 thread 只保留最新的待恢复记录，旧记录标记 superseded。
func (e *SessionRecoveryExtension) latestPerThread(rows []db.SessionTurn) []db.SessionTurn {
	byThread := make(map[string]db.SessionTurn, len(rows))
	order := make([]string, 0, len(rows))
	for _, row := range rows {
		if old, ok := byThread[row.ThreadID]; ok {
			if old.Seq > row.Seq {
				continue
			}
			if err := e.store.TurnRecoveryUpdate(context.Background(), old.ReqID, "",
				db.RecoveryStatusFailed, "superseded by newer turn", old.RecoveryAttempt); err != nil {
				slog.Warn("标记旧恢复记录失败", "reqID", old.ReqID, "error", err)
			}
		} else {
			order = append(order, row.ThreadID)
		}
		byThread[row.ThreadID] = row
	}
	out := make([]db.SessionTurn, 0, len(order))
	for _, threadID := range order {
		out = append(out, byThread[threadID])
	}
	return out
}

func (e *SessionRecoveryExtension) recoverOne(row db.SessionTurn, agent common.IAgent) {
	ch := e.sessionChannel(row.SessionID)
	defer e.clearSession(row.SessionID, ch)

	if row.RecoveryAttempt >= e.maxAttempts {
		e.failRecovery(row, fmt.Errorf("recovery attempts exceeded: %d", row.RecoveryAttempt), row.RecoveryAttempt)
		return
	}
	attempt := row.RecoveryAttempt + 1
	e.markRecoveryStatus(row, db.RecoveryStatusRecovering, "", attempt)

	inspector, ok := agent.(TurnInspector)
	if !ok {
		e.markRecoveryStatus(row, db.RecoveryStatusInterrupted, "agent 不支持会话恢复", attempt)
		return
	}
	runTurnID := row.RunTurnID
	if runTurnID == "" {
		runTurnID = row.TurnID
	}
	inspectCtx, cancel := e.operationContext(30 * time.Second)
	turnState, err := inspector.InspectTurn(inspectCtx, row.ThreadID, runTurnID)
	cancel()
	if err != nil {
		e.markRecoveryStatus(row, db.RecoveryStatusInterrupted, fmt.Sprintf("恢复 thread 失败: %v", err), attempt)
		return
	}

	switch turnState.Status {
	case "completed":
		e.reconcileTurn(row, agent)
		e.finalizeCompleted(row, turnState.Answer)
		return
	case "failed":
		message := turnState.Error
		if message == "" {
			message = "turn failed"
		}
		e.reconcileTurn(row, agent)
		e.failRecovery(row, errors.New(message), attempt)
		return
	case "inProgress":
		if turnState.Active {
			slog.Warn("thread 仍在运行，跳过自动恢复", "threadID", row.ThreadID, "runTurnID", runTurnID)
			e.markRecoveryStatus(row, db.RecoveryStatusRecovering, "thread is still active", attempt)
			return
		}
	}
	e.reconcileTurn(row, agent)
	e.continueTurn(row, agent, attempt)
}

// reconcileTurn 在恢复收尾/续跑前补齐旧 run 缺失的 completed 事件；失败只记日志。
func (e *SessionRecoveryExtension) reconcileTurn(row db.SessionTurn, agent common.IAgent) {
	if e.reconciler == nil || agent == nil {
		return
	}
	logicalTurnID := row.TurnID
	if logicalTurnID == "" {
		logicalTurnID = row.RunTurnID
	}
	if logicalTurnID == "" {
		slog.Warn("缺少逻辑 turn ID，跳过事件对账", "reqID", row.ReqID)
		return
	}
	// 续跑后 session_turns.run_turn_id 会被更新为新 run，优先按最新值对账。
	runTurnID := row.RunTurnID
	if current := e.store.TurnQueryByID(context.Background(), logicalTurnID); current != nil && current.RunTurnID != "" {
		runTurnID = current.RunTurnID
	}
	if runTurnID == "" {
		runTurnID = logicalTurnID
	}
	ctx, cancel := e.operationContext(30 * time.Second)
	defer cancel()
	e.reconciler.ReconcileTurn(ctx, agent, row.ThreadID, logicalTurnID, runTurnID)
}

func (e *SessionRecoveryExtension) finalizeCompleted(row db.SessionTurn, answer string) {
	completedAt := e.now()
	if err := e.store.TurnSave(context.Background(), &db.SessionTurn{
		ReqID:       row.ReqID,
		Answer:      answer,
		IsCompleted: true,
		CompletedAt: &completedAt,
	}); err != nil {
		slog.Warn("补写恢复完成状态失败", "reqID", row.ReqID, "error", err)
	}
	e.markRecoveryStatus(row, db.RecoveryStatusCompleted, "", row.RecoveryAttempt)
	// 原 turn 已完成但进程在回发前中断：补发最终结果，避免来源渠道收不到回复。
	if d := delegationOfRow(row); d != nil {
		content := answer
		if content == "" {
			content = "任务已完成，但系统未返回文本结果"
		}
		e.replyDelegation(d.Origin, content)
	}
}

func (e *SessionRecoveryExtension) continueTurn(row db.SessionTurn, agent common.IAgent, attempt int) {
	if e.ctx == nil || e.ctx.Err() != nil {
		return
	}
	state := e.buildState(row, agent)
	if e.host != nil {
		e.host.TrackSessionTurn(row.SessionID, agent, messages.ThreadKey(state.SessionID, state.Input))
		defer e.host.TrackSessionTurn(row.SessionID, nil, "")
	}
	if err := e.resumeDelegation(state, row); err != nil {
		e.failRecovery(row, fmt.Errorf("恢复数字分身执行器失败: %w", err), attempt)
		return
	}
	err := agent.Prompt(e.ctx, state)
	turnID, runTurnID := turnIDFromMeta(state.Input.Metadata)
	if turnID != "" || runTurnID != "" {
		if saveErr := e.store.TurnSave(context.Background(), &db.SessionTurn{
			ReqID:     row.ReqID,
			TurnID:    turnID,
			RunTurnID: runTurnID,
		}); saveErr != nil {
			slog.Warn("保存恢复 turn ID 失败", "reqID", row.ReqID,
				"turnID", turnID, "runTurnID", runTurnID, "error", saveErr)
		}
	}
	// 续跑 turn 的 started 若未收到 completed，同样在收尾前对账补齐。
	e.reconcileTurn(row, agent)
	if err == nil {
		completedAt := e.now()
		if saveErr := e.store.TurnSave(context.Background(), &db.SessionTurn{
			ReqID:       row.ReqID,
			TurnID:      turnID,
			RunTurnID:   runTurnID,
			Answer:      state.LastMessage(),
			IsCompleted: true,
			CompletedAt: &completedAt,
		}); saveErr != nil {
			slog.Warn("保存恢复结果失败", "reqID", row.ReqID, "error", saveErr)
		}
		e.markRecoveryStatus(row, db.RecoveryStatusCompleted, "", attempt)
		// 与普通收尾保持一致：恢复成功也发 finished
		if state.EventHandler != nil {
			out := state.BuildEvent()
			out.Type = messages.EventFinished
			out.Message = &messages.Message{Role: messages.RoleSystem}
			state.EventHandler(out)
		}
		return
	}

	status := db.RecoveryStatusFailed
	if state.Interrupted {
		status = db.RecoveryStatusInterrupted
	}
	e.markRecoveryStatus(row, status, err.Error(), attempt)
	if !state.Interrupted && state.EventHandler != nil {
		out := state.BuildEvent()
		out.Type = messages.EventError
		out.Terminal = true
		out.Message = &messages.Message{Role: messages.RoleSystem, Content: "恢复执行失败：" + err.Error()}
		state.EventHandler(out)
	}
}

// buildState 构造恢复续跑的消息状态，事件通过 host.EmitEvent 走 manager 的统一事件链路。
func (e *SessionRecoveryExtension) buildState(row db.SessionTurn, agent common.IAgent) *common.AgentMessage {
	input := &messages.InputMessage{
		ID:       row.ReqID,
		Content:  recoveryPrompt,
		Sender:   &messages.Sender{Session: row.SessionID},
		Metadata: messages.NewMetaData(),
	}
	if session := e.store.SessionQueryByID(context.Background(), row.SessionID); session != nil {
		input.Sender.Channel = session.Channel
		input.Sender.AccountID = session.AccountID
		input.Sender.ChatID = session.ChatID
		input.Sender.SenderID = session.UserID
	}
	if d := delegationOfRow(row); d != nil {
		input.Delegation = d
	}
	if row.ThreadID != "" {
		input.Metadata.SetThreadID(row.ThreadID)
	}
	logicalTurnID := row.TurnID
	if logicalTurnID == "" {
		logicalTurnID = row.RunTurnID
	}
	if logicalTurnID != "" {
		input.Metadata.SetValue(messages.MetaDataRecoveryTurnID, logicalTurnID)
	}

	state := common.NewAgentMessage(input)
	ctx := e.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	var seq atomic.Int64
	state.EventHandler = func(event *messages.Event) {
		if event.Type != "" {
			event.ChunkIndex = int(seq.Add(1))
		}
		e.host.EmitEvent(ctx, state, agent, event)
	}
	return state
}

func (e *SessionRecoveryExtension) markRecoveryStatus(row db.SessionTurn, status, lastError string, attempt int) {
	// runTurnID 传空：续跑后的实际 RunTurnID 由 continueTurn / 会话扩展更新，这里不覆盖。
	if err := e.store.TurnRecoveryUpdate(context.Background(), row.ReqID, "", status, lastError, attempt); err != nil {
		slog.Warn("更新恢复状态失败", "reqID", row.ReqID, "status", status, "error", err)
	}
}

// failRecovery 把恢复标记为终态失败，并在数字分身任务时回发失败原因。
func (e *SessionRecoveryExtension) failRecovery(row db.SessionTurn, err error, attempt int) {
	message := ""
	if err != nil {
		message = err.Error()
	}
	e.markRecoveryStatus(row, db.RecoveryStatusFailed, message, attempt)
	if d := delegationOfRow(row); d != nil {
		e.replyDelegation(d.Origin, "数字分身任务恢复失败："+message)
	}
}

// resumeDelegation 在启动恢复 continuation 前确保数字分身执行器在线并恢复结果回发跟踪。
func (e *SessionRecoveryExtension) resumeDelegation(state *common.AgentMessage, row db.SessionTurn) error {
	d := state.Input.Delegation
	if d == nil {
		return nil
	}
	if e.delegationRec == nil {
		return errors.New("数字分身恢复未启用")
	}
	userID := ""
	if state.Input.Sender != nil {
		userID = state.Input.Sender.AccountID
		if userID == "" {
			userID = state.Input.Sender.SenderID
		}
	}
	ctx, cancel := e.operationContext(2 * time.Minute)
	defer cancel()
	updated, err := e.delegationRec.ResumeDelegation(ctx, delegation.ResumeRequest{
		ReqID:      row.ReqID,
		SessionID:  row.SessionID,
		UserID:     userID,
		CreatedAt:  row.CreatedAt,
		Delegation: *d,
	})
	if err != nil {
		return err
	}
	state.Input.Delegation = &updated
	return nil
}

// replyDelegation 把恢复结果或失败原因回发数字分身来源渠道。
func (e *SessionRecoveryExtension) replyDelegation(origin *messages.DelegationOrigin, content string) {
	if e.delegationRec == nil || origin == nil || origin.Channel == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.delegationRec.ReplyDelegation(ctx, *origin, content); err != nil {
		slog.Warn("回发数字分身恢复结果失败", "channel", origin.Channel, "error", err)
	}
}

func (e *SessionRecoveryExtension) waitGate() bool {
	e.mu.Lock()
	gate := e.gate
	e.mu.Unlock()
	if gate == nil {
		return true
	}
	select {
	case <-gate:
		return true
	case <-e.ctx.Done():
		return false
	}
}

func (e *SessionRecoveryExtension) markReady() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ready != nil && !e.readyDone {
		e.readyDone = true
		close(e.ready)
	}
}

func (e *SessionRecoveryExtension) markSession(sessionID string) chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sessions == nil {
		e.sessions = make(map[string]chan struct{})
	}
	if ch := e.sessions[sessionID]; ch != nil {
		return ch
	}
	ch := make(chan struct{})
	e.sessions[sessionID] = ch
	return ch
}

func (e *SessionRecoveryExtension) sessionChannel(sessionID string) chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sessions[sessionID]
}

func (e *SessionRecoveryExtension) clearSession(sessionID string, ch chan struct{}) {
	if ch == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sessions[sessionID] == ch {
		delete(e.sessions, sessionID)
		close(ch)
	}
}

func (e *SessionRecoveryExtension) operationContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	base := e.ctx
	if base == nil {
		base = context.Background()
	}
	if timeout > 0 {
		return context.WithTimeout(base, timeout)
	}
	return context.WithCancel(base)
}

func delegationOfRow(row db.SessionTurn) *messages.DelegationContext {
	if row.Delegation == "" {
		return nil
	}
	var d messages.DelegationContext
	if err := json.Unmarshal([]byte(row.Delegation), &d); err != nil {
		slog.Warn("解析数字分身委派上下文失败", "reqID", row.ReqID, "error", err)
		return nil
	}
	return &d
}
