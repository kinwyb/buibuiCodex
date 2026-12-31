// Package ext 提供 agent Manager 的扩展实现：会话存储、历史注入与事件补充。
package ext

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

// defaultThreadTTL 会话 thread 复用有效期，与旧逻辑一致（超过 1 小时换新 thread）。
const defaultThreadTTL = time.Hour

var _ agents.Extension = (*SessionExtension)(nil)
var _ agents.RawEventRecorder = (*SessionExtension)(nil)
var _ agents.Background = (*SessionExtension)(nil)

// persistWorkers 落库并发度：同一会话按 key 串行，不同会话可并行写库。
const persistWorkers = 4

// rawDeltaMethods 增量帧只服务实时流，不落库：完整内容随 item/completed 落库，回放也不读取 delta。
var rawDeltaMethods = map[string]bool{
	string(rpcitem.ItemAgentMessageDelta):           true,
	string(rpcitem.ItemReasoningTextDelta):          true,
	string(rpcitem.ItemReasoningSummaryTextDelta):   true,
	string(rpcitem.ItemPlanDelta):                   true,
	string(rpcitem.ItemCommandExecutionOutputDelta): true,
	string(rpcitem.ItemFileChangeOutputDelta):       true,
	string(rpcitem.CommandExecOutputDelta):          true,
	string(rpcitem.ProcessOutputDelta):              true,
}

// SessionExtension 会话生命周期扩展：把会话 / 请求 / thread / turn / 事件记录落到 sessionDB。
//
// 对应旧 core.Manager + cdm.Agent 中分散的 sessionDB 逻辑：
//   - BeforePrompt：保存会话与请求；输入没有指定 thread 时恢复会话最近的有效 thread；
//     解析 /new 命令强制新开 thread；
//   - SupplementEvent：事件落库（供历史回放）与 token 用量更新；
//   - AfterPrompt：保存本轮 thread 与 turn 结果；
//   - OnCancel：把被取消的轮次标记为 interrupted。
type SessionExtension struct {
	agents.BaseExtension
	store     db.ISession
	now       func() time.Time
	threadTTL time.Duration

	runMu       sync.Mutex
	runBindings map[string]turnBinding // reqID -> 本轮 thread / 逻辑 TurnID / 实际 RunTurnID

	// writeMu 保护 writer；writer 为 nil 时落库就地执行（未启动或已停止）。
	writeMu sync.RWMutex
	writer  *common.Worker[persistJob]
}

// persistJob 一次后台落库任务；Key 相同的任务串行执行，保证同一会话写入顺序。
type persistJob struct {
	key string
	fn  func()
}

func (j persistJob) Key() string { return j.key }

// sessionPersistKey 落库调度键：优先按会话，未知会话的原始事件退回按 turn。
func sessionPersistKey(sessionID, runTurnID string) string {
	if sessionID != "" {
		return "session:" + sessionID
	}
	if runTurnID != "" {
		return "turn:" + runTurnID
	}
	return "raw"
}

// turnBinding 是一轮运行期间从事件/元数据确认到的 thread、逻辑 TurnID 与本次 RunTurnID。
// TurnID 是首次问答的 codex turn ID（恢复后保持不变），RunTurnID 是本次实际执行的 turn ID。
type turnBinding struct {
	threadID  string
	turnID    string
	runTurnID string
}

// SessionOption 是 SessionExtension 的构造选项。
type SessionOption func(*SessionExtension)

// WithThreadTTL 设置会话 thread 复用有效期，<=0 时使用默认值 1 小时。
func WithThreadTTL(ttl time.Duration) SessionOption {
	return func(e *SessionExtension) {
		if ttl > 0 {
			e.threadTTL = ttl
		}
	}
}

// NewSessionExtension 创建会话生命周期扩展。
func NewSessionExtension(store db.ISession, opts ...SessionOption) *SessionExtension {
	e := &SessionExtension{
		store:       store,
		now:         time.Now,
		threadTTL:   defaultThreadTTL,
		runBindings: make(map[string]turnBinding),
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// Start 启动后台落库队列（Background 窗口）。
func (e *SessionExtension) Start(context.Context) error {
	if e == nil || e.store == nil {
		return nil
	}
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	if e.writer != nil {
		return nil
	}
	writer := common.NewWorker[persistJob](func(job persistJob) { job.fn() })
	writer.Start(persistWorkers, 0)
	e.writer = writer
	return nil
}

// BeginStop 不关闭队列：agent 收尾期间仍会补发最后一批事件，等 Wait 再排空。
func (e *SessionExtension) BeginStop() {}

// Wait 排空未落库的事件后退出（Background 窗口）。
func (e *SessionExtension) Wait() {
	if e == nil {
		return
	}
	e.writeMu.Lock()
	writer := e.writer
	e.writer = nil
	e.writeMu.Unlock()
	if writer != nil {
		writer.Close(true)
	}
}

// persist 提交一次落库任务；队列未启动或已关闭时就地执行，保证不丢写。
func (e *SessionExtension) persist(key string, fn func()) {
	e.writeMu.RLock()
	writer := e.writer
	e.writeMu.RUnlock()
	if writer == nil || !writer.Push(persistJob{key: key, fn: fn}) {
		fn()
	}
}

// waitPersist 等待指定 key 之前的落库任务完成；收尾帧用它保证「对外结束」时历史已可读。
func (e *SessionExtension) waitPersist(key string) {
	e.writeMu.RLock()
	writer := e.writer
	e.writeMu.RUnlock()
	if writer == nil {
		return
	}
	done := make(chan struct{})
	if !writer.Push(persistJob{key: key, fn: func() { close(done) }}) {
		return
	}
	<-done
}

// BeforePrompt 保存会话与请求，并确定本轮使用的 thread。
func (e *SessionExtension) BeforePrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent) error {
	if e == nil || e.store == nil || state == nil || state.Input == nil || agent == nil {
		return nil
	}
	input := state.Input

	if sender := input.Sender; sender != nil {
		if err := e.store.SessionSave(ctx, &db.Session{
			SessionID: state.SessionID,
			Channel:   sender.Channel,
			AccountID: sender.AccountID,
			ChatID:    sender.ChatID,
			UserID:    sender.SenderID,
		}); err != nil {
			slog.Warn("save session failed", "sessionID", state.SessionID, "error", err)
		}
	}

	// 请求落库：正文为空时用媒体列表代替（纯图片 / 文件消息）
	question := input.Content
	if question == "" {
		if raw, err := json.Marshal(input.Media); err == nil {
			question = string(raw)
		}
	}
	sourceChannel, sourceAccountID, delegationJSON := "", "", ""
	if input.Delegation != nil {
		if input.Delegation.Origin != nil {
			sourceChannel = input.Delegation.Origin.Channel
			sourceAccountID = input.Delegation.Origin.AccountID
		}
		if raw, err := json.Marshal(input.Delegation); err == nil {
			delegationJSON = string(raw)
		}
	}
	if err := e.store.RequestSave(ctx, state.SessionID, state.ReqID, question, agent.AgentID(),
		sourceChannel, sourceAccountID, delegationJSON); err != nil {
		slog.Warn("save request failed", "sessionID", state.SessionID, "reqID", state.ReqID, "error", err)
	}
	// /new 命令强制新开 thread，且不注入历史（与旧 CommandParse 的 "/new " 前缀保持一致）
	if after, ok := strings.CutPrefix(input.Content, "/new "); ok {
		input.Content = after
		meta := ensureMeta(input)
		meta.SetThreadID("")
		meta.SetNoHistory(true)
	} else if input.ThreadID() == "" {
		// 没有显式指定 thread 时复用当前作用域最近的有效 thread；显式指定时不再覆盖。
		if thread := e.store.LastThread(ctx, messages.ThreadKey(state.SessionID, input), agent.AgentID()); thread != nil &&
			!thread.IsDel && e.now().Sub(thread.LastUpdate) <= e.threadTTL {
			meta := ensureMeta(input)
			meta.SetThreadID(thread.ThreadID)
			meta.SetValue(messages.MetaDataAutoThread, true)
		}
	}
	// 本轮 thread 已知时立即落库，保证进程在 Prompt 中途崩溃后恢复扫描仍能拿到 thread_id。
	// TurnID / RunTurnID 等 codex turn.Start 返回后再绑定，不能拿 ReqID 充当 TurnID。
	if threadID := input.ThreadID(); threadID != "" {
		if err := e.store.TurnSave(ctx, &db.SessionTurn{
			ReqID:    state.ReqID,
			ThreadID: threadID,
		}); err != nil {
			slog.Warn("bind thread failed", "reqID", state.ReqID, "error", err)
		}
	}
	return nil
}

// ThreadBound 本轮 thread 确定后立即落库，保证同一轮内的 MCP 工具调用能按 threadId 反查会话用户。
func (e *SessionExtension) ThreadBound(ctx context.Context, state *common.AgentMessage, agent common.IAgent, threadID string) {
	if e == nil || e.store == nil || state == nil || state.Input == nil || agent == nil || threadID == "" {
		return
	}
	e.saveThread(context.WithoutCancel(ctx), state, agent, threadID)
}

// saveThread 保存本轮 thread；thread_id 已存在时只更新 last_update。
func (e *SessionExtension) saveThread(ctx context.Context, state *common.AgentMessage, agent common.IAgent, threadID string) {
	now := e.now()
	if saveErr := e.store.ThreadSave(ctx, &db.SessionThread{
		ThreadID:   threadID,
		SessionID:  state.SessionID,
		ThreadKey:  messages.ThreadKey(state.SessionID, state.Input),
		Agent:      agent.AgentID(),
		CreateTime: now,
		LastUpdate: now,
	}); saveErr != nil {
		slog.Warn("save thread failed", "threadID", threadID, "error", saveErr)
	}
}

// SupplementEvent 落库事件与 token 用量。
//
// 落库放到后台队列：一次事件要写 turn_events 和 token 用量，
// 直接做会把数据库往返压在 codex 读循环上。队列按会话串行，保证同一会话的落库顺序；
// 收尾帧（finished / Terminal error）会等本会话队列排空再返回，保证历史查询能读到完整结果。
func (e *SessionExtension) SupplementEvent(ctx context.Context, state *common.AgentMessage, agent common.IAgent, event *messages.Event) {
	if e == nil || e.store == nil || state == nil || event == nil {
		return
	}
	// 增量帧只服务实时流：完整内容会随 completed 帧落库，不为回放保存碎片
	switch event.Type {
	case messages.EventMessageDelta, messages.EventReasoningDelta:
		return
	}

	raw, err := json.Marshal(event)
	if err != nil {
		slog.Warn("marshal turn event failed", "eventID", event.EventID, "error", err)
		return
	}
	threadID := ""
	if state.Input != nil {
		threadID = state.Input.ThreadID()
	}

	// 保留旧 db.TurnEvent 的列语义：
	// Type/Method/RawData 取自上游 agent 原始事件；TurnID 是首次问答的逻辑 turn ID，
	// RunTurnID 是本次实际 app-server turn ID。
	eventType := string(event.Type)
	method := ""
	rawData := string(raw)
	if meta := event.Metadata; meta != nil {
		if v := meta.GetString(messages.MetaDataRawEventType); v != "" {
			eventType = v
		}
		method = meta.GetString(messages.MetaDataRawEventMethod)
		if v := meta.GetString(messages.MetaDataRawData); v != "" {
			rawData = v
		}
		if threadID == "" {
			threadID = meta.ThreadID()
		}
	}
	// 事件落库不随调用方 ctx 取消：服务 Stop 等待活跃 turn 收尾期间，最后一批事件仍需保留。
	dbCtx := context.WithoutCancel(ctx)
	binding := e.getBinding(state.ReqID)
	turnID, runTurnID := resolveTurnIDs(state, event, binding)
	reqID := state.ReqID

	var turnEvent *db.TurnEvent
	turnEventRunID := ""
	if method != "" {
		if threadID != "" || turnID != "" || runTurnID != "" {
			e.bindTurn(dbCtx, reqID, threadID, turnID, runTurnID)
		}
		// 旧版 turn_events 只保存 codex 协议事件（Method 非空）；
		// finished / error 等业务合成事件没有协议 method，不写 turn_events。
		turnEventRunID = runTurnID
		if turnEventRunID == "" {
			turnEventRunID = turnID
		}
		eventID := stableEventID(reqID, event)
		if turnEventRunID != "" {
			if (method == string(rpcitem.ItemStarted) || method == string(rpcitem.ItemCompleted)) && event.EventID != "" {
				eventID = stableLifecycleEventID(turnEventRunID, event.EventID, method)
			} else {
				eventID = stableRawEventID(turnEventRunID, method, rawData)
			}
		}
		turnEvent = &db.TurnEvent{
			ID:         eventID,
			ThreadID:   threadID,
			TurnID:     turnID,
			RunTurnID:  turnEventRunID,
			Type:       eventType,
			Method:     method,
			RawData:    rawData,
			CreateTime: e.now(),
		}
	}

	hasUsage := event.Type == messages.EventTokenUsage && event.Usage != nil
	usageTurnID := ""
	var lastUsage, totalUsage db.TokenUsage
	var contextWindow int64
	if hasUsage {
		usageTurnID = runTurnID
		if usageTurnID == "" {
			usageTurnID = turnID
		}
		lastUsage = dbTokenUsage(event.Usage.Last)
		contextWindow = event.Usage.ModelContextWindow
		totalUsage = dbTokenUsage(event.Usage.Total)
	}

	key := sessionPersistKey(state.SessionID, turnEventRunID)
	if turnEvent != nil || hasUsage {
		e.persist(key, func() {
			if turnEvent != nil {
				if err := e.store.TurnEventUpsert(dbCtx, turnEvent); err != nil {
					slog.Warn("save turn event failed", "reqID", reqID, "method", method, "error", err)
				}
			}
			if hasUsage {
				if usageTurnID != "" {
					if err := e.store.TurnTokenUsage(dbCtx, usageTurnID, lastUsage, contextWindow); err != nil {
						slog.Warn("save turn token usage failed", "reqID", reqID, "error", err)
					}
				}
				if threadID != "" {
					if err := e.store.ThreadTokenUsage(dbCtx, threadID, totalUsage); err != nil {
						slog.Warn("save thread token usage failed", "threadID", threadID, "error", err)
					}
				}
			}
		})
	}
	// 收尾帧要让前端「看到结束」时历史已经可读：等同会话此前的写入全部完成。
	if event.Type == messages.EventFinished || event.Terminal {
		e.waitPersist(key)
	}
}

// ResolveUnknownTurnState 从会话/轮次记录重建非运行中轮次的消息状态。
// 重启后 app-server 仍在执行的旧 turn、或 turn 结束后迟到的事件走这里：
// 逻辑 TurnID 先查 session_turns.turn_id；查不到时再用 RunTurnID 从 turn_events 反查逻辑 ID。
func (e *SessionExtension) ResolveUnknownTurnState(turnID, runTurnID string) *common.AgentMessage {
	if e == nil || e.store == nil {
		return nil
	}
	ctx := context.Background()
	turn := e.store.TurnQueryByID(ctx, turnID)
	// 事件里的“逻辑 TurnID”可能只是未建立映射的 RunTurnID，查不到时统一用 RunTurnID 反查。
	if turn == nil && runTurnID != "" {
		rows, err := e.store.TurnEventList(ctx, db.TurnEventQuery{
			RunTurnIDs: []string{runTurnID},
			Limit:      1,
		})
		if err == nil && len(rows) > 0 && rows[0].TurnID != "" {
			turn = e.store.TurnQueryByID(ctx, rows[0].TurnID)
		}
	}
	if turn == nil {
		return nil
	}
	session := e.store.SessionQueryByID(ctx, turn.SessionID)
	if session == nil {
		return nil
	}
	input := &messages.InputMessage{
		ID:      turn.ReqID,
		Content: turn.Question,
		Sender: &messages.Sender{
			Session:   turn.SessionID,
			Channel:   session.Channel,
			AccountID: session.AccountID,
			ChatID:    session.ChatID,
			SenderID:  session.UserID,
		},
		Metadata:  messages.NewMetaData(),
		Timestamp: time.Now(),
	}
	if turn.ThreadID != "" {
		input.Metadata.SetThreadID(turn.ThreadID)
	}
	input.Metadata.SetValue(messages.MetaDataRootTurnID, turn.TurnID)
	if turn.RunTurnID != "" {
		input.Metadata.SetValue(messages.MetaDataTurnID, turn.RunTurnID)
	}
	if d := delegationOfRow(*turn); d != nil {
		input.Delegation = d
	}
	return common.NewAgentMessage(input)
}

// RecordRawEvent 持久化没有映射成业务帧的原始 codex 协议事件。
// 原始事件不发布到总线；未知 turn、迟到事件和 error 通知都会落库，增量帧直接跳过。
func (e *SessionExtension) RecordRawEvent(ev *common.RawEvent) {
	if e == nil || e.store == nil || ev == nil || rawDeltaMethods[ev.Method] {
		return
	}
	eventID := ""
	if ev.Method == string(rpcitem.ItemStarted) || ev.Method == string(rpcitem.ItemCompleted) {
		if ev.ItemID != "" {
			eventID = stableLifecycleEventID(ev.RunTurnID, ev.ItemID, ev.Method)
		}
	}
	if eventID == "" {
		if ev.RunTurnID != "" {
			eventID = stableRawEventID(ev.RunTurnID, ev.Method, ev.RawData)
		} else {
			// 无 run turn ID 的事件（如 error 通知）与旧版一致使用随机 ID。
			eventID = uuid.NewV4().String()
		}
	}
	created := ev.Timestamp
	if created.IsZero() {
		created = e.now()
	}
	threadID, turnID, runTurnID := ev.ThreadID, ev.TurnID, ev.RunTurnID
	method := ev.Method
	row := &db.TurnEvent{
		ID:         eventID,
		ThreadID:   threadID,
		TurnID:     turnID,
		RunTurnID:  runTurnID,
		Type:       ev.Type,
		Method:     method,
		RawData:    ev.RawData,
		CreateTime: created,
	}
	e.persist(sessionPersistKey(ev.SessionID, runTurnID), func() {
		if err := e.store.TurnEventUpsert(context.Background(), row); err != nil {
			slog.Warn("save raw turn event failed", "threadID", threadID, "turnID", turnID,
				"runTurnID", runTurnID, "method", method, "error", err)
		}
	})
}

// AfterPrompt 保存本轮 thread 与 turn 结果。
func (e *SessionExtension) AfterPrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent, err error) {
	if e == nil || e.store == nil || state == nil || state.Input == nil || agent == nil {
		return
	}
	now := e.now()
	binding := e.takeBinding(state.ReqID)
	threadID := state.Input.ThreadID()
	if threadID == "" {
		threadID = binding.threadID
	}
	turnID, runTurnID := resolveTurnIDs(state, nil, binding)
	dbCtx := context.WithoutCancel(ctx)
	if threadID != "" {
		e.saveThread(dbCtx, state, agent, threadID)
	}

	answer := state.LastMessage()
	status := db.RecoveryStatusCompleted
	lastErr := ""
	// 中断优先于 err：Stop 强制退出时 Prompt 会同时置 Interrupted 并返回 errAgentStopping，
	// 语义上仍是 interrupted（重启后自动续跑），不能记成 failed。
	if state.Interrupted {
		status = db.RecoveryStatusInterrupted
		if err != nil {
			answer = "错误：" + err.Error()
			lastErr = err.Error()
		}
	} else if err != nil {
		answer = "错误：" + err.Error()
		status = db.RecoveryStatusFailed
		lastErr = err.Error()
	}
	completedAt := now
	turn := &db.SessionTurn{
		ReqID:       state.ReqID,
		TurnID:      turnID,
		RunTurnID:   runTurnID,
		ThreadID:    threadID,
		SessionID:   state.SessionID,
		Agent:       agent.AgentID(),
		Answer:      answer,
		IsCompleted: true,
		CompletedAt: &completedAt,
	}
	if saveErr := e.store.TurnSave(dbCtx, turn); saveErr != nil {
		slog.Warn("save turn failed", "reqID", state.ReqID, "error", saveErr)
	}
	if updateErr := e.store.TurnRecoveryUpdate(dbCtx, state.ReqID, runTurnID, status, lastErr, -1); updateErr != nil {
		slog.Warn("update turn recovery failed", "reqID", state.ReqID, "error", updateErr)
	}
}

// OnCancel 把取消的轮次标记为 interrupted。
func (e *SessionExtension) OnCancel(ctx context.Context, state *common.AgentMessage, agent common.IAgent) {
	if e == nil || e.store == nil || state == nil {
		return
	}
	dbCtx := context.WithoutCancel(ctx)
	binding := e.takeBinding(state.ReqID)
	threadID := ""
	if state.Input != nil {
		threadID = state.Input.ThreadID()
	}
	if threadID == "" {
		threadID = binding.threadID
	}
	turnID, runTurnID := resolveTurnIDs(state, nil, binding)
	completedAt := e.now()
	if err := e.store.TurnSave(dbCtx, &db.SessionTurn{
		ReqID:          state.ReqID,
		SessionID:      state.SessionID,
		ThreadID:       threadID,
		TurnID:         turnID,
		RunTurnID:      runTurnID,
		IsCompleted:    true,
		CompletedAt:    &completedAt,
		RecoveryStatus: db.RecoveryStatusInterrupted,
	}); err != nil {
		slog.Warn("mark cancelled turn failed", "reqID", state.ReqID, "error", err)
	}
}

func ensureMeta(input *messages.InputMessage) *messages.MetaData {
	if input.Metadata == nil {
		input.Metadata = messages.NewMetaData()
	}
	return input.Metadata
}

// resolveTurnIDs 解析逻辑 TurnID 与本次执行 RunTurnID。
// 逻辑 TurnID 是首次问答的 codex turn ID（恢复后保持不变），RunTurnID 是当前实际执行的 turn ID。
// 优先事件元数据，其次输入元数据与本轮绑定；都没有时返回空（不能用 ReqID 代替 TurnID）。
func resolveTurnIDs(state *common.AgentMessage, event *messages.Event, binding turnBinding) (turnID, runTurnID string) {
	if event != nil {
		turnID, runTurnID = turnIDFromMeta(event.Metadata)
	}
	if state != nil && state.Input != nil {
		root, run := turnIDFromMeta(state.Input.Metadata)
		if turnID == "" {
			turnID = root
		}
		if runTurnID == "" {
			runTurnID = run
		}
	}
	if turnID == "" {
		turnID = binding.turnID
	}
	if runTurnID == "" {
		runTurnID = binding.runTurnID
	}
	if turnID == "" {
		turnID = runTurnID
	}
	if runTurnID == "" {
		runTurnID = turnID
	}
	return turnID, runTurnID
}

func (e *SessionExtension) getBinding(reqID string) turnBinding {
	e.runMu.Lock()
	defer e.runMu.Unlock()
	return e.runBindings[reqID]
}

// bindTurn 记录本轮的 thread、逻辑 TurnID 与实际 RunTurnID，并同步到 session_turns。
func (e *SessionExtension) bindTurn(ctx context.Context, reqID, threadID, turnID, runTurnID string) {
	if reqID == "" {
		return
	}
	e.runMu.Lock()
	if e.runBindings == nil {
		e.runBindings = make(map[string]turnBinding)
	}
	b := e.runBindings[reqID]
	changed := false
	if threadID != "" && b.threadID != threadID {
		b.threadID = threadID
		changed = true
	}
	if turnID != "" && b.turnID != turnID {
		b.turnID = turnID
		changed = true
	}
	if runTurnID != "" && b.runTurnID != runTurnID {
		b.runTurnID = runTurnID
		changed = true
	}
	if changed {
		e.runBindings[reqID] = b
	}
	e.runMu.Unlock()
	if !changed {
		return
	}
	if err := e.store.TurnSave(ctx, &db.SessionTurn{
		ReqID:     reqID,
		ThreadID:  b.threadID,
		TurnID:    b.turnID,
		RunTurnID: b.runTurnID,
	}); err != nil {
		slog.Warn("bind turn failed", "reqID", reqID, "threadID", b.threadID,
			"turnID", b.turnID, "runTurnID", b.runTurnID, "error", err)
	}
}

func (e *SessionExtension) takeBinding(reqID string) turnBinding {
	e.runMu.Lock()
	defer e.runMu.Unlock()
	b := e.runBindings[reqID]
	delete(e.runBindings, reqID)
	return b
}

// stableEventID 生成幂等的事件 ID：同一轮同一事件重复下发时覆盖而不是新增。
func stableEventID(turnID string, event *messages.Event) string {
	if event.EventID == "" {
		return uuid.NewV4().String()
	}
	sum := sha256.Sum256([]byte(string(event.Type) + "\x00" + turnID + "\x00" + event.EventID))
	return "evt:" + hex.EncodeToString(sum[:16])
}

// stableLifecycleEventID 与旧链路一致：item 生命周期事件使用 (method, runTurnID, itemID) 生成稳定 ID。
func stableLifecycleEventID(runTurnID, itemID, method string) string {
	sum := sha256.Sum256([]byte(method + "\x00" + runTurnID + "\x00" + itemID))
	return "evt:" + hex.EncodeToString(sum[:16])
}

// stableRawEventID 为原始协议事件生成稳定 ID，保证原始落库通道与扩展落库幂等。
func stableRawEventID(runTurnID, method, rawData string) string {
	sum := sha256.Sum256([]byte(method + "\x00" + runTurnID + "\x00" + rawData))
	return "evt:" + hex.EncodeToString(sum[:16])
}

func dbTokenUsage(detail messages.TokenDetail) db.TokenUsage {
	return db.TokenUsage{
		TotalTokens:           detail.TotalTokens,
		InputTokens:           detail.InputTokens,
		CachedInputTokens:     detail.CachedInputTokens,
		CacheWriteInputTokens: detail.CacheWriteInputTokens,
		OutputTokens:          detail.OutputTokens,
		ReasoningOutputTokens: detail.ReasoningOutputTokens,
	}
}
