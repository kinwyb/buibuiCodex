package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
)

func TestHistoryViewShowsImmutableMetadataAndRunningRevision(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedHistory(a, api.HistorySnapshot{
		ActiveRevision:  13,
		RunningRevision: 12,
		PendingRestart:  true,
		Revisions: []api.RevisionSummary{
			{
				Revision:  13,
				CreatedAt: time.Date(2026, 11, 30, 6, 30, 0, 0, time.UTC),
				Note:      "candidate release",
				CreatedBy: "admin-key",
				Active:    true,
			},
			{
				Revision:  12,
				CreatedAt: time.Date(2026, 11, 30, 5, 20, 0, 0, time.UTC),
				Note:      "running release",
				CreatedBy: "admin-key",
				Running:   true,
			},
		},
	})
	a.store.SetPage(state.PageHistory)
	tt := ui.NewTester(a.view, 1120, 760)

	createdAt := time.Date(2026, 11, 30, 6, 30, 0, 0, time.UTC).Local().Format("2006-01-02 15:04:05")
	for _, text := range []string{
		"发布历史",
		"版本列表",
		"v13",
		"v12",
		"candidate release",
		"running release",
		createdAt,
		"active",
		"running",
		"待重启",
		"active v13",
		"running v12",
	} {
		if !tt.HasText(text) {
			t.Errorf("history view has no %q; texts: %q", text, tt.Texts())
		}
	}
}

func TestHistoryViewConfirmsRollbackAndKeepsRunningRevision(t *testing.T) {
	key := bytes.Repeat([]byte{0x71}, 32)
	var activations atomic.Int32
	var ifMatch string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/admin/v1/config/revisions/12/activate" {
			http.NotFound(w, r)
			return
		}
		activations.Add(1)
		ifMatch = r.Header.Get("If-Match")
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"data":{"activeRevision":12,"runningRevision":11,"pendingRestart":true,"applyMode":"restart"}}`)
	}))
	defer server.Close()

	a := historyTestApp(server, key)
	a.store.SetPage(state.PageHistory)
	seedAgents(a, api.AgentsSnapshot{
		ActiveRevision:  13,
		RunningRevision: 11,
		Value: api.AgentsValue{
			Agent:  "main",
			Agents: []api.Agent{{Name: "main", Provider: "openai", Model: "stale-model"}},
		},
	})
	tt := ui.NewTester(a.view, 1120, 760)
	if err := tt.Click("rollback target"); err != nil {
		t.Fatal(err)
	}
	if selected := a.store.Snapshot().History.Selected; selected != 12 {
		t.Fatalf("selected revision = %d, want 12", selected)
	}
	if err := tt.Click("激活 v12"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("确认回滚配置？") || !tt.HasText("running revision v11 保持不变") {
		t.Fatalf("rollback confirmation is missing: %q", tt.Texts())
	}
	if activations.Load() != 0 {
		t.Fatal("rollback activated before confirmation")
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if a.store.Snapshot().History.ConfirmRevision != 0 {
		t.Fatal("rollback confirmation did not close")
	}
	if activations.Load() != 0 {
		t.Fatal("cancel activated the selected revision")
	}

	if err := tt.Click("激活 v12"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("确认激活"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page := a.store.Snapshot().History
		return page.ActiveRevision == 12 && page.RunningRevision == 11 && !page.Busy
	})
	if activations.Load() != 1 || ifMatch != `"13"` {
		t.Fatalf("activation requests = %d, If-Match = %q", activations.Load(), ifMatch)
	}
	if a.store.Snapshot().Agents.Loaded {
		t.Fatal("rollback kept stale Agent content loaded")
	}
	tt.Frame()
	for _, text := range []string{
		"active v12",
		"running v11",
		"待重启",
		"v12 已激活，等待业务服务重启",
	} {
		if !tt.HasText(text) {
			t.Errorf("rollback result has no %q; texts: %q", text, tt.Texts())
		}
	}
}

func TestHistoryActivationFailureShowsServerErrorWithoutChangingActive(t *testing.T) {
	key := bytes.Repeat([]byte{0x72}, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":{"code":"config_version_conflict","message":"If-Match 与 active revision 不一致"}}`)
	}))
	defer server.Close()

	a := historyTestApp(server, key)
	a.store.SetPage(state.PageHistory)
	tt := ui.NewTester(a.view, 1120, 760)
	if err := tt.Click("rollback target"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("激活 v12"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("确认激活"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return a.store.Snapshot().History.Err != ""
	})
	page := a.store.Snapshot().History
	if page.ActiveRevision != 13 || page.RunningRevision != 11 {
		t.Fatalf("failed rollback changed revisions: %+v", page)
	}
	if !strings.Contains(page.Err, "config_version_conflict") {
		t.Fatalf("server error = %q", page.Err)
	}
	tt.Frame()
	if !tt.HasText("发布历史操作失败") || !tt.HasText("config_version_conflict") {
		t.Fatalf("server error is not visible: %q", tt.Texts())
	}
}

func historyTestApp(server *httptest.Server, key []byte) *app {
	a := testApp(api.Overview{}, nil)
	a.newClient = func(context.Context) (*api.Client, error) {
		return api.New(server.URL, key)
	}
	seedHistory(a, api.HistorySnapshot{
		ActiveRevision:  13,
		RunningRevision: 11,
		PendingRestart:  true,
		Revisions: []api.RevisionSummary{
			{
				Revision:  13,
				CreatedAt: time.Date(2026, 11, 30, 6, 30, 0, 0, time.UTC),
				Note:      "current active",
				CreatedBy: "admin-key",
				Active:    true,
			},
			{
				Revision:  12,
				CreatedAt: time.Date(2026, 11, 30, 5, 20, 0, 0, time.UTC),
				Note:      "rollback target",
				CreatedBy: "admin-key",
			},
		},
	})
	return a
}

func seedHistory(a *app, snapshot api.HistorySnapshot) {
	if !a.store.BeginHistoryLoad() {
		panic("history load already in progress")
	}
	a.store.FinishHistory(snapshot, nil)
}
