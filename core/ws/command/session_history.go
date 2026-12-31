// 本文件实现 session.history 命令：按 session -> thread -> turn 拉取历史，
// 并在 includeFrames 时附带逐帧执行过程。

package command

import (
	"context"
	"strings"
	"time"

	"github.com/kinwyb/buibuiCodex/core/ws/conn"
	"github.com/kinwyb/buibuiCodex/core/ws/protocol"
	"github.com/kinwyb/buibuiCodex/core/ws/replay"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

// eventsBatchSize 拉取执行过程时单次查询覆盖的轮次数量。
// 分批控制单次 IN 的规模；每批再按 seq 续拉，避免总条数超过单条查询上限时丢帧。
const eventsBatchSize = 50

// sessionHistory 拉取会话历史，按 session -> thread -> turn 的层级返回。
// 用法：
//   - 打开会话：传 sessionID / chatID，返回该会话全部线程与轮次；
//   - 指定线程：传 threadID，按线程反查所属会话（排查其他用户时可只传日志里的 threadID）；
//   - 向上翻页：额外传 beforeSeq（取上一页第一条的 seq）；
//   - 断线补发：额外传 since（本地最后一条轮次的 createdAt）。
func (r *Registry) sessionHistory(ctx context.Context, c *conn.Client, env *protocol.Envelope) {
	var data protocol.SessionHistoryData
	if err := env.DecodeData(&data); err != nil {
		c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeBadRequest, Message: "参数解析失败", Detail: err.Error()})
		return
	}

	userID := c.UserID()
	threadID := strings.TrimSpace(data.ThreadID)
	sessionID := strings.TrimSpace(data.SessionID)
	chatID := strings.TrimSpace(data.ChatID)

	if r.deps.Turns == nil {
		c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeInternal, Message: "服务未启用历史消息"})
		return
	}

	if threadID != "" {
		// 指定线程时以线程记录为准：排查其他用户的请求时前端只有 threadID，
		// 这里反查所属会话，不再要求该会话属于当前用户。
		if thread := r.deps.Turns.ThreadQueryByID(ctx, threadID); thread != nil {
			if sessionID != "" && sessionID != thread.SessionID {
				c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeBadRequest, Message: "threadID 不属于该会话"})
				return
			}
			sessionID = thread.SessionID
		}
		if sessionID == "" && chatID != "" {
			sessionID = r.SessionKey(userID, chatID)
		}
	} else {
		if chatID == "" {
			chatID = c.ChatID()
		}
		if sessionID == "" && chatID != "" {
			sessionID = r.SessionKey(userID, chatID)
		}
		if sessionID == "" {
			c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeBadRequest, Message: "缺少 sessionID 或 chatID"})
			return
		}
		if !r.ownsSession(userID, sessionID) {
			c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeForbidden, Message: "无权访问该会话"})
			return
		}
	}

	// 自己的会话照常订阅，保证断线重连后能继续收到实时事件；
	// 排查别人的线程时不订阅，避免把对方会话的实时事件和审批推到当前页面。
	if r.deps.Hub != nil && sessionID != "" && r.ownsSession(userID, sessionID) {
		r.deps.Hub.Subscribe(c, sessionID)
	}

	result, err := r.loadHistory(ctx, sessionID, data)
	if err != nil {
		c.ReplyError(env, &protocol.ErrorBody{Code: protocol.CodeInternal, Message: "查询历史消息失败", Detail: err.Error()})
		return
	}

	c.SendEnvelope(protocol.NewEnvelope(protocol.KindSystem, protocol.TypeSessionHistory).
		WithReplyTo(env.ID).
		WithSession(sessionID, "").
		WithData(result))
}

// loadHistory 按 thread 分组查询轮次
func (r *Registry) loadHistory(ctx context.Context, sessionID string, data protocol.SessionHistoryData) (*protocol.SessionHistoryResult, error) {
	query := db.TurnQuery{
		SessionID: sessionID,
		ThreadID:  strings.TrimSpace(data.ThreadID),
		BeforeSeq: data.BeforeSeq,
		Limit:     data.Limit,
	}
	if data.Since > 0 {
		query.Since = time.UnixMilli(data.Since)
	}
	limit := query.NormalizeLimit()
	result := &protocol.SessionHistoryResult{SessionID: sessionID}

	switch {
	case query.ThreadID != "":
		// 指定线程：只返回该线程
		turns, err := r.deps.Turns.TurnList(ctx, query)
		if err != nil {
			return nil, err
		}
		historyTurns := toHistoryTurns(turns)
		// 线程级累计用量只在 thread 记录里，单独补一次查询
		meta := r.deps.Turns.ThreadQueryByID(ctx, query.ThreadID)
		// 已软删除的线程既没有 meta，轮次也会被存储层过滤掉；不返回空线程项。
		if meta != nil || len(historyTurns) > 0 {
			item := protocol.HistoryThread{
				ThreadID: query.ThreadID,
				Turns:    historyTurns,
				HasMore:  len(turns) >= limit,
			}
			if meta != nil {
				item.Agent = meta.Agent
				item.CreatedAt = millis(meta.CreateTime)
				item.LastUpdate = millis(meta.LastUpdate)
				item.Usage = threadUsageOf(*meta)
			}
			result.Threads = append(result.Threads, item)
		}
	default:
		// 未指定线程：session -> thread -> turn
		threads, err := r.deps.Turns.ThreadList(ctx, sessionID)
		if err != nil {
			return nil, err
		}
		for _, thread := range threads {
			q := query
			q.ThreadID = thread.ThreadID
			turns, err := r.deps.Turns.TurnList(ctx, q)
			if err != nil {
				return nil, err
			}
			historyTurns := toHistoryTurns(turns)
			if len(historyTurns) == 0 {
				continue
			}
			result.Threads = append(result.Threads, protocol.HistoryThread{
				ThreadID:   thread.ThreadID,
				Agent:      thread.Agent,
				CreatedAt:  millis(thread.CreateTime),
				LastUpdate: millis(thread.LastUpdate),
				Turns:      historyTurns,
				HasMore:    len(turns) >= limit,
				Usage:      threadUsageOf(thread),
			})
		}

		// 兼容没有 thread 记录的历史数据
		if len(result.Threads) == 0 {
			q := query
			q.ThreadID = ""
			turns, err := r.deps.Turns.TurnList(ctx, q)
			if err != nil {
				return nil, err
			}
			historyTurns := toHistoryTurns(turns)
			if len(historyTurns) > 0 {
				result.Threads = append(result.Threads, protocol.HistoryThread{
					Turns:   historyTurns,
					HasMore: len(turns) >= limit,
				})
			}
		}
	}

	if data.IncludeFrames {
		if err := r.attachFrames(ctx, result); err != nil {
			return nil, err
		}
	}

	return result, nil
}

// attachFrames 为历史结果补上逐帧执行过程。
//
// 帧按「线程顺序 + 轮次顺序」铺平，与实时流的时序一致；
// 每轮的帧都复用同一个 ReqID，前端可以直接把它们与实时帧混在一条流水里处理。
//
// 帧数不设上限：按帧数截断会停在 started 与 completed 之间，前端会把工具调用
// 一直画成 loading，误以为过程卡住；只按体积截断单个文本，并在轮次上标记 truncated。
func (r *Registry) attachFrames(ctx context.Context, result *protocol.SessionHistoryResult) error {
	var ids []string
	for _, thread := range result.Threads {
		for _, turn := range thread.Turns {
			if turn.TurnID != "" {
				ids = append(ids, turn.TurnID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}

	grouped := make(map[string][]db.TurnEvent, len(ids))
	// 分批查，并按 seq 续拉：单条查询有硬上限，不能让它把后面的轮次或帧悄悄截掉
	for start := 0; start < len(ids); start += eventsBatchSize {
		end := min(start+eventsBatchSize, len(ids))
		batch := ids[start:end]
		var afterSeq uint
		for {
			events, err := r.deps.Turns.TurnEventList(ctx, db.TurnEventQuery{
				TurnIDs:  batch,
				Methods:  replay.KeyMethods(),
				AfterSeq: afterSeq,
				Limit:    db.MaxTurnEventLimit,
			})
			if err != nil {
				return err
			}
			for _, event := range events {
				grouped[event.TurnID] = append(grouped[event.TurnID], event)
			}
			if len(events) < db.MaxTurnEventLimit {
				break
			}
			afterSeq = events[len(events)-1].Seq
		}
	}

	frames := make([]*protocol.Envelope, 0, len(ids))
	truncated := false
	for ti := range result.Threads {
		for tu := range result.Threads[ti].Turns {
			turn := &result.Threads[ti].Turns[tu]
			built, cut := replay.Build(grouped[turn.TurnID], replay.Options{
				SessionID: result.SessionID,
				ReqID:     turn.ReqID,
				Agent:     turn.Agent,
				MaxFrames: -1,
				BodyLimit: replay.DefaultBodyLimit,
			})
			if cut {
				turn.Truncated = true
				truncated = true
			}
			frames = append(frames, built...)
		}
	}
	result.Frames = frames
	result.FramesTruncated = truncated
	return nil
}

// toHistoryTurns 转换数据库轮次为协议结构
func toHistoryTurns(list []db.SessionTurn) []protocol.HistoryTurn {
	out := make([]protocol.HistoryTurn, 0, len(list))
	for _, t := range list {
		// 旧数据可能把 /steer 控制请求落成独立轮次；它不是问答，历史里跳过。
		if strings.HasPrefix(strings.TrimSpace(t.Question), "/steer") {
			continue
		}
		item := protocol.HistoryTurn{
			Seq:       t.Seq,
			ReqID:     t.ReqID,
			ThreadID:  t.ThreadID,
			TurnID:    t.TurnID,
			Agent:     t.Agent,
			Question:  t.Question,
			Answer:    t.Answer,
			Status:    historyTurnStatus(t),
			CreatedAt: millis(t.CreatedAt),
		}
		if t.SourceChannel != "" {
			item.Source = &protocol.TaskSourceData{
				Channel:   t.SourceChannel,
				AccountID: t.SourceAccountID,
			}
		}
		if t.CompletedAt != nil {
			item.CompletedAt = millis(*t.CompletedAt)
		}
		item.Usage = turnUsageOf(t)
		out = append(out, item)
	}
	return out
}

// historyTurnStatus 把执行层状态收敛成前端可直接消费的轮次状态。
// running / recovering 对界面都是「仍在生成」，不再区分。
func historyTurnStatus(t db.SessionTurn) protocol.TurnStatus {
	switch t.RecoveryStatus {
	case db.RecoveryStatusInterrupted:
		return protocol.TurnStatusInterrupted
	case db.RecoveryStatusFailed:
		return protocol.TurnStatusFailed
	}
	if t.IsCompleted {
		return protocol.TurnStatusCompleted
	}
	return protocol.TurnStatusRunning
}
