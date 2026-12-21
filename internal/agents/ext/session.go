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
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/common/messages"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

// defaultThreadTTL 会话 thread 复用有效期，与旧逻辑一致（超过 1 小时换新 thread）。
const defaultThreadTTL = time.Hour

var _ agents.Extension = (*SessionExtension)(nil)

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

	runMu    sync.Mutex
	runTurns map[string]string // reqID -> 本轮实际 app-server turn ID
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
		store:     store,
		now:       time.Now,
		threadTTL: defaultThreadTTL,
		runTurns:  make(map[string]string),
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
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
	// 逻辑轮次 ID 使用请求 ID；RunTurnID 等实际 turn 启动后由事件元数据绑定。
	if err := e.store.TurnSave(ctx, &db.SessionTurn{
		ReqID:  state.ReqID,
		TurnID: state.ReqID,
	}); err != nil {
		slog.Warn("bind turn id failed", "reqID", state.ReqID, "error", err)
	}

	// /new 命令强制新开 thread，且不注入历史（与旧 CommandParse 的 "/new " 前缀保持一致）
	if after, ok := strings.CutPrefix(input.Content, "/new "); ok {
		input.Content = after
		meta := ensureMeta(input)
		meta.SetThreadID("")
		meta.SetNoHistory(true)
		return nil
	}
	// 显式指定了 thread 时不再覆盖
	if input.ThreadID() != "" {
		return nil
	}
	thread := e.store.LastThread(ctx, state.SessionID, agent.AgentID())
	if thread == nil || thread.IsDel {
		return nil
	}
	if e.now().Sub(thread.LastUpdate) > e.threadTTL {
		return nil
	}
	ensureMeta(input).SetThreadID(thread.ThreadID)
	return nil
}

// SupplementEvent 落库事件与 token 用量。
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
	// Type/Method/RawData 取自 codex 原始事件，RunTurnID 为实际 app-server turn ID；
	// 非 codex 来源的事件（如 manager 的 finished/error）回退为 messages.Event JSON。
	eventType := string(event.Type)
	method := ""
	rawData := string(raw)
	runTurnID := ""
	if meta := event.Metadata; meta != nil {
		if v := meta.GetString("codex_event_type"); v != "" {
			eventType = v
		}
		method = meta.GetString("codex_event_method")
		if v := meta.GetString("codex_raw_data"); v != "" {
			rawData = v
		}
		if v := meta.GetString("codex_turn_id"); v != "" {
			runTurnID = v
		}
	}
	// 事件落库不随调用方 ctx 取消：服务 Stop 等待活跃 turn 收尾期间，最后一批事件仍需保留。
	dbCtx := context.WithoutCancel(ctx)
	if runTurnID != "" {
		e.bindRunTurn(dbCtx, state.ReqID, runTurnID)
	} else {
		runTurnID = state.ReqID
	}

	eventID := stableEventID(state.ReqID, event)
	if (method == "item/started" || method == "item/completed") && event.EventID != "" {
		eventID = stableLifecycleEventID(runTurnID, event.EventID, method)
	}
	if err := e.store.TurnEventUpsert(dbCtx, &db.TurnEvent{
		ID:         eventID,
		ThreadID:   threadID,
		TurnID:     state.ReqID,
		RunTurnID:  runTurnID,
		Type:       eventType,
		Method:     method,
		RawData:    rawData,
		CreateTime: e.now(),
	}); err != nil {
		slog.Warn("save turn event failed", "reqID", state.ReqID, "type", event.Type, "error", err)
	}

	if event.Type == messages.EventTokenUsage && event.Usage != nil {
		if err := e.store.TurnTokenUsage(dbCtx, state.ReqID,
			dbTokenUsage(event.Usage.Last), event.Usage.ModelContextWindow); err != nil {
			slog.Warn("save turn token usage failed", "reqID", state.ReqID, "error", err)
		}
		if threadID != "" {
			if err := e.store.ThreadTokenUsage(dbCtx, threadID, dbTokenUsage(event.Usage.Total)); err != nil {
				slog.Warn("save thread token usage failed", "threadID", threadID, "error", err)
			}
		}
	}
}

// AfterPrompt 保存本轮 thread 与 turn 结果。
func (e *SessionExtension) AfterPrompt(ctx context.Context, state *common.AgentMessage, agent common.IAgent, err error) {
	if e == nil || e.store == nil || state == nil || state.Input == nil || agent == nil {
		return
	}
	now := e.now()
	threadID := state.Input.ThreadID()
	if threadID != "" {
		if saveErr := e.store.ThreadSave(ctx, &db.SessionThread{
			ThreadID:   threadID,
			SessionID:  state.SessionID,
			Agent:      agent.AgentID(),
			CreateTime: now,
			LastUpdate: now,
		}); saveErr != nil {
			slog.Warn("save thread failed", "threadID", threadID, "error", saveErr)
		}
	}

	answer := state.LastMessage()
	status := db.RecoveryStatusCompleted
	lastErr := ""
	if err != nil {
		answer = "错误：" + err.Error()
		status = db.RecoveryStatusFailed
		lastErr = err.Error()
	} else if state.Interrupted {
		// turn 被中断（用户取消、Stop 中断）：不是失败，但也不是正常完成
		status = db.RecoveryStatusInterrupted
	}
	completedAt := now
	turn := &db.SessionTurn{
		ReqID:       state.ReqID,
		TurnID:      state.ReqID,
		RunTurnID:   e.takeRunTurn(state.ReqID),
		ThreadID:    threadID,
		SessionID:   state.SessionID,
		Agent:       agent.AgentID(),
		Answer:      answer,
		IsCompleted: true,
		CompletedAt: &completedAt,
	}
	if saveErr := e.store.TurnSave(ctx, turn); saveErr != nil {
		slog.Warn("save turn failed", "reqID", state.ReqID, "error", saveErr)
	}
	// RunTurnID 已随事件绑定，这里不再覆盖。
	if updateErr := e.store.TurnRecoveryUpdate(ctx, state.ReqID, "", status, lastErr, -1); updateErr != nil {
		slog.Warn("update turn recovery failed", "reqID", state.ReqID, "error", updateErr)
	}
}

// OnCancel 把取消的轮次标记为 interrupted。
func (e *SessionExtension) OnCancel(ctx context.Context, state *common.AgentMessage, agent common.IAgent) {
	if e == nil || e.store == nil || state == nil {
		return
	}
	e.takeRunTurn(state.ReqID)
	completedAt := e.now()
	if err := e.store.TurnSave(ctx, &db.SessionTurn{
		ReqID:          state.ReqID,
		SessionID:      state.SessionID,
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

// bindRunTurn 记录本轮实际 app-server turn ID，并同步到 session_turns.run_turn_id。
func (e *SessionExtension) bindRunTurn(ctx context.Context, reqID, runTurnID string) {
	if reqID == "" || runTurnID == "" {
		return
	}
	e.runMu.Lock()
	if e.runTurns == nil {
		e.runTurns = make(map[string]string)
	}
	if e.runTurns[reqID] == runTurnID {
		e.runMu.Unlock()
		return
	}
	e.runTurns[reqID] = runTurnID
	e.runMu.Unlock()
	if err := e.store.TurnSave(ctx, &db.SessionTurn{ReqID: reqID, RunTurnID: runTurnID}); err != nil {
		slog.Warn("bind run turn id failed", "reqID", reqID, "runTurnID", runTurnID, "error", err)
	}
}

func (e *SessionExtension) takeRunTurn(reqID string) string {
	e.runMu.Lock()
	defer e.runMu.Unlock()
	runTurnID := e.runTurns[reqID]
	delete(e.runTurns, reqID)
	return runTurnID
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
