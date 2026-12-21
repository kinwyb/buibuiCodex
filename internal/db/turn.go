package db

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// SessionTurn 一次用户对话（逻辑轮次）。
type SessionTurn struct {
	ReqID string `json:"req_id" gorm:"uniqueIndex;type:varchar(128)"`
	Seq   uint   `json:"seq" gorm:"primaryKey;autoIncrement"`
	// TurnID 是一次用户对话的逻辑 ID。中断恢复只会新增 RunTurnID，
	// 不会改变 TurnID，因此前端历史、回放和消息归属都保持稳定。
	TurnID string `json:"turn_id" gorm:"index;type:varchar(128)"`
	// RunTurnID 是当前实际运行的 app-server turn ID。一次对话首次运行时
	// 与 TurnID 相同；如果进程中断后继续执行，这里会更新为新的 turn ID。
	RunTurnID   string `json:"run_turn_id" gorm:"index;type:varchar(128)"`
	ThreadID    string `json:"thread_id" gorm:"index;type:varchar(128)"`
	SessionID   string `json:"session_id" gorm:"index;type:varchar(128)"`
	Agent       string `json:"agent" gorm:"index;type:varchar(64)"`
	Question    string `json:"question" gorm:"type:text"`         // 用户问题
	Answer      string `json:"answer" gorm:"type:text"`           // AI回答
	IsCompleted bool   `json:"is_completed" gorm:"default:false"` // 是否已完整回答
	// RecoveryStatus 表示执行层的恢复状态，与 IsCompleted 不同：
	// 事件补录完成不代表对话已经恢复完成，只有 TurnID 对应的整个逻辑对话结束才算完成。
	RecoveryStatus  string     `json:"recovery_status" gorm:"index;type:varchar(32);default:''"`
	RecoveryAttempt int        `json:"recovery_attempt" gorm:"default:0"`
	RecoveryError   string     `json:"recovery_error" gorm:"type:text"`
	CreatedAt       time.Time  `json:"created_at" gorm:"index;not null"` // 创建时间
	CompletedAt     *time.Time `json:"completed_at"`                     // 完成时间
	SourceChannel   string     `json:"source_channel,omitempty" gorm:"index;type:varchar(64)"`
	SourceAccountID string     `json:"source_account_id,omitempty" gorm:"type:varchar(64)"`
	// Delegation 数字分身委派上下文 JSON，普通对话为空。
	Delegation         string     `json:"delegation,omitempty" gorm:"type:text"`
	ModelContextWindow int64      `json:"modelContextWindow"`   // 模型最大上下文窗口
	TokenUsage         TokenUsage `json:"last" gorm:"embedded"` // 本轮交互用量
}

const (
	// RecoveryStatusRunning 表示首次运行正在进行。进程异常退出后会停留在该状态，
	// 下次启动据此判断该逻辑对话需要恢复。
	RecoveryStatusRunning = "running"
	// RecoveryStatusInterrupted 表示服务主动停止或重启时终止了当前 run。
	RecoveryStatusInterrupted = "interrupted"
	// RecoveryStatusRecovering 表示已经启动 recovery continuation turn。
	RecoveryStatusRecovering = "recovering"
	// RecoveryStatusCompleted 表示执行层已经正常结束。
	RecoveryStatusCompleted = "completed"
	// RecoveryStatusFailed 表示恢复或执行失败；failed 不会被自动重跑。
	RecoveryStatusFailed = "failed"
)

// 轮次查询的分页参数。
const (
	// DefaultTurnLimit 未指定 limit 时返回的轮次数量。
	DefaultTurnLimit = 200
	// MaxTurnLimit 单次查询的最大轮次数量，limit 传负数表示尽量取全量。
	MaxTurnLimit = 1000
)

// TurnQuery 轮次查询条件。
type TurnQuery struct {
	// SessionID 会话标识，必填。
	SessionID string
	// ThreadID 线程标识：指定后只查该线程下的轮次。
	ThreadID string
	// BeforeSeq 只取 seq 小于该值的记录，用于向前翻页（加载更早的轮次）。
	BeforeSeq uint
	// Since 只取创建时间不早于该时刻的记录，用于断线后的增量补发。
	Since time.Time
	// Limit 返回条数：0 使用默认值，负数表示取全量（受 MaxTurnLimit 限制）。
	Limit int
}

// NormalizeLimit 归一化 limit，返回实际生效的条数。
func (q TurnQuery) NormalizeLimit() int {
	switch {
	case q.Limit < 0:
		return MaxTurnLimit
	case q.Limit == 0:
		return DefaultTurnLimit
	case q.Limit > MaxTurnLimit:
		return MaxTurnLimit
	default:
		return q.Limit
	}
}

func (s *sessionStorage) RequestSave(ctx context.Context, sessionID, reqID, quest, agent, sourceChannel, sourceAccountID, delegation string) error {
	req := &SessionTurn{
		SessionID:       sessionID,
		ReqID:           reqID,
		Question:        quest,
		CreatedAt:       time.Now(),
		Agent:           agent,
		SourceChannel:   sourceChannel,
		SourceAccountID: sourceAccountID,
		Delegation:      delegation,
		RecoveryStatus:  RecoveryStatusRunning,
	}
	return s.db.WithContext(ctx).Save(req).Error
}

// TurnSave 按 req_id 更新轮次。Updates(struct) 会跳过零值字段，
// 因此补写回答时不会清掉之前写入的 session/thread/delegation。
func (s *sessionStorage) TurnSave(ctx context.Context, turn *SessionTurn) error {
	return s.db.WithContext(ctx).Where("req_id = ?", turn.ReqID).Updates(turn).Error
}

func (s *sessionStorage) TurnQueryByID(ctx context.Context, turnID string) *SessionTurn {
	var ret SessionTurn
	s.db.WithContext(ctx).Where("turn_id = ?", turnID).First(&ret)
	if ret.ReqID == "" {
		return nil
	}
	return &ret
}

// TurnList 按会话/线程分页查询轮次。
// 倒序取最近 N 条（便于翻页与 limit 语义），返回前按 seq 升序（见 listBySeqOrder）。
func (s *sessionStorage) TurnList(ctx context.Context, query TurnQuery) ([]SessionTurn, error) {
	if query.SessionID == "" && query.ThreadID == "" {
		return nil, errors.New("session_id or thread_id is required")
	}

	tx := s.db.WithContext(ctx).Model(&SessionTurn{})
	if query.SessionID != "" {
		tx = tx.Where("session_id = ?", query.SessionID)
	}
	if query.ThreadID != "" {
		tx = tx.Where("thread_id = ?", query.ThreadID)
	}
	if query.BeforeSeq > 0 {
		tx = tx.Where("seq < ?", query.BeforeSeq)
	}
	if !query.Since.IsZero() {
		tx = tx.Where("created_at >= ?", query.Since)
	}
	threads := s.tableName("SessionThread")
	tx = tx.Where(
		fmt.Sprintf("NOT EXISTS (SELECT 1 FROM %s st WHERE st.thread_id = session_turns.thread_id AND st.isdel = ?)", threads),
		true,
	)

	return listBySeqOrder[SessionTurn](ctx, s.db, tx, "seq desc", query.NormalizeLimit())
}

// TurnListRecoverableByAgent 只返回运行中、主动中断、恢复中或已完成但可能
// 还没写回 IsCompleted 的对话。历史普通失败轮次的 RecoveryStatus 为空，
// 不能被自动重跑，否则升级后会把旧失败全部执行一遍。
func (s *sessionStorage) TurnListRecoverableByAgent(ctx context.Context, agent string, since time.Time, limit int) ([]SessionTurn, error) {
	if limit <= 0 {
		limit = 200
	} else if limit > MaxTurnLimit {
		limit = MaxTurnLimit
	}
	tx := s.db.WithContext(ctx).Model(&SessionTurn{}).
		Where("agent = ? AND is_completed = ?", agent, false).
		Where("recovery_status IN ?", []string{
			RecoveryStatusRunning,
			RecoveryStatusInterrupted,
			RecoveryStatusRecovering,
			RecoveryStatusCompleted,
		})
	if !since.IsZero() {
		tx = tx.Where("created_at >= ?", since)
	}
	threads := s.tableName("SessionThread")
	tx = tx.Where(
		fmt.Sprintf("NOT EXISTS (SELECT 1 FROM %s st WHERE st.thread_id = session_turns.thread_id AND st.isdel = ?)", threads),
		true,
	)

	return listBySeqOrder[SessionTurn](ctx, s.db, tx, "seq asc", limit)
}

func (s *sessionStorage) TurnRecoveryUpdate(ctx context.Context, reqID, runTurnID, status, lastError string, attempt int) error {
	if reqID == "" {
		return errors.New("req_id is required")
	}
	updates := map[string]any{
		"recovery_status": status,
		"recovery_error":  lastError,
	}
	if attempt >= 0 {
		updates["recovery_attempt"] = attempt
	}
	if runTurnID != "" {
		updates["run_turn_id"] = runTurnID
	}
	return s.db.WithContext(ctx).Model(&SessionTurn{}).
		Where("req_id = ?", reqID).
		Updates(updates).Error
}

func (s *sessionStorage) TurnTokenUsage(ctx context.Context, turnID string, tokenUsage TokenUsage, contextWindow int64) error {
	// contextWindow 为 0 时 gorm 的 Updates(struct) 会忽略该字段，保留库里已有的值。
	// 恢复后的 Token 事件携带实际 RunTurnID，因此两个 ID 都要匹配。
	return s.db.WithContext(ctx).Where("turn_id = ? OR run_turn_id = ?", turnID, turnID).
		Updates(&SessionTurn{TokenUsage: tokenUsage, ModelContextWindow: contextWindow}).Error
}
