package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kinwyb/buibuiCodex/internal/db"
)

type fakeTaskService struct {
	tasks map[string]*db.Task
}

func newFakeTaskService() *fakeTaskService {
	return &fakeTaskService{tasks: make(map[string]*db.Task)}
}

func (f *fakeTaskService) Tasks() (map[string]*db.Task, error) {
	result := make(map[string]*db.Task, len(f.tasks))
	for id, task := range f.tasks {
		clone := *task
		result[id] = &clone
	}
	return result, nil
}

func (f *fakeTaskService) SaveTask(task *db.Task) error {
	if task.ID == "" {
		task.ID = "task-new"
	}
	clone := *task
	f.tasks[task.ID] = &clone
	return nil
}

func (f *fakeTaskService) DeleteTask(taskID string) error {
	delete(f.tasks, taskID)
	return nil
}

func (f *fakeTaskService) NextRun(taskID string) (time.Time, bool) {
	if _, ok := f.tasks[taskID]; !ok {
		return time.Time{}, false
	}
	return time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local), true
}

func TestTaskHandlersCreateUpdateAndDelete(t *testing.T) {
	service := newFakeTaskService()
	server := &Server{}
	server.SetTaskService(service)

	createBody := `{"name":"每日报表","description":"日报","enabled":true,"one_time":false,"cron":"0 0 9 * * *","session_id":"session-1","content":"生成日报"}`
	createReq := httptest.NewRequest(http.MethodPost, "/admin/v1/tasks", strings.NewReader(createBody))
	createRec := httptest.NewRecorder()
	server.handleTaskCreate(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Data taskView `json:"data"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Data.ID != "task-new" || created.Data.NextRun == "" {
		t.Fatalf("created task = %#v", created.Data)
	}

	updateBody := `{"name":"每日经营报表","description":"日报","enabled":false,"one_time":false,"cron":"0 30 8 * * *","session_id":"session-1","content":"生成经营日报"}`
	updateReq := httptest.NewRequest(http.MethodPut, "/admin/v1/tasks/task-new", strings.NewReader(updateBody))
	updateReq.SetPathValue("id", "task-new")
	updateRec := httptest.NewRecorder()
	server.handleTaskUpdate(updateRec, updateReq)
	if updateRec.Code != http.StatusOK {
		t.Fatalf("update status = %d, body = %s", updateRec.Code, updateRec.Body.String())
	}
	if got := service.tasks["task-new"]; got.Name != "每日经营报表" || got.Enabled {
		t.Fatalf("updated task = %#v", got)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/admin/v1/tasks", nil)
	listRec := httptest.NewRecorder()
	server.handleTaskList(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", listRec.Code, listRec.Body.String())
	}
	if !strings.Contains(listRec.Body.String(), "每日经营报表") {
		t.Fatalf("list body = %s", listRec.Body.String())
	}

	deleteReq := httptest.NewRequest(http.MethodDelete, "/admin/v1/tasks/task-new", nil)
	deleteReq.SetPathValue("id", "task-new")
	deleteRec := httptest.NewRecorder()
	server.handleTaskDelete(deleteRec, deleteReq)
	if deleteRec.Code != http.StatusOK {
		t.Fatalf("delete status = %d, body = %s", deleteRec.Code, deleteRec.Body.String())
	}
	if len(service.tasks) != 0 {
		t.Fatalf("task was not deleted: %#v", service.tasks)
	}
}

func TestTaskListResolvesSessionSource(t *testing.T) {
	storage, err := db.NewSQLiteStorage(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	defer data.Close()
	if err := data.Session().SessionSave(context.Background(), &db.Session{
		SessionID: "session-1",
		Channel:   "wxcom",
		AccountID: "acc-1",
		ChatID:    "chat-1",
		UserID:    "user-1",
	}); err != nil {
		t.Fatal(err)
	}

	service := newFakeTaskService()
	service.tasks["task-1"] = &db.Task{ID: "task-1", Name: "日报", Enabled: true, Cron: "0 0 9 * * *", SessionID: "session-1", Content: "生成"}
	service.tasks["task-2"] = &db.Task{ID: "task-2", Name: "历史任务", Enabled: true, Cron: "0 0 9 * * *", SessionID: "missing-session", Content: "生成"}
	server := &Server{opts: Options{Sessions: data.Session()}}
	server.SetTaskService(service)

	req := httptest.NewRequest(http.MethodGet, "/admin/v1/tasks", nil)
	rec := httptest.NewRecorder()
	server.handleTaskList(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data struct {
			Tasks    []taskView `json:"tasks"`
			Channels []string   `json:"channels"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]taskView, len(body.Data.Tasks))
	for _, task := range body.Data.Tasks {
		byID[task.ID] = task
	}
	if got := byID["task-1"].Session; got == nil || got.UserID != "user-1" || got.Channel != "wxcom" {
		t.Fatalf("resolved session = %#v", got)
	}
	if !byID["task-2"].SessionMissing {
		t.Fatalf("missing session was not flagged: %#v", byID["task-2"])
	}
	if len(body.Data.Channels) != 1 || body.Data.Channels[0] != "wxcom" {
		t.Fatalf("channels = %#v", body.Data.Channels)
	}
}

func TestTaskSessionSearchFiltersByChannelAndUser(t *testing.T) {
	storage, err := db.NewSQLiteStorage(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := db.NewData(storage)
	defer data.Close()
	ctx := context.Background()
	for _, session := range []*db.Session{
		{SessionID: "session-1", Channel: "wxcom", UserID: "user-1", ChatID: "chat-1"},
		{SessionID: "session-2", Channel: "wxcom", UserID: "user-2", ChatID: "chat-2"},
		{SessionID: "session-3", Channel: "telegram", UserID: "user-1", ChatID: "chat-3"},
	} {
		if err := data.Session().SessionSave(ctx, session); err != nil {
			t.Fatal(err)
		}
	}
	server := &Server{opts: Options{Sessions: data.Session()}}

	req := httptest.NewRequest(http.MethodGet, "/admin/v1/tasks/sessions?channel=wxcom&user_id=user-1", nil)
	rec := httptest.NewRecorder()
	server.handleTaskSessionSearch(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data struct {
			Sessions []sessionView `json:"sessions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data.Sessions) != 1 || body.Data.Sessions[0].SessionID != "session-1" {
		t.Fatalf("sessions = %#v", body.Data.Sessions)
	}

	emptyReq := httptest.NewRequest(http.MethodGet, "/admin/v1/tasks/sessions", nil)
	emptyRec := httptest.NewRecorder()
	server.handleTaskSessionSearch(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty filter status = %d, body = %s", emptyRec.Code, emptyRec.Body.String())
	}
}

func TestTaskHandlerRejectsInvalidCron(t *testing.T) {
	service := newFakeTaskService()
	server := &Server{}
	server.SetTaskService(service)
	body := `{"name":"错误任务","enabled":true,"cron":"0 9 * * *","session_id":"session-1","content":"执行"}`
	req := httptest.NewRequest(http.MethodPost, "/admin/v1/tasks", strings.NewReader(body))
	rec := httptest.NewRecorder()
	server.handleTaskCreate(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "cron") {
		t.Fatalf("field error missing: %s", rec.Body.String())
	}
	if len(service.tasks) != 0 {
		t.Fatalf("invalid task was saved: %#v", service.tasks)
	}
}
