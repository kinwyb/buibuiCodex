package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/core/adminapi"
	"github.com/kinwyb/buibuiCodex/core/config"
	"github.com/kinwyb/buibuiCodex/internal/db"
)

func TestConfigAdminE2EFromMyGoViewThroughRestart(t *testing.T) {
	workspace := t.TempDir()
	dbPath := filepath.Join(workspace, "buibui.db")
	rootKey := bytes.Repeat([]byte{0x63}, 32)
	authKey, err := config.DeriveAdminAuthKey(rootKey)
	if err != nil {
		t.Fatal(err)
	}

	data := openE2EData(t, dbPath)
	service := newE2EService(t, data, rootKey, workspace)
	initialRevision, err := service.Import(t.Context(), e2eRuntime(workspace, "gpt-5-e2e-old"), "e2e initial")
	if err != nil {
		data.Close()
		t.Fatal(err)
	}
	if _, err := service.Activate(t.Context(), initialRevision, "e2e initial"); err != nil {
		data.Close()
		t.Fatal(err)
	}
	_, baseURL, stopAdmin := startE2EAdmin(t, service, authKey, initialRevision)
	defer func(data *db.Data, stop func()) {
		stop()
		data.Close()
	}(data, stopAdmin)

	a := newApp()
	a.newClient = func(context.Context) (*api.Client, error) {
		return api.New(baseURL, authKey)
	}
	tt := ui.NewTester(a.view, 1120, 900)
	if err := tt.Click("Agent"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return a.store.Snapshot().Agents.Loaded
	})
	tt.Frame()
	if !tt.HasText("gpt-5-e2e-old") {
		t.Fatalf("initial Agent view has no model: %q", tt.Texts())
	}

	if err := tt.Click("Agent 模型"); err != nil {
		t.Fatal(err)
	}
	tt.Command("selectAll")
	tt.Type("gpt-5-e2e-new")
	if err := tt.Click("发布备注"); err != nil {
		t.Fatal(err)
	}
	tt.Type("e2e model change")
	waitFor(t, func() bool {
		draft := a.store.Snapshot().Agents.Draft
		return draft.Model == "gpt-5-e2e-new" && draft.Note == "e2e model change"
	})
	if err := tt.Click("保存候选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page := a.store.Snapshot().Agents
		return page.CandidateRevision != 0 && !page.Busy
	})
	page := a.store.Snapshot().Agents
	candidateRevision := page.CandidateRevision
	if candidateRevision <= initialRevision {
		t.Fatalf("candidate revision = %d", candidateRevision)
	}

	tt.Frame()
	if err := tt.Click("激活候选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page = a.store.Snapshot().Agents
		return page.ActiveRevision == candidateRevision && !page.Busy
	})
	if page.RunningRevision != initialRevision || !page.PendingRestart {
		t.Fatalf("activation state = %+v", page)
	}

	// 重启管理服务：关闭连接与监听，重新打开同一个隔离数据库并走 active 加载路径。
	stopAdmin()
	data.Close()
	data = openE2EData(t, dbPath)
	service = newE2EService(t, data, rootKey, workspace)
	runningRevision, activeRuntime, err := service.LoadActive(t.Context())
	if err != nil {
		data.Close()
		t.Fatal(err)
	}
	if runningRevision != candidateRevision ||
		len(activeRuntime.Agents) != 1 ||
		activeRuntime.Agents[0].Model != "gpt-5-e2e-new" {
		data.Close()
		t.Fatalf("restarted runtime revision=%d agents=%#v", runningRevision, activeRuntime.Agents)
	}
	_, baseURL, stopAdmin = startE2EAdmin(t, service, authKey, runningRevision)
	defer func(data *db.Data, stop func()) {
		stop()
		data.Close()
	}(data, stopAdmin)

	restarted := newApp()
	restarted.newClient = func(context.Context) (*api.Client, error) {
		return api.New(baseURL, authKey)
	}
	restartedView := ui.NewTester(restarted.view, 1120, 900)
	if err := restartedView.Click("Agent"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return restarted.store.Snapshot().Agents.Loaded
	})
	restartedPage := restarted.store.Snapshot().Agents
	if restartedPage.ActiveRevision != restartedPage.RunningRevision ||
		restartedPage.PendingRestart ||
		restartedPage.Draft.Model != "gpt-5-e2e-new" {
		t.Fatalf("restarted Agent page = %+v", restartedPage)
	}
	restartedView.Frame()
	if !restartedView.HasText("active v"+formatRevision(candidateRevision)) ||
		!restartedView.HasText("running v"+formatRevision(candidateRevision)) ||
		!restartedView.HasText("gpt-5-e2e-new") {
		t.Fatalf("restarted view lacks active/running/model state: %q", restartedView.Texts())
	}

	client, err := api.New(baseURL, authKey)
	if err != nil {
		t.Fatal(err)
	}
	beforeInvalid, err := client.LoadRevisions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	draft := restartedPage.Draft
	draft.Provider = "missing-provider"
	restarted.store.UpdateAgentDraft(draft)
	restartedView.Frame()
	if err := restartedView.Click("保存候选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page := restarted.store.Snapshot().Agents
		return page.Err != "" && !page.Busy
	})
	failed := restarted.store.Snapshot().Agents
	if failed.ActiveRevision != candidateRevision ||
		len(failed.FieldErrors) != 1 ||
		failed.FieldErrors[0].Path != "agents[0].provider" {
		t.Fatalf("invalid provider result = %+v", failed)
	}
	restartedView.Frame()
	if !restartedView.HasText("config_invalid") ||
		!restartedView.HasText("agents[0].provider") {
		t.Fatalf("invalid provider field error is not visible: %q", restartedView.Texts())
	}
	afterInvalid, err := client.LoadRevisions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if afterInvalid.ActiveRevision != beforeInvalid.ActiveRevision ||
		len(afterInvalid.Revisions) != len(beforeInvalid.Revisions) {
		t.Fatalf("invalid provider changed releases: before=%+v after=%+v", beforeInvalid, afterInvalid)
	}

	wrongKey := bytes.Repeat([]byte{0x64}, 32)
	wrongClient, err := api.New(baseURL, wrongKey)
	if err != nil {
		t.Fatal(err)
	}
	_, err = wrongClient.LoadRevisions(t.Context())
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) ||
		apiErr.Status != http.StatusUnauthorized ||
		apiErr.Code != "admin_auth_failed" {
		t.Fatalf("wrong-key error = %v", err)
	}
}

func openE2EData(t *testing.T, path string) *db.Data {
	t.Helper()
	storage, err := db.NewSQLiteStorage(path)
	if err != nil {
		t.Fatal(err)
	}
	return db.NewData(storage)
}

func newE2EService(t *testing.T, data *db.Data, rootKey []byte, workspace string) *config.Service {
	t.Helper()
	service, err := config.NewService(data.Config(), rootKey, workspace)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func startE2EAdmin(
	t *testing.T,
	service *config.Service,
	authKey []byte,
	runningRevision uint64,
) (*adminapi.Server, string, func()) {
	t.Helper()
	server, err := adminapi.New(adminapi.Options{
		Address:         "127.0.0.1:0",
		AuthKey:         authKey,
		Config:          service,
		RunningRevision: runningRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := server.Start(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	var stopped bool
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutdownCancel()
		if err := server.Stop(shutdownCtx); err != nil {
			t.Errorf("stop admin API: %v", err)
		}
	}
	return server, "http://" + server.Address(), stop
}

func e2eRuntime(workspace, model string) *config.RuntimeConfig {
	return &config.RuntimeConfig{
		ManagerConfig: config.ManagerConfig{
			Workspace: workspace,
			Provider:  "openai",
			Providers: map[string]*config.ProviderConfig{
				"openai": {
					Provider:     "openai",
					APIKey:       "sk-e2e-secret",
					DefaultModel: model,
				},
			},
			Agents: []*config.AgentConfig{{
				Name:         "main",
				ProviderName: "openai",
				Model:        model,
			}},
		},
	}
}

func formatRevision(revision uint64) string {
	return fmt.Sprint(revision)
}
