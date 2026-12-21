package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm/clause"
)

// TurnEvent 会话事件记录。
type TurnEvent struct {
	ID       string `json:"id" gorm:"uniqueIndex;type:varchar(128)"`
	Seq      uint   `json:"seq" gorm:"primaryKey;autoIncrement"`
	ThreadID string `json:"thread_id" gorm:"index;type:varchar(128)"`
	// TurnID 是逻辑对话 ID，同一轮恢复多次时所有事件都归在同一个 TurnID 下，
	// 这样前端回放仍然只需按 TurnID 查询即可得到完整执行过程。
	TurnID string `json:"turn_id" gorm:"index;type:varchar(128)"`
	// RunTurnID 是实际产生该事件的 app-server turn ID。reconciler 通过它
	// 读取对应 run 的终态，避免把旧 run 的状态套到恢复中的新 run 上。
	RunTurnID  string    `json:"run_turn_id" gorm:"index;type:varchar(128)"`
	Type       string    `json:"type" gorm:"index;type:varchar(64)"`
	Method     string    `json:"method" gorm:"index;type:varchar(64)"`
	RawData    string    `json:"raw_data" gorm:"type:JSON"`
	CreateTime time.Time `json:"create_time" gorm:"index;not null"`
}

// 事件查询的分页参数。
const (
	// DefaultTurnEventLimit 未指定 limit 时返回的事件条数。
	DefaultTurnEventLimit = 500
	// MaxTurnEventLimit 单次查询的最大事件条数。
	// turn_events 里逐 token 的 delta 也只是一行，一次拉全量容易把响应撑爆，
	// 因此上限比轮次查询高但仍有硬顶，超出后由调用方用 AfterSeq 续拉。
	MaxTurnEventLimit = 20000
)

// TurnEventQuery 会话事件查询条件。
// 事件表只按 thread/turn 归属，没有 session 维度，调用方需先拿到轮次再反查事件。
type TurnEventQuery struct {
	// TurnIDs 轮次标识列表，按 turn_id 批量取事件（一次 IN 查询，避免逐轮 N+1）。
	TurnIDs []string
	// RunTurnIDs 按实际运行 ID 过滤，供 reconciler 精确处理某一次 run。
	RunTurnIDs []string
	// ThreadID 线程标识，与 TurnIDs 二选一。
	ThreadID string
	// Methods 只取这些 method 的事件。
	// 生成过程中逐 token 的 delta 也会落库（item 完成即被清理），
	// 回放时传关键帧白名单可把行数压到千分之一。
	Methods []string
	// AfterSeq 只取 seq 大于该值的事件，用于向后翻页。
	AfterSeq uint
	// Limit 返回条数：0 使用默认值，负数表示取全量（受 MaxTurnEventLimit 限制）。
	Limit int
}

// NormalizeLimit 归一化 limit，返回实际生效的条数。
func (q TurnEventQuery) NormalizeLimit() int {
	switch {
	case q.Limit < 0:
		return MaxTurnEventLimit
	case q.Limit == 0:
		return DefaultTurnEventLimit
	case q.Limit > MaxTurnEventLimit:
		return MaxTurnEventLimit
	default:
		return q.Limit
	}
}

// TurnEventOpenTurn 表示仍有 item/started 缺少对应 item/completed 的轮次。
type TurnEventOpenTurn struct {
	ThreadID  string
	TurnID    string // 逻辑对话 ID
	RunTurnID string // 实际运行 ID
}

func (s *sessionStorage) TurnEventSave(ctx context.Context, event *TurnEvent) error {
	if event.CreateTime.IsZero() {
		event.CreateTime = time.Now()
	}
	return s.db.WithContext(ctx).Save(event).Error
}

func (s *sessionStorage) TurnEventUpsert(ctx context.Context, event *TurnEvent) error {
	if event.CreateTime.IsZero() {
		event.CreateTime = time.Now()
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"thread_id", "turn_id", "run_turn_id", "type", "method", "raw_data", "create_time",
		}),
	}).Create(event).Error
}

// TurnEventList 按轮次/线程查询会话事件，按 seq 升序返回。
// 升序是回放的硬要求：seq 是自增主键，同一轮内严格等于事件发生顺序。
func (s *sessionStorage) TurnEventList(ctx context.Context, query TurnEventQuery) ([]TurnEvent, error) {
	if len(query.TurnIDs) == 0 && len(query.RunTurnIDs) == 0 && query.ThreadID == "" {
		return nil, errors.New("turn_ids, run_turn_ids or thread_id is required")
	}

	tx := s.db.WithContext(ctx).Model(&TurnEvent{})
	if len(query.TurnIDs) > 0 {
		tx = tx.Where("turn_id IN ?", query.TurnIDs)
	}
	if len(query.RunTurnIDs) > 0 {
		// 升级前的数据没有 run_turn_id；当时逻辑 ID 和实际 ID 相同，
		// 因此回退到 turn_id 匹配，避免历史 open turn 从此无法补全。
		tx = tx.Where("(run_turn_id IN ? OR ((run_turn_id IS NULL OR run_turn_id = '') AND turn_id IN ?))",
			query.RunTurnIDs, query.RunTurnIDs)
	}
	if query.ThreadID != "" {
		tx = tx.Where("thread_id = ?", query.ThreadID)
	}
	if len(query.Methods) > 0 {
		tx = tx.Where("method IN ?", query.Methods)
	}
	if query.AfterSeq > 0 {
		tx = tx.Where("seq > ?", query.AfterSeq)
	}
	threads := s.tableName("SessionThread")
	tx = tx.Where(
		fmt.Sprintf("NOT EXISTS (SELECT 1 FROM %s st WHERE st.thread_id = turn_events.thread_id AND st.isdel = ?)", threads),
		true,
	)

	return listBySeqOrder[TurnEvent](ctx, s.db, tx, "seq asc", query.NormalizeLimit())
}

func (s *sessionStorage) TurnEventDeleteByMethods(ctx context.Context, turnID string, methods []string) error {
	// 缺任一条都退化为无条件删除，因此这里必须显式挡住。
	if turnID == "" || len(methods) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).
		Where("turn_id = ? AND method IN ?", turnID, methods).
		Delete(&TurnEvent{}).Error
}

func (s *sessionStorage) TurnEventDeleteByRun(ctx context.Context, runTurnID string, methods []string) error {
	if runTurnID == "" || len(methods) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).
		Where("run_turn_id = ? AND method IN ?", runTurnID, methods).
		Delete(&TurnEvent{}).Error
}

// TurnEventOpenTurns 扫描最近的事件窗口，按 thread/turn 聚合 item 生命周期。
// item id 在 raw_data 里，跨 MySQL/SQLite 做 JSON 判断不划算，因此拉少量候选行后在 Go 里聚合。
func (s *sessionStorage) TurnEventOpenTurns(ctx context.Context, since time.Time, limit int) ([]TurnEventOpenTurn, error) {
	if limit <= 0 {
		limit = 200
	} else if limit > MaxTurnLimit {
		limit = MaxTurnLimit
	}

	tx := s.db.WithContext(ctx).Model(&TurnEvent{}).
		Where("method IN ?", []string{"item/started", "item/completed"})
	if !since.IsZero() {
		tx = tx.Where("create_time >= ?", since)
	}
	threads := s.tableName("SessionThread")
	tx = tx.Where(
		fmt.Sprintf("NOT EXISTS (SELECT 1 FROM %s st WHERE st.thread_id = turn_events.thread_id AND st.isdel = ?)", threads),
		true,
	)

	events, err := listBySeqOrder[TurnEvent](ctx, s.db, tx, "seq asc", MaxTurnEventLimit)
	if err != nil {
		return nil, err
	}

	type lifecycle struct {
		threadID  string
		turnID    string
		runTurnID string
		started   map[string]struct{}
		completed map[string]struct{}
	}
	items := make(map[string]*lifecycle)
	order := make([]string, 0)
	for _, event := range events {
		itemID := turnEventItemID(event.RawData)
		if itemID == "" {
			continue
		}
		runTurnID := event.RunTurnID
		if runTurnID == "" {
			// 兼容升级前的数据：旧事件没有 run_turn_id，当时逻辑 ID 和实际 ID 相同。
			runTurnID = event.TurnID
		}
		key := event.ThreadID + "\x00" + event.TurnID + "\x00" + runTurnID
		entry := items[key]
		if entry == nil {
			entry = &lifecycle{
				threadID:  event.ThreadID,
				turnID:    event.TurnID,
				runTurnID: runTurnID,
				started:   make(map[string]struct{}),
				completed: make(map[string]struct{}),
			}
			items[key] = entry
			order = append(order, key)
		}
		if event.Method == "item/started" {
			entry.started[itemID] = struct{}{}
		} else {
			entry.completed[itemID] = struct{}{}
		}
	}

	result := make([]TurnEventOpenTurn, 0)
	for _, key := range order {
		entry := items[key]
		open := false
		for itemID := range entry.started {
			if _, ok := entry.completed[itemID]; !ok {
				open = true
				break
			}
		}
		if !open {
			continue
		}
		result = append(result, TurnEventOpenTurn{
			ThreadID:  entry.threadID,
			TurnID:    entry.turnID,
			RunTurnID: entry.runTurnID,
		})
		if len(result) >= limit {
			break
		}
	}
	return result, nil
}

func turnEventItemID(raw string) string {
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
