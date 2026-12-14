package state

import (
	"errors"
	"sort"

	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
)

// TaskDraft 是定时任务 Inspector 中正在编辑的配置。
type TaskDraft struct {
	OriginalID  string
	New         bool
	Name        string
	Description string
	Enabled     bool
	OneTime     bool
	Cron        string
	SessionID   string
	Content     string
}

// TaskSessionFilter 是按来源和用户筛选候选会话的状态。
type TaskSessionFilter struct {
	Channel   string
	UserID    string
	Results   []api.TaskSession
	Searching bool
	Searched  bool
	Err       string
}

// TaskPage 是定时任务列表与编辑器状态。
type TaskPage struct {
	Loaded        bool
	Loading       bool
	Tasks         []api.Task
	Channels      []string
	SessionFilter TaskSessionFilter
	Selected      string
	Draft         TaskDraft
	Dirty         bool
	Busy          bool
	Err           string
	FieldErrors   []api.ErrorField
	Notice        string
}

// TasksLoaded 报告定时任务列表是否已成功读取。
func (s *Store) TasksLoaded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tasks.Loaded
}

// BeginTasksLoad 标记定时任务列表开始读取。
func (s *Store) BeginTasksLoad() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks.Loading || s.tasks.Busy {
		return false
	}
	s.tasks.Loading = true
	s.tasks.Err = ""
	s.tasks.FieldErrors = nil
	return true
}

// FinishTasks 提交定时任务列表读取结果。
func (s *Store) FinishTasks(snapshot api.TasksSnapshot, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks.Loading = false
	if err != nil {
		s.tasks.Err = err.Error()
		return
	}
	s.tasks.Loaded = true
	s.tasks.Tasks = cloneTasks(snapshot.Tasks)
	s.tasks.Channels = append([]string(nil), snapshot.Channels...)
	s.tasks.Err = ""
	s.tasks.FieldErrors = nil
	s.tasks.Busy = false

	selected := s.tasks.Selected
	if findTask(s.tasks.Tasks, selected) == nil && len(s.tasks.Tasks) > 0 {
		selected = s.tasks.Tasks[0].ID
	}
	s.selectTaskLocked(selected)
}

// SelectTask 选择列表中的任务并重置 Inspector。
func (s *Store) SelectTask(taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if findTask(s.tasks.Tasks, taskID) == nil {
		return
	}
	s.selectTaskLocked(taskID)
}

// DiscardTaskDraft 丢弃当前未保存修改并恢复已保存内容。
func (s *Store) DiscardTaskDraft() {
	s.mu.Lock()
	defer s.mu.Unlock()
	taskID := s.tasks.Draft.OriginalID
	if findTask(s.tasks.Tasks, taskID) == nil && len(s.tasks.Tasks) > 0 {
		taskID = s.tasks.Tasks[0].ID
	}
	s.selectTaskLocked(taskID)
}

// NewTask 创建空白定时任务草稿。
func (s *Store) NewTask() {
	s.mu.Lock()
	defer s.mu.Unlock()
	sessionID := s.tasks.Draft.SessionID
	if sessionID == "" && len(s.tasks.SessionFilter.Results) > 0 {
		sessionID = s.tasks.SessionFilter.Results[0].SessionID
	}
	s.tasks.Selected = ""
	s.tasks.Draft = TaskDraft{
		New:       true,
		Enabled:   true,
		Cron:      "0 0 9 * * *",
		SessionID: sessionID,
	}
	s.tasks.Dirty = true
	s.tasks.Err = ""
	s.tasks.FieldErrors = nil
	s.tasks.Notice = ""
}

// UpdateTaskDraft 保存 Inspector 当前输入，并重新计算未保存状态。
func (s *Store) UpdateTaskDraft(draft TaskDraft) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks.Draft = draft
	if draft.New {
		s.tasks.Dirty = true
		return
	}
	task := findTask(s.tasks.Tasks, draft.OriginalID)
	s.tasks.Dirty = task == nil || !sameTaskDraft(draft, *task)
}

// UpdateTaskSessionFilter 更新会话筛选条件，旧的筛选结果随之失效。
func (s *Store) UpdateTaskSessionFilter(channel, userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks.SessionFilter.Channel == channel && s.tasks.SessionFilter.UserID == userID {
		return
	}
	s.tasks.SessionFilter.Channel = channel
	s.tasks.SessionFilter.UserID = userID
	s.tasks.SessionFilter.Results = nil
	s.tasks.SessionFilter.Searched = false
	s.tasks.SessionFilter.Err = ""
}

// BeginTaskSessionSearch 标记会话筛选开始。
func (s *Store) BeginTaskSessionSearch() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks.SessionFilter.Searching {
		return false
	}
	s.tasks.SessionFilter.Searching = true
	s.tasks.SessionFilter.Err = ""
	return true
}

// FinishTaskSessionSearch 提交会话筛选结果。
func (s *Store) FinishTaskSessionSearch(results []api.TaskSession, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks.SessionFilter.Searching = false
	s.tasks.SessionFilter.Searched = true
	if err != nil {
		s.tasks.SessionFilter.Err = err.Error()
		return
	}
	s.tasks.SessionFilter.Results = cloneTaskSessions(results)
	s.tasks.SessionFilter.Err = ""
}

// BeginTaskAction 标记保存或删除开始。
func (s *Store) BeginTaskAction() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks.Busy || s.tasks.Loading {
		return false
	}
	s.tasks.Busy = true
	s.tasks.Err = ""
	s.tasks.FieldErrors = nil
	s.tasks.Notice = ""
	return true
}

// FinishTaskSave 记录保存后的任务，并切换到该任务。
func (s *Store) FinishTaskSave(task api.Task) {
	s.mu.Lock()
	defer s.mu.Unlock()
	replaced := false
	for i := range s.tasks.Tasks {
		if s.tasks.Tasks[i].ID == task.ID {
			s.tasks.Tasks[i] = task
			replaced = true
			break
		}
	}
	if !replaced {
		s.tasks.Tasks = append(s.tasks.Tasks, task)
	}
	sort.Slice(s.tasks.Tasks, func(i, j int) bool {
		if s.tasks.Tasks[i].Name != s.tasks.Tasks[j].Name {
			return s.tasks.Tasks[i].Name < s.tasks.Tasks[j].Name
		}
		return s.tasks.Tasks[i].ID < s.tasks.Tasks[j].ID
	})
	s.tasks.Selected = task.ID
	s.tasks.Draft = draftFromTask(task)
	s.tasks.Dirty = false
	s.tasks.Busy = false
	s.tasks.Err = ""
	s.tasks.FieldErrors = nil
	s.tasks.Notice = "已保存任务「" + task.Name + "」，配置立即生效"
}

// FinishTaskDelete 从列表移除已删除任务。
func (s *Store) FinishTaskDelete(taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]api.Task, 0, len(s.tasks.Tasks))
	for _, task := range s.tasks.Tasks {
		if task.ID != taskID {
			kept = append(kept, task)
		}
	}
	s.tasks.Tasks = kept
	if s.tasks.Selected == taskID {
		s.tasks.Selected = ""
	}
	if s.tasks.Selected == "" && len(s.tasks.Tasks) > 0 {
		s.tasks.Selected = s.tasks.Tasks[0].ID
	}
	s.selectTaskLocked(s.tasks.Selected)
	s.tasks.Busy = false
	s.tasks.Notice = "已删除任务"
}

// FailTaskAction 记录保存或删除失败。
func (s *Store) FailTaskAction(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks.Busy = false
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		s.tasks.Err = apiErr.Error()
		s.tasks.FieldErrors = append([]api.ErrorField(nil), apiErr.Fields...)
		return
	}
	s.tasks.Err = err.Error()
	s.tasks.FieldErrors = nil
}

func (s *Store) selectTaskLocked(taskID string) {
	s.tasks.Selected = taskID
	s.tasks.Dirty = false
	s.tasks.Err = ""
	s.tasks.FieldErrors = nil
	s.tasks.Notice = ""
	task := findTask(s.tasks.Tasks, taskID)
	if task == nil {
		s.tasks.Draft = TaskDraft{}
		return
	}
	s.tasks.Draft = draftFromTask(*task)
}

func draftFromTask(task api.Task) TaskDraft {
	return TaskDraft{
		OriginalID:  task.ID,
		Name:        task.Name,
		Description: task.Description,
		Enabled:     task.Enabled,
		OneTime:     task.OneTime,
		Cron:        task.Cron,
		SessionID:   task.SessionID,
		Content:     task.Content,
	}
}

func sameTaskDraft(draft TaskDraft, task api.Task) bool {
	return draft.Name == task.Name &&
		draft.Description == task.Description &&
		draft.Enabled == task.Enabled &&
		draft.OneTime == task.OneTime &&
		draft.Cron == task.Cron &&
		draft.SessionID == task.SessionID &&
		draft.Content == task.Content
}

func findTask(tasks []api.Task, taskID string) *api.Task {
	for i := range tasks {
		if tasks[i].ID == taskID {
			return &tasks[i]
		}
	}
	return nil
}

func cloneTaskPage(page TaskPage) TaskPage {
	page.Tasks = cloneTasks(page.Tasks)
	page.Channels = append([]string(nil), page.Channels...)
	page.SessionFilter.Results = cloneTaskSessions(page.SessionFilter.Results)
	page.FieldErrors = append([]api.ErrorField(nil), page.FieldErrors...)
	return page
}

func cloneTasks(tasks []api.Task) []api.Task {
	return append([]api.Task(nil), tasks...)
}

func cloneTaskSessions(sessions []api.TaskSession) []api.TaskSession {
	return append([]api.TaskSession(nil), sessions...)
}
