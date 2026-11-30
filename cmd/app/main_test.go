package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/api"
	"github.com/kinwyb/buibuiCodex/cmd/app/internal/state"
)

func TestOverviewViewShowsVersionsCountsAndModules(t *testing.T) {
	a := testApp(api.Overview{
		RuntimeLoaded:       true,
		ConfigLoaded:        true,
		ActiveRevision:      42,
		RunningRevision:     41,
		PendingRestart:      true,
		AgentCount:          3,
		ProviderCount:       5,
		MCPCount:            7,
		EnabledChannelCount: 2,
	}, nil)
	tt := ui.NewTester(a.view, 1120, 760)

	for _, text := range []string{
		"概览", "Agent", "Provider", "MCP", "Channel", "运行参数", "发布历史",
		"active v42", "running v41", "待重启", "配置已激活，等待业务服务重启",
		"Agent: 3 agent-count", "Provider: 5 provider-count", "MCP: 7 mcp-count",
		"已启用 Channel: 2 channel-count",
	} {
		if !tt.HasText(text) {
			t.Errorf("view has no %q; texts: %q", text, tt.Texts())
		}
	}
}

func TestOverviewViewHidesRestartWarningWhenSynchronized(t *testing.T) {
	a := testApp(api.Overview{
		RuntimeLoaded:       true,
		ConfigLoaded:        true,
		ActiveRevision:      18,
		RunningRevision:     18,
		PendingRestart:      false,
		AgentCount:          1,
		ProviderCount:       1,
		MCPCount:            0,
		EnabledChannelCount: 0,
	}, nil)
	tt := ui.NewTester(a.view, 960, 620)

	if tt.HasText("配置已激活，等待业务服务重启") {
		t.Fatalf("restart warning is visible: %q", tt.Texts())
	}
	if !tt.HasText("已同步") {
		t.Fatalf("synchronized status is missing: %q", tt.Texts())
	}
}

func TestOverviewViewDerivesPendingRestartFromRevisions(t *testing.T) {
	a := testApp(api.Overview{
		RuntimeLoaded:       true,
		ConfigLoaded:        true,
		ActiveRevision:      9,
		RunningRevision:     8,
		PendingRestart:      false,
		AgentCount:          1,
		ProviderCount:       1,
		MCPCount:            0,
		EnabledChannelCount: 0,
	}, nil)
	tt := ui.NewTester(a.view, 900, 600)
	if !tt.HasText("配置已激活，等待业务服务重启") {
		t.Fatalf("restart warning is missing: %q", tt.Texts())
	}
}

func TestSidebarSwitchesAllSevenModules(t *testing.T) {
	a := testApp(api.Overview{RuntimeLoaded: true, ConfigLoaded: true}, nil)
	tt := ui.NewTester(a.view, 900, 600)

	for _, ttCase := range []struct {
		label string
		page  state.Page
	}{
		{"Agent", state.PageAgents},
		{"Provider", state.PageProviders},
		{"MCP", state.PageMCP},
		{"Channel", state.PageChannels},
		{"运行参数", state.PageRuntime},
		{"发布历史", state.PageHistory},
		{"概览", state.PageOverview},
	} {
		if err := tt.Click(ttCase.label); err != nil {
			t.Fatalf("click %s: %v", ttCase.label, err)
		}
		if got := a.store.Snapshot().Page; got != ttCase.page {
			t.Fatalf("click %s chose %q, want %q", ttCase.label, got, ttCase.page)
		}
	}
}

func TestAgentViewShowsListOptionsAndDefaultState(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedAgents(a, api.AgentsSnapshot{
		ActiveRevision:  12,
		RunningRevision: 12,
		Value: api.AgentsValue{
			Agent: "main",
			Agents: []api.Agent{
				{
					Name:         "main",
					Provider:     "openai",
					Model:        "gpt-5",
					MCP:          []string{"tools", "search"},
					EnableMemory: true,
				},
				{
					Name:     "review",
					Provider: "anthropic",
					Model:    "claude-sonnet",
				},
			},
		},
		Providers: []string{"anthropic", "openai"},
		MCP:       []string{"search", "tools"},
	})
	a.store.SetPage(state.PageAgents)
	tt := ui.NewTester(a.view, 1120, 760)

	for _, text := range []string{
		"Agent 配置", "Agent 列表", "main", "默认", "openai", "gpt-5",
		"review", "anthropic", "claude-sonnet", "全部", "编辑 main", "MCP", "保存候选",
	} {
		if !tt.HasText(text) {
			t.Errorf("view has no %q; texts: %q", text, tt.Texts())
		}
	}
	a.store.SelectAgent("review")
	tt.Frame()
	if !tt.HasText("使用全部已启用 MCP") {
		t.Fatalf("inherit-all MCP state is missing: %q", tt.Texts())
	}
}

func TestAgentViewShowsDraftCandidateAndRestartStates(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedAgents(a, api.AgentsSnapshot{
		ActiveRevision:  12,
		RunningRevision: 11,
		Value: api.AgentsValue{
			Agent: "main",
			Agents: []api.Agent{{
				Name:         "main",
				Provider:     "openai",
				Model:        "gpt-5",
				EnableMemory: true,
			}},
		},
		Providers: []string{"openai"},
	})
	a.store.SetPage(state.PageAgents)
	a.store.UpdateAgentDraft(state.AgentDraft{
		OriginalName: "main",
		Name:         "main",
		Provider:     "openai",
		Model:        "gpt-5-mini",
		EnableMemory: true,
		IsDefault:    true,
		Note:         "change model",
	})
	tt := ui.NewTester(a.view, 1120, 760)
	if !tt.HasText("未保存") {
		t.Fatalf("draft state is missing: %q", tt.Texts())
	}

	if !a.store.BeginAgentAction() {
		t.Fatal("could not begin save")
	}
	a.store.FinishAgentSave(api.ModuleSaveResult{
		Revision:        13,
		ActiveRevision:  12,
		RunningRevision: 11,
		PendingRestart:  true,
	}, api.AgentsValue{
		Agent: "main",
		Agents: []api.Agent{{
			Name:         "main",
			Provider:     "openai",
			Model:        "gpt-5-mini",
			EnableMemory: true,
		}},
	})
	tt.Frame()
	for _, text := range []string{"候选 v13", "待激活", "active v12", "running v11", "待重启"} {
		if !tt.HasText(text) {
			t.Errorf("candidate state has no %q; texts: %q", text, tt.Texts())
		}
	}
}

func TestAgentViewShowsConfigInvalidFieldPath(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedAgents(a, api.AgentsSnapshot{
		ActiveRevision:  12,
		RunningRevision: 12,
		Value: api.AgentsValue{
			Agent:  "main",
			Agents: []api.Agent{{Name: "main", Provider: "openai", Model: "gpt-5"}},
		},
	})
	a.store.SetPage(state.PageAgents)
	a.store.BeginAgentAction()
	a.store.FailAgentAction(&api.APIError{
		Status:  http.StatusUnprocessableEntity,
		Code:    "config_invalid",
		Message: "配置校验失败",
		Fields: []api.ErrorField{{
			Path:    "agents[0].provider",
			Message: `provider "missing" is not defined`,
		}},
	})
	tt := ui.NewTester(a.view, 1120, 760)
	if !tt.HasText("config_invalid") || !tt.HasText(`agents[0].provider: provider "missing" is not defined`) {
		t.Fatalf("field error is missing: %q", tt.Texts())
	}
}

func TestAgentDraftMustBeSavedOrDiscardedBeforeSwitching(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedAgents(a, api.AgentsSnapshot{
		ActiveRevision:  12,
		RunningRevision: 12,
		Value: api.AgentsValue{
			Agent: "main",
			Agents: []api.Agent{
				{Name: "main", Provider: "openai", Model: "gpt-5"},
				{Name: "review", Provider: "anthropic", Model: "claude"},
			},
		},
	})
	a.store.SetPage(state.PageAgents)
	a.store.UpdateAgentDraft(state.AgentDraft{
		OriginalName: "main",
		Name:         "main",
		Provider:     "openai",
		Model:        "gpt-5-mini",
		IsDefault:    true,
	})
	tt := ui.NewTester(a.view, 1120, 760)
	if !tt.HasText("放弃修改") {
		t.Fatalf("discard action is missing: %q", tt.Texts())
	}
	_ = tt.Click("新增 Agent")
	if a.store.Snapshot().Agents.Draft.New {
		t.Fatal("new agent replaced a dirty draft")
	}
	if err := tt.Click("放弃修改"); err != nil {
		t.Fatal(err)
	}
	page := a.store.Snapshot().Agents
	if page.Dirty || page.Draft.Model != "gpt-5" {
		t.Fatalf("draft was not restored: %+v", page.Draft)
	}
}

func TestAgentViewKeepsInspectorVisibleAtMinimumWindow(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedAgents(a, api.AgentsSnapshot{
		ActiveRevision:  12,
		RunningRevision: 12,
		Value: api.AgentsValue{
			Agent:  "main",
			Agents: []api.Agent{{Name: "main", Provider: "openai", Model: "gpt-5"}},
		},
	})
	a.store.SetPage(state.PageAgents)
	tt := ui.NewTester(a.view, 760, 520)
	tt.Frame()
	rect, ok := tt.Find("编辑 main")
	if !ok || rect.W <= 0 || rect.H <= 0 {
		t.Fatalf("inspector is not visible at minimum window: %+v, found=%v", rect, ok)
	}
}

func TestAgentViewAddsNewAgentAndPublishesCandidate(t *testing.T) {
	key := bytes.Repeat([]byte{0x61}, 32)
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/admin/v1/config/agents":
			if got := r.Header.Get("If-Match"); got != `"12"` {
				t.Errorf("If-Match = %q", got)
			}
			var body struct {
				Value api.AgentsValue `json:"value"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode agents body: %v", err)
			}
			if len(body.Value.Agents) != 2 ||
				body.Value.Agents[0].MCPProvider["tools"] == nil {
				t.Errorf("agents body lost mcp_provider: %#v", body.Value)
			}
			io.WriteString(w, `{"data":{"revision":13,"activeRevision":12,"runningRevision":11,"pendingRestart":true}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/admin/v1/config/revisions/13/activate":
			io.WriteString(w, `{"data":{"activeRevision":13,"runningRevision":11,"pendingRestart":true,"applyMode":"restart"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	a := testApp(api.Overview{}, nil)
	a.newClient = func(context.Context) (*api.Client, error) {
		return api.New(server.URL, key)
	}
	seedAgents(a, api.AgentsSnapshot{
		ActiveRevision:  12,
		RunningRevision: 11,
		Value: api.AgentsValue{
			Agent: "main",
			Agents: []api.Agent{{
				Name:         "main",
				Provider:     "openai",
				Model:        "gpt-5",
				MCPProvider:  map[string]json.RawMessage{"tools": json.RawMessage(`{"auth":"***"}`)},
				EnableMemory: true,
			}},
		},
		Providers: []string{"openai"},
	})
	a.store.SetPage(state.PageAgents)
	tt := ui.NewTester(a.view, 1120, 760)

	if err := tt.Click("新增 Agent"); err != nil {
		t.Fatal(err)
	}
	if draft := a.store.Snapshot().Agents.Draft; !draft.New {
		t.Fatalf("new agent draft = %+v", draft)
	}

	a.store.UpdateAgentDraft(state.AgentDraft{
		New:          true,
		Name:         "helper",
		Provider:     "openai",
		Model:        "gpt-5-mini",
		EnableMemory: true,
		Note:         "add helper",
	})
	tt.Frame()
	if err := tt.Click("保存候选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return a.store.Snapshot().Agents.CandidateRevision == 13
	})
	tt.Frame()
	if err := tt.Click("激活候选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		page := a.store.Snapshot().Agents
		return page.ActiveRevision == 13 && page.CandidateRevision == 0
	})
	tt.Frame()
	for _, text := range []string{"active v13", "running v11", "待重启", "配置已激活，等待业务服务重启"} {
		if !tt.HasText(text) {
			t.Errorf("activation state has no %q; texts: %q", text, tt.Texts())
		}
	}
}

func TestAgentLoadIsRejectedWhileActionIsBusy(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedAgents(a, api.AgentsSnapshot{
		ActiveRevision:  12,
		RunningRevision: 12,
		Value:           api.AgentsValue{Agent: "main", Agents: []api.Agent{{Name: "main"}}},
	})
	if !a.store.BeginAgentAction() {
		t.Fatal("could not begin action")
	}
	if a.store.BeginAgentsLoad() {
		t.Fatal("agent load started while save or activation was in flight")
	}
}

func TestAgentViewCanRetryFailedInitialLoad(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	a.store.BeginAgentsLoad()
	a.store.FinishAgents(api.AgentsSnapshot{}, errors.New("initial load failed"))
	a.store.SetPage(state.PageAgents)
	started := make(chan struct{})
	release := make(chan struct{})
	a.newClient = func(context.Context) (*api.Client, error) {
		close(started)
		<-release
		return nil, errors.New("retry failed")
	}
	tt := ui.NewTester(a.view, 1120, 760)
	if err := tt.Click("重新读取"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("retry did not start")
	}
	if !a.store.Snapshot().Agents.Loading {
		t.Fatal("retry did not enter loading state")
	}
	close(release)
	waitFor(t, func() bool {
		return !a.store.Snapshot().Agents.Loading
	})
}

func TestViewRendersLoadErrorAndRetry(t *testing.T) {
	a := testApp(api.Overview{}, errors.New("读取运行状态: 连接被拒绝"))
	tt := ui.NewTester(a.view, 760, 520)

	if !tt.HasText("读取配置失败") || !tt.HasText("连接被拒绝") {
		t.Fatalf("error state is missing: %q", tt.Texts())
	}
	if !tt.HasText("重试") {
		t.Fatalf("retry action is missing: %q", tt.Texts())
	}
}

func TestViewRendersLoadingState(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	a.store.BeginLoad()
	tt := ui.NewTester(a.view, 760, 520)
	if !tt.HasText("正在读取配置与运行状态") {
		t.Fatalf("loading state is missing: %q", tt.Texts())
	}
}

func TestReadClientConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, adminClientFile)
	key := bytes.Repeat([]byte{0x51}, 32)
	content := `{"base_url":"https://admin.example.com","admin_auth_key":"` +
		base64.StdEncoding.EncodeToString(key) + `"}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readClient(path); err != nil {
		t.Fatalf("readClient: %v", err)
	}
}

func TestReadClientConfigRejectsBadKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), adminClientFile)
	if err := os.WriteFile(path, []byte(`{"base_url":"https://admin.example.com","admin_auth_key":"not-base64"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readClient(path); err == nil {
		t.Fatal("readClient accepted an invalid key")
	}
}

func testApp(overview api.Overview, err error) *app {
	a := newApp()
	a.store.Finish(overview, err)
	return a
}

func seedAgents(a *app, snapshot api.AgentsSnapshot) {
	if !a.store.BeginAgentsLoad() {
		panic("agent load already in progress")
	}
	a.store.FinishAgents(snapshot, nil)
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met before timeout")
}
