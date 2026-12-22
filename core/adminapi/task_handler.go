package adminapi

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/cron"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

// TaskService 是管理端配置定时任务所需的最小接口。
type TaskService interface {
	Tasks() (map[string]*db.Task, error)
	SaveTask(task *db.Task) error
	DeleteTask(taskID string) error
	NextRun(taskID string) (time.Time, bool)
}

type taskRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	OneTime     bool   `json:"one_time"`
	Cron        string `json:"cron"`
	SessionID   string `json:"session_id"`
	Content     string `json:"content"`
}

type taskView struct {
	ID             string       `json:"task_id"`
	Name           string       `json:"name"`
	Description    string       `json:"description"`
	Enabled        bool         `json:"enabled"`
	OneTime        bool         `json:"one_time"`
	Cron           string       `json:"cron"`
	SessionID      string       `json:"session_id"`
	Content        string       `json:"content"`
	NextRun        string       `json:"next_run,omitempty"`
	Session        *sessionView `json:"session,omitempty"`
	SessionMissing bool         `json:"session_missing,omitempty"`
}

type sessionView struct {
	SessionID  string    `json:"session_id"`
	Channel    string    `json:"channel"`
	AccountID  string    `json:"account_id"`
	ChatID     string    `json:"chat_id"`
	UserID     string    `json:"user_id"`
	CreateTime time.Time `json:"create_time"`
}

func (s *Server) handleTaskList(w http.ResponseWriter, r *http.Request) {
	service := s.taskService()
	if service == nil {
		writeError(w, http.StatusServiceUnavailable, "task_unavailable", "定时任务服务尚未就绪")
		return
	}
	taskMap, err := service.Tasks()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "读取定时任务失败")
		return
	}
	ids := make([]string, 0, len(taskMap))
	for id := range taskMap {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		left, right := taskMap[ids[i]], taskMap[ids[j]]
		if left.Name != right.Name {
			return left.Name < right.Name
		}
		return left.ID < right.ID
	})
	tasks := make([]taskView, 0, len(ids))
	for _, id := range ids {
		tasks = append(tasks, s.taskViewOf(r.Context(), taskMap[id], service))
	}

	channels := s.configuredChannels(r.Context())
	if s.opts.Sessions != nil {
		values, err := s.opts.Sessions.SessionChannels(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "读取渠道列表失败")
			return
		}
		channels = append(channels, values...)
	}
	writeJSON(w, http.StatusOK, dataResponse{Data: map[string]any{
		"tasks":    tasks,
		"channels": uniqueSortedChannels(channels),
	}})
}

func (s *Server) handleTaskSessionSearch(w http.ResponseWriter, r *http.Request) {
	if s.opts.Sessions == nil {
		writeError(w, http.StatusServiceUnavailable, "session_unavailable", "会话服务尚未就绪")
		return
	}
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	userID := strings.TrimSpace(r.URL.Query().Get("user_id"))
	if channel == "" && userID == "" {
		writeFieldError(w, http.StatusUnprocessableEntity, "session_filter_required", "请至少输入来源或用户", "filter", "来源渠道和用户 ID 至少填写一个")
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value > 0 {
			limit = value
		}
	}
	sessions, err := s.opts.Sessions.SessionSearch(r.Context(), db.SessionSearchQuery{
		Channel: channel,
		UserID:  userID,
		Limit:   limit,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "筛选会话失败")
		return
	}
	items := make([]sessionView, 0, len(sessions))
	for _, session := range sessions {
		items = append(items, sessionViewOf(session))
	}
	writeJSON(w, http.StatusOK, dataResponse{Data: map[string]any{
		"sessions": items,
	}})
}

func (s *Server) configuredChannels(ctx context.Context) []string {
	if s.opts.Config == nil {
		return nil
	}
	_, runtime, err := s.opts.Config.LoadActive(ctx)
	if err != nil || runtime == nil || runtime.Channels == nil {
		return nil
	}
	channels := make([]string, 0, 6)
	if runtime.Channels.WxCom != nil && runtime.Channels.WxCom.Enabled {
		channels = append(channels, "wxcom")
	}
	if runtime.Channels.Telegram != nil && runtime.Channels.Telegram.Enabled {
		channels = append(channels, "telegram")
	}
	if runtime.Channels.WhatsApp != nil && runtime.Channels.WhatsApp.Enabled {
		channels = append(channels, "whatsapp")
	}
	if runtime.Channels.Feishu != nil && runtime.Channels.Feishu.Enabled {
		channels = append(channels, "feishu")
	}
	if runtime.Channels.CLI != nil && runtime.Channels.CLI.Enabled {
		channels = append(channels, "cli")
	}
	if runtime.WebSocket != nil && runtime.WebSocket.Enabled {
		channels = append(channels, "ws")
	}
	return channels
}

func uniqueSortedChannels(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func (s *Server) handleTaskCreate(w http.ResponseWriter, r *http.Request) {
	service := s.taskService()
	if service == nil {
		writeError(w, http.StatusServiceUnavailable, "task_unavailable", "定时任务服务尚未就绪")
		return
	}
	var request taskRequest
	if err := decodeRequestJSON(r, &request, false); err != nil {
		writeFieldError(w, http.StatusUnprocessableEntity, "task_invalid", "定时任务校验失败", "body", err.Error())
		return
	}
	if fields := s.validateTask(r.Context(), &request); len(fields) > 0 {
		writeFieldErrors(w, http.StatusUnprocessableEntity, "task_invalid", "定时任务校验失败", fields)
		return
	}
	task := request.task("")
	if err := service.SaveTask(task); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "保存定时任务失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, dataResponse{Data: s.taskViewOf(r.Context(), task, service)})
}

func (s *Server) handleTaskUpdate(w http.ResponseWriter, r *http.Request) {
	service := s.taskService()
	if service == nil {
		writeError(w, http.StatusServiceUnavailable, "task_unavailable", "定时任务服务尚未就绪")
		return
	}
	taskID := strings.TrimSpace(r.PathValue("id"))
	if !s.taskExists(service, taskID) {
		writeError(w, http.StatusNotFound, "task_not_found", "定时任务不存在")
		return
	}
	var request taskRequest
	if err := decodeRequestJSON(r, &request, false); err != nil {
		writeFieldError(w, http.StatusUnprocessableEntity, "task_invalid", "定时任务校验失败", "body", err.Error())
		return
	}
	if fields := s.validateTask(r.Context(), &request); len(fields) > 0 {
		writeFieldErrors(w, http.StatusUnprocessableEntity, "task_invalid", "定时任务校验失败", fields)
		return
	}
	task := request.task(taskID)
	if err := service.SaveTask(task); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "保存定时任务失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, dataResponse{Data: s.taskViewOf(r.Context(), task, service)})
}

func (s *Server) handleTaskDelete(w http.ResponseWriter, r *http.Request) {
	service := s.taskService()
	if service == nil {
		writeError(w, http.StatusServiceUnavailable, "task_unavailable", "定时任务服务尚未就绪")
		return
	}
	taskID := strings.TrimSpace(r.PathValue("id"))
	if !s.taskExists(service, taskID) {
		writeError(w, http.StatusNotFound, "task_not_found", "定时任务不存在")
		return
	}
	if err := service.DeleteTask(taskID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "删除定时任务失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, dataResponse{Data: map[string]any{"deleted": true}})
}

func (s *Server) taskExists(service TaskService, taskID string) bool {
	if taskID == "" {
		return false
	}
	tasks, err := service.Tasks()
	if err != nil {
		return false
	}
	_, ok := tasks[taskID]
	return ok
}

func (s *Server) validateTask(ctx context.Context, request *taskRequest) []errorField {
	request.Name = strings.TrimSpace(request.Name)
	request.Cron = strings.TrimSpace(request.Cron)
	request.SessionID = strings.TrimSpace(request.SessionID)
	request.Description = strings.TrimSpace(request.Description)
	request.Content = strings.TrimSpace(request.Content)

	fields := make([]errorField, 0, 4)
	if request.Name == "" {
		fields = append(fields, errorField{Path: "name", Message: "任务名称不能为空"})
	}
	if err := cron.ValidateCron(request.Cron); err != nil {
		fields = append(fields, errorField{Path: "cron", Message: err.Error()})
	}
	if request.SessionID == "" {
		fields = append(fields, errorField{Path: "session_id", Message: "归属会话不能为空"})
	} else if s.opts.Sessions != nil && s.opts.Sessions.SessionQueryByID(ctx, request.SessionID) == nil {
		fields = append(fields, errorField{Path: "session_id", Message: "归属会话不存在"})
	}
	if request.Content == "" {
		fields = append(fields, errorField{Path: "content", Message: "任务内容不能为空"})
	}
	return fields
}

func (r taskRequest) task(id string) *db.Task {
	return &db.Task{
		ID:          id,
		Name:        r.Name,
		Description: r.Description,
		Enabled:     r.Enabled,
		OneTime:     r.OneTime,
		Cron:        r.Cron,
		SessionID:   r.SessionID,
		Content:     r.Content,
	}
}

func (s *Server) taskViewOf(ctx context.Context, task *db.Task, service TaskService) taskView {
	view := taskView{
		ID:          task.ID,
		Name:        task.Name,
		Description: task.Description,
		Enabled:     task.Enabled,
		OneTime:     task.OneTime,
		Cron:        task.Cron,
		SessionID:   task.SessionID,
		Content:     task.Content,
	}
	if next, ok := service.NextRun(task.ID); ok {
		view.NextRun = next.Format(time.RFC3339)
	}
	if s.opts.Sessions != nil && task.SessionID != "" {
		if session := s.opts.Sessions.SessionQueryByID(ctx, task.SessionID); session != nil {
			value := sessionViewOf(*session)
			view.Session = &value
		} else {
			view.SessionMissing = true
		}
	}
	return view
}

func sessionViewOf(session db.Session) sessionView {
	return sessionView{
		SessionID:  session.SessionID,
		Channel:    session.Channel,
		AccountID:  session.AccountID,
		ChatID:     session.ChatID,
		UserID:     session.UserID,
		CreateTime: session.CreateTime,
	}
}
