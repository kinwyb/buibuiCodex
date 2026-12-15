package twinrunner

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestObserverReportsTaskActivity(t *testing.T) {
	type activeCall struct {
		auth string
		req  ActiveRequest
	}
	calls := make(chan activeCall, 4)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sessions/active" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var req ActiveRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode active body: %v", err)
		}
		calls <- activeCall{auth: r.Header.Get("Authorization"), req: req}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	obs := NewObserver(ObserverOptions{
		Client:  NewClient(runner.URL, "secret-obs", time.Second),
		Timeout: time.Second,
	})
	obs.TaskStarted("E001")
	obs.TaskEnded("E001")

	seen := make(map[bool]bool, 2)
	for i := 0; i < 2; i++ {
		select {
		case got := <-calls:
			if got.auth != "Bearer secret-obs" || got.req.UserID != "E001" {
				t.Fatalf("active call = %+v", got)
			}
			seen[got.req.Active] = true
		case <-time.After(time.Second):
			t.Fatal("任务活动未上报 runner")
		}
	}
	if !seen[true] || !seen[false] {
		t.Fatalf("应分别上报任务开始与结束: %+v", seen)
	}
}

func TestObserverExecutorRevokedClosesTwinPage(t *testing.T) {
	closeCalls := make(chan CloseRequest, 4)
	runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sessions/close" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var req CloseRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode close body: %v", err)
		}
		closeCalls <- req
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(runner.Close)

	obs := NewObserver(ObserverOptions{
		Client:  NewClient(runner.URL, "secret-obs", time.Second),
		Timeout: time.Second,
	})
	// 人工浏览器（非 twin 页面）接管不应关闭 runner 页面
	obs.ExecutorRevoked("E001", "viewer-employee")
	select {
	case got := <-closeCalls:
		t.Fatalf("非 twin 执行器接管不应触发 runner close: %+v", got)
	case <-time.After(50 * time.Millisecond):
	}

	obs.ExecutorRevoked("E001", ViewerID("E001"))
	select {
	case got := <-closeCalls:
		if got.UserID != "E001" || got.Reason != "revoked" {
			t.Fatalf("CloseRequest = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("twin 执行器被接管后应关闭 runner 页面")
	}
}
