package db

import (
	"context"
	"log/slog"
	"time"

	"gorm.io/gorm"
)

// Session 一个来源会话（渠道 + 账号 + 聊天 + 用户）。
type Session struct {
	SessionID  string    `json:"session_id" gorm:"uniqueIndex;type:varchar(128)"`
	Seq        uint      `json:"seq" gorm:"primaryKey;autoIncrement"`
	Channel    string    `json:"channel" gorm:"index;type:varchar(64)"`    // 来源渠道
	AccountID  string    `json:"account_id" gorm:"index;type:varchar(64)"` // 账号ID（多账号场景）
	ChatID     string    `json:"chat_id" gorm:"index;type:varchar(64)"`    // 聊天ID
	UserID     string    `json:"user_id" gorm:"index;type:varchar(64)"`    // 用户ID
	CreateTime time.Time `json:"create_time" gorm:"index;not null"`
}

// TokenUsage 单次或累计的详细 Token 拆分。
type TokenUsage struct {
	TotalTokens           int64 `json:"totalTokens"`           // 总 Token 数
	InputTokens           int64 `json:"inputTokens"`           // 输入 Token 数
	CachedInputTokens     int64 `json:"cachedInputTokens"`     // 命中的缓存 Token
	CacheWriteInputTokens int64 `json:"cacheWriteInputTokens"` // 写入缓存的 Token
	OutputTokens          int64 `json:"outputTokens"`          // 输出 Token 数
	ReasoningOutputTokens int64 `json:"reasoningOutputTokens"` // 推理消耗的 Token
}

// SessionSearchQuery 按来源渠道和用户筛选会话。
type SessionSearchQuery struct {
	Channel string
	UserID  string
	Limit   int
}

// ISession 会话存储接口：会话、线程、轮次与轮次事件。
type ISession interface {
	Init()

	// SessionSave 保存会话（已存在则保留首次创建时间）。
	SessionSave(ctx context.Context, session *Session) error
	// SessionQueryByID 按 sessionID 查询会话。
	SessionQueryByID(ctx context.Context, sessionID string) *Session
	// SessionSearch 按来源渠道和用户筛选会话，避免一次加载全部会话。
	SessionSearch(ctx context.Context, query SessionSearchQuery) ([]Session, error)
	// SessionChannels 返回会话中出现过的来源渠道，用于筛选项。
	SessionChannels(ctx context.Context) ([]string, error)

	// ThreadQueryByID 按 threadID 查询未删除的线程。
	ThreadQueryByID(ctx context.Context, threadID string) *SessionThread
	// ThreadSave 保存线程（已存在时只更新 last_update）。
	ThreadSave(ctx context.Context, thread *SessionThread) error
	// ThreadDelete 软删除指定会话下的线程，只标记 isdel，不物理删除历史数据。
	ThreadDelete(ctx context.Context, sessionID, threadID string) error
	// LastThread 查询指定线程作用域（普通会话即 sessionID）下指定 agent 最近使用的线程。
	LastThread(ctx context.Context, threadKey, agent string) *SessionThread
	// ThreadList 查询会话下的所有未删除线程，按创建时间升序。
	ThreadList(ctx context.Context, sessionID string) ([]SessionThread, error)
	// ThreadPage 按用户分页查询线程，按最后更新时间倒序。
	ThreadPage(ctx context.Context, query ThreadQuery) ([]SessionThread, error)
	// ThreadSummaries 批量查询线程的轮次摘要（首轮提问 / 末轮内容 / 轮次数量）。
	ThreadSummaries(ctx context.Context, threadIDs []string) (map[string]ThreadSummary, error)
	// ThreadTokenUsage 按 threadID 更新线程累计 token 用量。
	ThreadTokenUsage(ctx context.Context, threadID string, tokenUsage TokenUsage) error

	// RequestSave 为一次入站请求创建轮次记录（初始状态 running）。
	RequestSave(ctx context.Context, sessionID, reqID, quest, agent, sourceChannel, sourceAccountID, delegation string) error
	// TurnSave 按 req_id 更新轮次；零值字段不会覆盖已有数据。
	TurnSave(ctx context.Context, turn *SessionTurn) error
	// TurnQueryByID 按逻辑 turnID 查询轮次。
	TurnQueryByID(ctx context.Context, turnID string) *SessionTurn
	// TurnList 按会话/线程分页查询轮次，结果按 seq 升序返回。
	TurnList(ctx context.Context, query TurnQuery) ([]SessionTurn, error)
	// TurnListRecoverableByAgent 查询需要恢复或补齐完成状态的逻辑对话。
	TurnListRecoverableByAgent(ctx context.Context, agent string, since time.Time, limit int) ([]SessionTurn, error)
	// TurnRecoveryUpdate 更新执行层恢复状态；runTurnID 为空保留原值，attempt < 0 保留原次数。
	TurnRecoveryUpdate(ctx context.Context, reqID, runTurnID, status, lastError string, attempt int) error
	// TurnTokenUsage 按 turnID/runTurnID 更新本轮 token 用量；contextWindow 为 0 时保留原值。
	TurnTokenUsage(ctx context.Context, turnID string, tokenUsage TokenUsage, contextWindow int64) error

	// TurnEventSave 保存会话事件。
	TurnEventSave(ctx context.Context, event *TurnEvent) error
	// TurnEventUpsert 幂等保存会话事件：ID 已存在时更新内容。
	TurnEventUpsert(ctx context.Context, event *TurnEvent) error
	// TurnEventList 按轮次/线程查询会话事件，结果按 seq 升序返回。
	TurnEventList(ctx context.Context, query TurnEventQuery) ([]TurnEvent, error)
	// TurnEventOpenTurns 找出时间窗口内存在 started 但缺少 completed 的轮次。
	TurnEventOpenTurns(ctx context.Context, since time.Time, limit int) ([]TurnEventOpenTurn, error)
	// TurnEventDeleteByMethods 删除某轮下指定 method 的事件（逐 token 增量帧清理）。
	TurnEventDeleteByMethods(ctx context.Context, turnID string, methods []string) error
}

// sessionStorage ISession 的 GORM 实现，跨文件按领域拆分：
// 会话在本文件，线程见 thread.go，轮次见 turn.go，事件见 turn_event.go。
type sessionStorage struct {
	db *gorm.DB
}

func newSessionStorage(db *gorm.DB) *sessionStorage {
	return &sessionStorage{db: db}
}

func (s *sessionStorage) Init() {
	if err := s.db.AutoMigrate(&Session{}, &SessionThread{}, &SessionTurn{}, &TurnEvent{}); err != nil {
		slog.Warn("迁移会话表失败", "error", err)
	}
	s.backfillRunTurnID()
	s.backfillThreadKey()
}

// backfillThreadKey 兼容升级前的数据：旧版本没有线程作用域列，按会话 id 回填。
// 普通会话升级后仍续用原 thread；旧的共享 twin thread 归为 session 级，委派任务不再命中它。
func (s *sessionStorage) backfillThreadKey() {
	if err := s.db.Model(&SessionThread{}).
		Where("thread_key IS NULL OR thread_key = ''").
		Update("thread_key", gorm.Expr("session_id")).Error; err != nil {
		slog.Warn("回填 session_threads.thread_key 失败", "error", err.Error())
	}
}

// backfillRunTurnID 兼容升级前的数据：旧版本 TurnID 同时就是实际运行的 turn ID，
// 只需把空的 RunTurnID 补成 TurnID；重复启动不会覆盖恢复流程写入的新值。
func (s *sessionStorage) backfillRunTurnID() {
	if err := s.db.Model(&SessionTurn{}).
		Where("run_turn_id IS NULL OR run_turn_id = ''").
		Update("run_turn_id", gorm.Expr("turn_id")).Error; err != nil {
		slog.Warn("回填 session_turns.run_turn_id 失败", "error", err.Error())
	}
	if err := s.db.Model(&TurnEvent{}).
		Where("run_turn_id IS NULL OR run_turn_id = ''").
		Update("run_turn_id", gorm.Expr("turn_id")).Error; err != nil {
		slog.Warn("回填 turn_events.run_turn_id 失败", "error", err.Error())
	}
}

func (s *sessionStorage) SessionSave(ctx context.Context, session *Session) error {
	if session.CreateTime.IsZero() {
		session.CreateTime = time.Now()
	}
	return s.db.WithContext(ctx).Where("session_id = ?", session.SessionID).FirstOrCreate(session).Error
}

func (s *sessionStorage) SessionQueryByID(ctx context.Context, sessionID string) *Session {
	var ret Session
	s.db.WithContext(ctx).Where("session_id = ?", sessionID).First(&ret)
	if ret.SessionID == "" {
		return nil
	}
	return &ret
}

func (s *sessionStorage) SessionChannels(ctx context.Context) ([]string, error) {
	var channels []string
	err := s.db.WithContext(ctx).Model(&Session{}).
		Where("channel <> ''").
		Distinct("channel").
		Order("channel ASC").
		Pluck("channel", &channels).Error
	if err != nil {
		return nil, err
	}
	return channels, nil
}

func (s *sessionStorage) SessionSearch(ctx context.Context, query SessionSearchQuery) ([]Session, error) {
	tx := s.db.WithContext(ctx).Model(&Session{})
	if query.Channel != "" {
		// 渠道列存的是类型加账号（如 wxcom:bot）；按类型筛选时同时命中前缀。
		tx = tx.Where("channel = ? OR channel LIKE ?", query.Channel, query.Channel+":%")
	}
	if query.UserID != "" {
		tx = tx.Where("user_id = ?", query.UserID)
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var sessions []Session
	if err := tx.Order("create_time DESC").Limit(limit).Find(&sessions).Error; err != nil {
		return nil, err
	}
	return sessions, nil
}

// tableName 返回模型对应的实际表名，避免关联查询里写死表名。
func (s *sessionStorage) tableName(model string) string {
	if s.db.NamingStrategy == nil {
		return ""
	}
	return s.db.NamingStrategy.TableName(model)
}

var _ ISession = (*sessionStorage)(nil)
