package db

import (
	"context"
	"log/slog"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"uuid"
)

// Task 定时任务。
type Task struct {
	ID          string   `json:"task_id" gorm:"primaryKey;type:varchar(128)"` // 任务唯一ID
	Name        string   `json:"name" gorm:"type:varchar(128)"`               // 任务名称
	Description string   `json:"description" gorm:"type:varchar(128)"`        // 任务描述
	Enabled     bool     `json:"enabled"`                                     // 是否启用
	OneTime     bool     `json:"one_time" gorm:"default:false"`               // 是否为一次性任务
	Cron        string   `json:"cron" gorm:"type:varchar(30)"`                // 定时配置
	SessionID   string   `json:"session_id" gorm:"index;type:varchar(128)"`   // 触发后归属的会话
	Content     string   `json:"content" gorm:"type:text"`                    // 任务内容，发送给 AI 的内容
	Session     *Session `json:"-" gorm:"-"`                                  // 关联的会话信息
}

// ITask 定时任务存储接口。
type ITask interface {
	Init()
	// Load 加载所有任务。
	Load(ctx context.Context) (map[string]*Task, error)
	// TaskQueryBySessionID 根据 session_id 查询任务。
	TaskQueryBySessionID(ctx context.Context, sessionID string) ([]*Task, error)
	// Save 保存单个任务（ID 为空时自动生成）。
	Save(ctx context.Context, task *Task) error
	// Delete 删除单个任务。
	Delete(ctx context.Context, taskID string) error
	// QueryByID 根据 ID 查询任务，并带出关联会话。
	QueryByID(ctx context.Context, taskID string) (*Task, error)
}

type taskStorage struct {
	db *gorm.DB
}

func newTaskStorage(db *gorm.DB) *taskStorage {
	return &taskStorage{db: db}
}

func (t *taskStorage) Init() {
	if err := t.db.AutoMigrate(&Task{}); err != nil {
		slog.Warn("迁移定时任务表失败", "error", err)
	}
}

func (t *taskStorage) Load(ctx context.Context) (map[string]*Task, error) {
	var tasks []*Task
	if err := t.db.WithContext(ctx).Find(&tasks).Error; err != nil {
		return nil, err
	}
	ret := make(map[string]*Task, len(tasks))
	for _, task := range tasks {
		ret[task.ID] = task
	}
	return ret, nil
}

func (t *taskStorage) TaskQueryBySessionID(ctx context.Context, sessionID string) ([]*Task, error) {
	var tasks []*Task
	if err := t.db.WithContext(ctx).Where("session_id = ?", sessionID).Find(&tasks).Error; err != nil {
		return nil, err
	}
	return tasks, nil
}

func (t *taskStorage) Save(ctx context.Context, task *Task) error {
	if task.ID == "" {
		task.ID = uuid.NewV4().String()
	}
	return t.db.WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Select("*").Create(task).Error
}

func (t *taskStorage) Delete(ctx context.Context, taskID string) error {
	if taskID == "" {
		return nil
	}
	return t.db.WithContext(ctx).Delete(&Task{ID: taskID}).Error
}

func (t *taskStorage) QueryByID(ctx context.Context, taskID string) (*Task, error) {
	var task Task
	if err := t.db.WithContext(ctx).Where("id = ?", taskID).First(&task).Error; err != nil {
		return nil, err
	}
	var session Session
	if err := t.db.WithContext(ctx).Where("session_id = ?", task.SessionID).First(&session).Error; err != nil {
		return nil, err
	}
	task.Session = &session
	return &task, nil
}

var _ ITask = (*taskStorage)(nil)
