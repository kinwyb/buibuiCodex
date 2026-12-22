package ext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/agents"
	"github.com/kinwyb/buibuiCodex/internal/agents/codex/rpcitem"
	"github.com/kinwyb/buibuiCodex/internal/common"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

const (
	defaultReconcileInterval = time.Second
	defaultReconcileDebounce = 3 * time.Second
	defaultReconcileScanAge  = 7 * 24 * time.Hour
	defaultReconcileReadWait = 20 * time.Second
	defaultReconcileMaxAge   = time.Hour
	defaultReconcileScanSize = 500
)

var reconcileBackoff = []time.Duration{
	0,
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
	time.Minute,
	2 * time.Minute,
	5 * time.Minute,
	10 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
}

// AgentProvider 提供当前注册的 agent 实例（事件对账扩展查找可回读 app-server 的 agent）。
type AgentProvider interface {
	Agents() []common.IAgent
}

// TurnSnapshotReader 由支持回读 app-server turn 快照的 agent 实现（如 codex.Agent）。
type TurnSnapshotReader interface {
	ReadTurnSnapshot(ctx context.Context, threadID, turnID string) (*common.TurnSnapshot, error)
}

type reconcileTurnState struct {
	logicalTurnID string
	runTurnID     string
	attempts      int
	next          time.Time
	deadline      time.Time
}

type reconcileThreadJob struct {
	threadID   string
	turns      map[string]*reconcileTurnState
	next       time.Time
	processing bool
}

type reconcileOutcome struct {
	done  bool
	open  int
	fixed int
	err   error
}

// EventReconcileExtension 启动时跨重启事件对账扩展。
//
// 服务重启后数据库里可能残留「item 已 started 但没有 completed」的事件，
// 本扩展在启动时扫描最近时间窗口内的这类轮次，回读 app-server 上对应 turn 的 item，
// 按旧 db.TurnEvent 语义（Method=item/completed + codex 原始载荷）补写缺失的 completed 事件。
//
// 同一 thread 下的多个轮次合并为一次调度；失败按退避重试，超过最大时长后放弃。
type EventReconcileExtension struct {
	agents.BaseExtension
	store db.ISession
	host  AgentProvider

	now      func() time.Time
	interval time.Duration
	debounce time.Duration
	scanAge  time.Duration
	readWait time.Duration
	maxAge   time.Duration
	scanSize int

	mu      sync.Mutex
	jobs    map[string]*reconcileThreadJob
	running bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// ReconcileOption 是 EventReconcileExtension 的构造选项。
type ReconcileOption func(*EventReconcileExtension)

// WithReconcileScanAge 设置启动扫描的时间窗口，<=0 时使用默认值 7 天。
func WithReconcileScanAge(d time.Duration) ReconcileOption {
	return func(e *EventReconcileExtension) {
		if d > 0 {
			e.scanAge = d
		}
	}
}

// WithReconcileMaxAge 设置单个轮次的最长重试时间，<=0 时使用默认值 1 小时。
func WithReconcileMaxAge(d time.Duration) ReconcileOption {
	return func(e *EventReconcileExtension) {
		if d > 0 {
			e.maxAge = d
		}
	}
}

// WithReconcileClock 注入时钟（测试用）。
func WithReconcileClock(now func() time.Time) ReconcileOption {
	return func(e *EventReconcileExtension) {
		if now != nil {
			e.now = now
		}
	}
}

// NewEventReconcileExtension 创建事件对账扩展。
// host 通常传入 *agents.Manager，store 为会话存储。
func NewEventReconcileExtension(store db.ISession, host AgentProvider, opts ...ReconcileOption) *EventReconcileExtension {
	e := &EventReconcileExtension{
		store:    store,
		host:     host,
		now:      time.Now,
		interval: defaultReconcileInterval,
		debounce: defaultReconcileDebounce,
		scanAge:  defaultReconcileScanAge,
		readWait: defaultReconcileReadWait,
		maxAge:   defaultReconcileMaxAge,
		scanSize: defaultReconcileScanSize,
		jobs:     make(map[string]*reconcileThreadJob),
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

var _ agents.Background = (*EventReconcileExtension)(nil)
var _ agents.RawEventRecorder = (*EventReconcileExtension)(nil)

// Start 启动对账调度与启动扫描（Background 窗口）。
func (e *EventReconcileExtension) Start(ctx context.Context) error {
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
	e.wg.Add(2)
	e.mu.Unlock()
	go e.loop()
	go e.scanOpenTurns()
	return nil
}

// BeginStop 停止调度与重试，不等待已发出的 app-server 读取（由 readWait 兜底）。
func (e *EventReconcileExtension) BeginStop() {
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

// Wait 等待对账 goroutine 退出（Background 窗口）。
func (e *EventReconcileExtension) Wait() {
	if e == nil {
		return
	}
	e.wg.Wait()
}

// RecordRawEvent 在所有原始 turn/completed 到达时加入对账队列，与旧版 clientEvent 一致。
func (e *EventReconcileExtension) RecordRawEvent(ev *common.RawEvent) {
	if e == nil || ev == nil || ev.Method != string(rpcitem.TurnCompleted) {
		return
	}
	e.Enqueue(ev.ThreadID, ev.TurnID, ev.RunTurnID)
}

// AfterPrompt 在普通轮次结束时把本轮加入对账队列，补齐运行期丢失的 completed 事件。
// 与旧链路在 turn/completed 时入队 reconciler 的行为保持一致。
func (e *EventReconcileExtension) AfterPrompt(_ context.Context, state *common.AgentMessage, _ common.IAgent, _ error) {
	if e == nil || state == nil || state.Input == nil || state.Input.Metadata == nil {
		return
	}
	threadID := state.Input.ThreadID()
	runTurnID := state.Input.Metadata.GetString("codex_turn_id")
	if threadID == "" || runTurnID == "" {
		return
	}
	logicalTurnID := state.Input.Metadata.GetString("codex_root_turn_id")
	if logicalTurnID == "" {
		logicalTurnID = runTurnID
	}
	e.Enqueue(threadID, logicalTurnID, runTurnID)
}

// Enqueue 把轮次加入按 thread 合并的对账队列。
func (e *EventReconcileExtension) Enqueue(threadID, logicalTurnID, runTurnID string) {
	if e == nil || e.store == nil || e.host == nil || threadID == "" || runTurnID == "" {
		return
	}
	if logicalTurnID == "" {
		logicalTurnID = runTurnID
	}
	now := e.now()

	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.running {
		return
	}
	job := e.jobs[threadID]
	if job == nil {
		job = &reconcileThreadJob{
			threadID: threadID,
			turns:    make(map[string]*reconcileTurnState),
		}
		e.jobs[threadID] = job
	}
	firstCheck := now.Add(e.debounce)
	if state := job.turns[runTurnID]; state != nil {
		if state.next.After(firstCheck) {
			state.next = firstCheck
		}
	} else {
		job.turns[runTurnID] = &reconcileTurnState{
			logicalTurnID: logicalTurnID,
			runTurnID:     runTurnID,
			next:          firstCheck,
			deadline:      now.Add(e.maxAge),
		}
	}
	job.recalcNext()
}

func (e *EventReconcileExtension) loop() {
	defer e.wg.Done()
	ticker := time.NewTicker(e.interval)
	defer ticker.Stop()

	for {
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
			e.processDue()
		}
	}
}

func (e *EventReconcileExtension) scanOpenTurns() {
	defer e.wg.Done()
	since := e.now().Add(-e.scanAge)
	turns, err := e.store.TurnEventOpenTurns(e.ctx, since, e.scanSize)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Error("扫描未完成 turn 事件失败", "error", err)
		}
		return
	}
	for _, turn := range turns {
		e.Enqueue(turn.ThreadID, turn.TurnID, turn.RunTurnID)
	}
	if len(turns) > 0 {
		ids := make([]string, 0, len(turns))
		for _, turn := range turns {
			ids = append(ids, turn.ThreadID+"/"+turn.TurnID+"/"+turn.RunTurnID)
		}
		slog.Info("发现未完成 turn 事件，已按 thread 加入补全队列", "count", len(turns), "turns", ids)
	}
}

func (e *EventReconcileExtension) processDue() {
	now := e.now()
	type workItem struct {
		job          *reconcileThreadJob
		turnIDs      []string
		logicalByRun map[string]string
	}
	work := make([]workItem, 0)

	e.mu.Lock()
	for _, job := range e.jobs {
		if job.processing || job.next.After(now) {
			continue
		}
		turnIDs := make([]string, 0, len(job.turns))
		logicalByRun := make(map[string]string, len(job.turns))
		for turnID, state := range job.turns {
			if !state.next.After(now) {
				turnIDs = append(turnIDs, turnID)
				logicalByRun[turnID] = state.logicalTurnID
			}
		}
		if len(turnIDs) == 0 {
			job.recalcNext()
			continue
		}
		job.processing = true
		work = append(work, workItem{job: job, turnIDs: turnIDs, logicalByRun: logicalByRun})
	}
	e.mu.Unlock()

	for _, item := range work {
		if e.ctx == nil || e.ctx.Err() != nil {
			return
		}
		outcomes := e.processThreadJob(e.ctx, item.job.threadID, item.turnIDs, item.logicalByRun)
		e.finishThreadJob(item.job, item.turnIDs, outcomes)
	}
}

func (e *EventReconcileExtension) processThreadJob(ctx context.Context, threadID string, turnIDs []string, logicalByRun map[string]string) map[string]reconcileOutcome {
	outcomes := make(map[string]reconcileOutcome, len(turnIDs))
	if len(turnIDs) == 0 {
		return outcomes
	}
	slog.Info("开始补全 turn 事件", "threadID", threadID, "turns", turnIDs)

	events, err := e.store.TurnEventList(ctx, db.TurnEventQuery{
		RunTurnIDs: turnIDs,
		Methods:    []string{"item/started", "item/completed"},
		Limit:      -1,
	})
	if err != nil {
		for _, turnID := range turnIDs {
			outcomes[turnID] = reconcileOutcome{err: fmt.Errorf("读取 turn 事件失败: %w", err)}
		}
		return outcomes
	}

	wanted := make(map[string]bool, len(turnIDs))
	for _, turnID := range turnIDs {
		wanted[turnID] = true
	}
	byRun := make(map[string][]db.TurnEvent, len(turnIDs))
	for _, event := range events {
		runTurnID := event.RunTurnID
		if runTurnID == "" {
			runTurnID = event.TurnID
		}
		if !wanted[runTurnID] {
			continue
		}
		byRun[runTurnID] = append(byRun[runTurnID], event)
	}

	for _, runTurnID := range turnIDs {
		open := openLifecycleItems(byRun[runTurnID])
		if len(open) == 0 {
			outcomes[runTurnID] = reconcileOutcome{done: true}
			continue
		}
		logicalTurnID := logicalByRun[runTurnID]
		if logicalTurnID == "" {
			logicalTurnID = runTurnID
		}
		reader := e.readerFor(ctx, logicalTurnID)
		if reader == nil {
			outcomes[runTurnID] = reconcileOutcome{
				open: len(open),
				err:  errors.New("没有可回读 turn 的 agent"),
			}
			continue
		}
		fixed, err := e.reconcileRun(ctx, reader, threadID, logicalTurnID, runTurnID, open)
		if err != nil {
			outcomes[runTurnID] = reconcileOutcome{open: len(open), fixed: fixed, err: err}
			continue
		}
		outcomes[runTurnID] = reconcileOutcome{done: fixed == len(open), open: len(open), fixed: fixed}
	}
	return outcomes
}

// ReconcileTurn 立即对账指定逻辑轮次尚未收敛的 item（会话恢复在收尾/续跑前调用）。
// 失败只记录日志，不阻塞恢复流程。
func (e *EventReconcileExtension) ReconcileTurn(ctx context.Context, agent common.IAgent, threadID, logicalTurnID, runTurnID string) {
	if e == nil || e.store == nil || agent == nil || runTurnID == "" {
		return
	}
	reader, ok := agent.(TurnSnapshotReader)
	if !ok {
		return
	}
	if logicalTurnID == "" {
		logicalTurnID = runTurnID
	}
	events, err := e.store.TurnEventList(ctx, db.TurnEventQuery{
		RunTurnIDs: []string{runTurnID},
		Methods:    []string{"item/started", "item/completed"},
		Limit:      -1,
	})
	if err != nil {
		slog.Warn("读取待对账 turn 事件失败", "runTurnID", runTurnID, "error", err)
		return
	}
	open := openLifecycleItems(events)
	if len(open) == 0 {
		return
	}
	if _, err := e.reconcileRun(ctx, reader, threadID, logicalTurnID, runTurnID, open); err != nil {
		slog.Warn("对账 turn 事件失败", "runTurnID", runTurnID, "error", err)
	}
}

// reconcileRun 回读 app-server 并补齐一批未收敛 item 的 completed 事件。
// 返回已补齐数量；遇到 app-server 读取或写库错误立即返回，由调用方重试。
func (e *EventReconcileExtension) reconcileRun(ctx context.Context, reader TurnSnapshotReader, threadID, logicalTurnID, runTurnID string, open map[string]db.TurnEvent) (int, error) {
	readCtx, cancel := context.WithTimeout(ctx, e.readWait)
	snapshot, err := reader.ReadTurnSnapshot(readCtx, threadID, runTurnID)
	cancel()
	if err != nil {
		return 0, fmt.Errorf("读取 app-server turn 失败: %w", err)
	}

	ids := make([]string, 0, len(open))
	for id := range open {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	fixed := 0
	for _, itemID := range ids {
		started := open[itemID]
		rawItem, ok := findThreadItem(snapshot.Items, itemID)
		if !ok {
			if snapshot.Status == "inProgress" {
				slog.Info("turn 仍在运行，等待 app-server 持久化 item",
					"threadID", threadID,
					"logicalTurnID", logicalTurnID,
					"runTurnID", runTurnID,
					"itemID", itemID,
				)
				continue
			}
			fallback, fallbackOK, err := reasoningCompletionFromStarted(itemID, started.RawData, e.now())
			if err != nil {
				return fixed, fmt.Errorf("根据本地事件补全 reasoning item 失败: %w", err)
			}
			if !fallbackOK {
				slog.Warn("app-server 中未找到 item",
					"threadID", threadID,
					"logicalTurnID", logicalTurnID,
					"runTurnID", runTurnID,
					"itemID", itemID,
				)
				continue
			}
			rawItem = fallback
		}
		final, normalized, err := finalItemPayload(rawItem, snapshot.Status)
		if err != nil {
			slog.Warn("解析 app-server item 失败", "logicalTurnID", logicalTurnID, "runTurnID", runTurnID, "itemID", itemID, "error", err)
			continue
		}
		if !final {
			slog.Info("turn 事件补全等待 item 进入终态",
				"threadID", threadID,
				"logicalTurnID", logicalTurnID,
				"runTurnID", runTurnID,
				"itemID", itemID,
				"turnStatus", snapshot.Status,
			)
			continue
		}
		raw, err := completionEventRaw(threadID, runTurnID, normalized)
		if err != nil {
			return fixed, fmt.Errorf("构造 item/completed 事件失败: %w", err)
		}
		event := &db.TurnEvent{
			ID:         stableLifecycleEventID(runTurnID, itemID, "item/completed"),
			ThreadID:   threadID,
			TurnID:     logicalTurnID,
			RunTurnID:  runTurnID,
			Type:       "notification",
			Method:     "item/completed",
			RawData:    string(raw),
			CreateTime: e.now(),
		}
		if err := e.store.TurnEventUpsert(ctx, event); err != nil {
			return fixed, fmt.Errorf("写入补全事件失败: %w", err)
		}
		fixed++
	}
	if fixed > 0 {
		slog.Info("已补全 turn 事件", "threadID", threadID, "logicalTurnID", logicalTurnID, "runTurnID", runTurnID,
			"items", fixed, "remaining", len(open)-fixed)
	}
	return fixed, nil
}

func (e *EventReconcileExtension) finishThreadJob(job *reconcileThreadJob, turnIDs []string, outcomes map[string]reconcileOutcome) {
	now := e.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.jobs[job.threadID] != job {
		return
	}
	job.processing = false

	for _, turnID := range turnIDs {
		state := job.turns[turnID]
		if state == nil {
			continue
		}
		outcome := outcomes[turnID]
		if outcome.done {
			slog.Info("turn 事件补全任务结束",
				"threadID", job.threadID,
				"logicalTurnID", state.logicalTurnID,
				"runTurnID", turnID,
				"items", outcome.fixed,
				"attempts", state.attempts+1,
			)
			delete(job.turns, turnID)
			continue
		}
		switch {
		case outcome.err != nil:
			slog.Warn("turn 事件补全失败", "threadID", job.threadID, "turnID", turnID, "error", outcome.err.Error())
		default:
			slog.Warn("turn 事件补全未完成，稍后重试",
				"threadID", job.threadID,
				"logicalTurnID", state.logicalTurnID,
				"runTurnID", turnID,
				"open", outcome.open,
				"items", outcome.fixed,
				"attempts", state.attempts+1,
			)
		}
		if now.After(state.deadline) {
			slog.Error("turn 事件补全超时，停止重试",
				"threadID", job.threadID, "turnID", turnID, "attempts", state.attempts+1)
			delete(job.turns, turnID)
			continue
		}
		state.attempts++
		state.next = now.Add(reconcileBackoffAt(state.attempts))
	}

	job.recalcNext()
	if len(job.turns) == 0 {
		delete(e.jobs, job.threadID)
	}
}

func (e *EventReconcileExtension) readerFor(ctx context.Context, logicalTurnID string) TurnSnapshotReader {
	agentID := ""
	if row := e.store.TurnQueryByID(ctx, logicalTurnID); row != nil {
		agentID = row.Agent
	}
	var fallback TurnSnapshotReader
	for _, ag := range e.host.Agents() {
		reader, ok := ag.(TurnSnapshotReader)
		if !ok {
			continue
		}
		if agentID != "" && ag.AgentID() == agentID {
			return reader
		}
		if fallback == nil {
			fallback = reader
		}
	}
	if agentID == "" {
		return fallback
	}
	return nil
}

// openLifecycleItems 聚合某次 run 的 item 生命周期，返回 started 但缺少 completed 的 item。
func openLifecycleItems(events []db.TurnEvent) map[string]db.TurnEvent {
	started := make(map[string]db.TurnEvent)
	completed := make(map[string]struct{})
	for _, event := range events {
		itemID := eventItemID(event.RawData)
		if itemID == "" {
			continue
		}
		switch event.Method {
		case "item/started":
			started[itemID] = event
		case "item/completed":
			completed[itemID] = struct{}{}
		}
	}
	for itemID := range completed {
		delete(started, itemID)
	}
	return started
}

func eventItemID(raw string) string {
	var payload struct {
		Item struct {
			ID string `json:"id"`
		} `json:"item"`
	}
	if json.Unmarshal([]byte(raw), &payload) != nil {
		return ""
	}
	return payload.Item.ID
}

func findThreadItem(items []json.RawMessage, itemID string) (json.RawMessage, bool) {
	for _, raw := range items {
		var payload struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &payload) != nil {
			continue
		}
		if payload.ID == itemID {
			return raw, true
		}
	}
	return nil, false
}

func finalItemPayload(raw json.RawMessage, turnStatus string) (bool, json.RawMessage, error) {
	var payload struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return false, nil, err
	}
	// agentMessage / reasoning 等 item 没有 status，出现在已存储历史里即视为终态。
	if payload.Status != "inProgress" {
		return true, raw, nil
	}
	if turnStatus != "failed" && turnStatus != "interrupted" {
		return false, raw, nil
	}

	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		return false, nil, err
	}
	object["status"] = "failed"
	normalized, err := json.Marshal(object)
	if err != nil {
		return false, nil, err
	}
	return true, normalized, nil
}

// reasoningCompletionFromStarted 处理 app-server 未持久化的 reasoning item：
// 新链路不落库逐 token delta，直接用 started 的摘要/内容补一个终态收尾。
func reasoningCompletionFromStarted(itemID, startedRaw string, now time.Time) (json.RawMessage, bool, error) {
	var started struct {
		Item struct {
			ID          string   `json:"id"`
			Type        string   `json:"type"`
			StartedAtMs int64    `json:"startedAtMs"`
			Summary     []string `json:"summary"`
			Content     []any    `json:"content"`
		} `json:"item"`
	}
	if err := json.Unmarshal([]byte(startedRaw), &started); err != nil {
		return nil, false, err
	}
	if started.Item.Type != "reasoning" || started.Item.ID != itemID {
		return nil, false, nil
	}
	summary := started.Item.Summary
	if summary == nil {
		summary = []string{}
	}
	content := started.Item.Content
	if content == nil {
		content = []any{}
	}
	normalized, err := json.Marshal(map[string]any{
		"id":            itemID,
		"type":          "reasoning",
		"summary":       summary,
		"content":       content,
		"startedAtMs":   started.Item.StartedAtMs,
		"completedAtMs": now.UnixMilli(),
	})
	if err != nil {
		return nil, false, err
	}
	return normalized, true, nil
}

func completionEventRaw(threadID, turnID string, item json.RawMessage) (json.RawMessage, error) {
	return json.Marshal(map[string]any{
		"item":     item,
		"threadId": threadID,
		"turnId":   turnID,
	})
}

func (j *reconcileThreadJob) recalcNext() {
	var next time.Time
	for _, state := range j.turns {
		if next.IsZero() || state.next.Before(next) {
			next = state.next
		}
	}
	j.next = next
}

func reconcileBackoffAt(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	if attempt >= len(reconcileBackoff) {
		return reconcileBackoff[len(reconcileBackoff)-1]
	}
	return reconcileBackoff[attempt]
}
