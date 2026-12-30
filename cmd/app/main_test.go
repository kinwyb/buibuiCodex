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
	"strings"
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

func TestSidebarSwitchesAllModules(t *testing.T) {
	a := testApp(api.Overview{RuntimeLoaded: true, ConfigLoaded: true}, nil)
	tt := ui.NewTester(a.view, 900, 600)

	for _, ttCase := range []struct {
		label string
		page  state.Page
	}{
		{"Agent", state.PageAgents},
		{"Provider", state.PageProviders},
		{"MCP", state.PageMCP},
		{"用户映射", state.PageMappings},
		{"Channel", state.PageChannels},
		{"定时任务", state.PageTasks},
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

func TestTasksViewShowsListAndEditor(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedTasks(a, api.TasksSnapshot{
		Tasks: []api.Task{{
			ID:          "task-1",
			Name:        "每日报表",
			Description: "每天生成经营日报",
			Enabled:     true,
			Cron:        "0 0 9 * * *",
			SessionID:   "session-1",
			Content:     "生成经营日报",
			NextRun:     time.Now().Add(time.Hour),
			Session: &api.TaskSession{
				SessionID: "session-1",
				Channel:   "wxcom",
				AccountID: "acc-1",
				ChatID:    "chat-1",
				UserID:    "user-1",
			},
		}},
		Channels: []string{"wxcom", "telegram"},
	})
	a.store.SetPage(state.PageTasks)
	tt := ui.NewTester(a.view, 1120, 760)

	for _, text := range []string{
		"定时任务", "任务列表", "每日报表", "0 0 9 * * *", "来源", "wxcom / user-1",
		"编辑 每日报表", "用户", "查询会话", "会话 ID", "来源信息", "渠道：wxcom · 账号：acc-1", "session-1 · wxcom · chat-1 · user-1",
	} {
		if !tt.HasText(text) {
			t.Errorf("view has no %q; texts: %q", text, tt.Texts())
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

func TestProviderViewShowsSecretStatusAndPublishesUpdates(t *testing.T) {
	key := bytes.Repeat([]byte{0x62}, 32)
	var saveBody struct {
		Value        api.ProvidersValue `json:"value"`
		Secrets      map[string]string  `json:"secrets"`
		ClearSecrets []string           `json:"clear_secrets"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/admin/v1/config/providers":
			if err := json.NewDecoder(r.Body).Decode(&saveBody); err != nil {
				t.Errorf("decode provider body: %v", err)
			}
			io.WriteString(w, `{"data":{"revision":8,"activeRevision":7,"runningRevision":7,"pendingRestart":false}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/admin/v1/config/revisions/8/activate":
			io.WriteString(w, `{"data":{"activeRevision":8,"runningRevision":7,"pendingRestart":true,"applyMode":"restart"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	a := testApp(api.Overview{}, nil)
	a.newClient = func(context.Context) (*api.Client, error) {
		return api.New(server.URL, key)
	}
	seedProviders(a, api.ProvidersSnapshot{
		ActiveRevision:  7,
		RunningRevision: 7,
		Value: api.ProvidersValue{
			Provider: "openai",
			Providers: map[string]api.Provider{
				"openai":    {Provider: "openai", APIBaseURL: "https://api.openai.com/v1", DefaultModel: "gpt-5"},
				"anthropic": {Provider: "anthropic", DefaultModel: "claude-sonnet"},
			},
		},
		ConfiguredSecrets: []string{"providers.openai.api_key"},
	})
	a.store.SetPage(state.PageProviders)
	tt := ui.NewTester(a.view, 1120, 760)
	for _, text := range []string{
		"Provider 配置", "openai", "anthropic", "https://api.openai.com/v1",
		"gpt-5", "已配置", "未配置", "编辑 openai",
	} {
		if !tt.HasText(text) {
			t.Errorf("view has no %q; texts: %q", text, tt.Texts())
		}
	}

	a.store.UpdateProviderDraft(state.ProviderDraft{
		OriginalName:     "openai",
		Name:             "openai",
		Kind:             "openai",
		APIBaseURL:       "https://api.openai.com/v1",
		DefaultModel:     "gpt-5",
		APIKey:           "sk-new",
		APIKeyConfigured: true,
		IsDefault:        true,
	})
	tt.Frame()
	if err := tt.Click("保存候选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return a.store.Snapshot().Providers.CandidateRevision == 8
	})
	if saveBody.Secrets["providers.openai.api_key"] != "sk-new" || len(saveBody.ClearSecrets) != 0 {
		t.Fatalf("provider secret body = %+v", saveBody)
	}
	tt.Frame()
	if err := tt.Click("激活候选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return a.store.Snapshot().Providers.ActiveRevision == 8
	})
}

func TestProviderValueSupportsClearingSecret(t *testing.T) {
	page := state.ProviderPage{
		DefaultProvider: "openai",
		Items: []state.ProviderItem{{
			Name:             "openai",
			Value:            api.Provider{Provider: "openai", DefaultModel: "gpt-5"},
			SecretConfigured: true,
		}},
	}
	value, secrets, clearSecrets, configured := providersValue(page, state.ProviderDraft{
		OriginalName:     "openai",
		Name:             "openai",
		Kind:             "openai",
		DefaultModel:     "gpt-5",
		APIKeyConfigured: true,
		ClearAPIKey:      true,
		IsDefault:        true,
	})
	if value.Provider != "openai" || len(secrets) != 0 ||
		len(clearSecrets) != 1 || clearSecrets[0] != "providers.openai.api_key" || configured {
		t.Fatalf("value=%+v secrets=%+v clear=%q configured=%v", value, secrets, clearSecrets, configured)
	}
}

func TestProviderRejectsDuplicateNameWithoutOverwriting(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedProviders(a, api.ProvidersSnapshot{
		ActiveRevision:  7,
		RunningRevision: 7,
		Value: api.ProvidersValue{
			Provider:  "openai",
			Providers: map[string]api.Provider{"openai": {Provider: "openai", DefaultModel: "gpt-5"}},
		},
	})
	a.store.SetPage(state.PageProviders)
	a.store.UpdateProviderDraft(state.ProviderDraft{
		New:          true,
		Name:         "openai",
		Kind:         "openai",
		DefaultModel: "gpt-5",
	})
	tt := ui.NewTester(a.view, 1120, 760)
	if err := tt.Click("保存候选"); err != nil {
		t.Fatal(err)
	}
	page := a.store.Snapshot().Providers
	if !strings.Contains(page.Err, "config_invalid") ||
		len(page.FieldErrors) != 1 ||
		page.FieldErrors[0].Message != "Provider 名称已存在" {
		t.Fatalf("duplicate provider error = %+v", page)
	}
}

func TestProviderAndMCPViewsFitMinimumWindow(t *testing.T) {
	provider := testApp(api.Overview{}, nil)
	seedProviders(provider, api.ProvidersSnapshot{
		ActiveRevision:  7,
		RunningRevision: 7,
		Value: api.ProvidersValue{
			Provider:  "openai",
			Providers: map[string]api.Provider{"openai": {Provider: "openai", DefaultModel: "gpt-5"}},
		},
	})
	provider.store.SetPage(state.PageProviders)
	tt := ui.NewTester(provider.view, 760, 520)
	tt.Frame()
	rect, ok := tt.Find("编辑 openai")
	if !ok || rect.W <= 0 || rect.H <= 0 {
		t.Fatalf("provider inspector is not visible at minimum window: %+v, found=%v", rect, ok)
	}

	mcp := testApp(api.Overview{}, nil)
	seedMCP(mcp, api.MCPSnapshot{
		ActiveRevision:  9,
		RunningRevision: 9,
		Value: api.MCPValue{MCP: []api.MCPServer{{
			Name: "tools", Enabled: true, Command: "npx",
		}}},
	})
	mcp.store.SetPage(state.PageMCP)
	tt = ui.NewTester(mcp.view, 760, 520)
	tt.Frame()
	rect, ok = tt.Find("编辑 tools")
	if !ok || rect.W <= 0 || rect.H <= 0 {
		t.Fatalf("MCP inspector is not visible at minimum window: %+v, found=%v", rect, ok)
	}
}

func TestMCPViewShowsBothModesAndSecretState(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedMCP(a, api.MCPSnapshot{
		ActiveRevision:  9,
		RunningRevision: 9,
		Value: api.MCPValue{MCP: []api.MCPServer{
			{
				Name:    "tools",
				Enabled: true,
				Command: "npx",
				Args:    []string{"-y", "tools"},
				Env:     map[string]string{"TOKEN": "[REDACTED]"},
				Auth:    "[REDACTED]",
			},
			{
				Name:    "web",
				Enabled: true,
				URL:     "https://mcp.example.com",
				Headers: map[string]string{"Authorization": "[REDACTED]"},
			},
		}},
		ConfiguredSecrets: []string{
			"mcp.tools.auth",
			"mcp.tools.env.TOKEN",
			"mcp.web.http_headers.Authorization",
		},
	})
	a.store.SetPage(state.PageMCP)
	tt := ui.NewTester(a.view, 1120, 760)
	for _, text := range []string{
		"MCP 配置", "tools", "stdio", "启用", "npx", "web", "HTTP",
		"https://mcp.example.com", "编辑 tools", "已配置",
	} {
		if !tt.HasText(text) {
			t.Errorf("view has no %q; texts: %q", text, tt.Texts())
		}
	}
	if env := a.store.Snapshot().MCP.Draft.Env; len(env) != 1 || env[0].Key != "TOKEN" {
		t.Fatalf("stdio env keys = %+v", env)
	}
	a.store.SelectMCP("web")
	tt.Frame()
	for _, text := range []string{"编辑 web", "URL", "Headers", "添加 Header"} {
		if !tt.HasText(text) {
			t.Errorf("HTTP inspector has no %q; texts: %q", text, tt.Texts())
		}
	}
	if headers := a.store.Snapshot().MCP.Draft.Headers; len(headers) != 1 || headers[0].Key != "Authorization" {
		t.Fatalf("HTTP header keys = %+v", headers)
	}
}

func TestMCPValueWritesSecretsAndSupportsDeleteErrors(t *testing.T) {
	page := state.MCPPage{
		Items: []state.MCPItem{{
			Config: api.MCPServer{
				Name:    "tools",
				Enabled: true,
				Command: "npx",
				Env:     map[string]string{"TOKEN": ""},
			},
			AuthConfigured: true,
		}},
		ConfiguredSecrets: map[string]bool{
			"mcp.tools.auth":      true,
			"mcp.tools.env.TOKEN": true,
		},
	}
	value, secrets, clearSecrets := mcpValue(page, state.MCPDraft{
		OriginalName:   "tools",
		Name:           "tools",
		Mode:           "stdio",
		Enabled:        true,
		Command:        "npx",
		Args:           "-y\ntools",
		Env:            []state.KeyValueDraft{{Key: "TOKEN"}, {Key: "API_KEY", Value: "secret-value"}},
		Auth:           "auth-value",
		AuthConfigured: true,
	})
	if len(value.MCP) != 1 ||
		value.MCP[0].Command != "npx" ||
		len(value.MCP[0].Args) != 2 ||
		secrets["mcp.tools.auth"] != "auth-value" ||
		secrets["mcp.tools.env.API_KEY"] != "secret-value" ||
		len(clearSecrets) != 0 {
		t.Fatalf("value=%+v secrets=%+v clear=%q", value, secrets, clearSecrets)
	}

	_, _, clearSecrets = mcpValue(page, state.MCPDraft{
		OriginalName: "tools",
		Name:         "tools",
		Mode:         "stdio",
		Enabled:      true,
		Command:      "npx",
	})
	if len(clearSecrets) != 1 || clearSecrets[0] != "mcp.tools.env.TOKEN" {
		t.Fatalf("deleted env clear paths = %q", clearSecrets)
	}

	a := testApp(api.Overview{}, nil)
	seedMCP(a, api.MCPSnapshot{
		ActiveRevision:  9,
		RunningRevision: 9,
		Value:           api.MCPValue{MCP: []api.MCPServer{{Name: "tools", Enabled: true}}},
	})
	a.store.SetPage(state.PageMCP)
	a.store.BeginMCPAction()
	a.store.FailMCPAction(&api.APIError{
		Status:  http.StatusUnprocessableEntity,
		Code:    "config_invalid",
		Message: "配置校验失败",
		Fields: []api.ErrorField{{
			Path:    "agents[0].mcp[0]",
			Message: `MCP "tools" is not defined`,
		}},
	})
	tt := ui.NewTester(a.view, 1120, 760)
	if !tt.HasText("config_invalid") || !tt.HasText(`agents[0].mcp[0]: MCP "tools" is not defined`) {
		t.Fatalf("MCP reference error is missing: %q", tt.Texts())
	}
}

func TestMCPValueSupportsHTTPHeaders(t *testing.T) {
	page := state.MCPPage{}
	value, secrets, clearSecrets := mcpValue(page, state.MCPDraft{
		New:     true,
		Name:    "web",
		Mode:    "http",
		Enabled: true,
		URL:     "https://mcp.example.com",
		Headers: []state.KeyValueDraft{{Key: "Authorization", Value: "Bearer token"}},
	})
	if len(value.MCP) != 1 ||
		value.MCP[0].URL != "https://mcp.example.com" ||
		value.MCP[0].Headers["Authorization"] != "" ||
		secrets["mcp.web.http_headers.Authorization"] != "Bearer token" ||
		len(clearSecrets) != 0 {
		t.Fatalf("value=%+v secrets=%+v clear=%q", value, secrets, clearSecrets)
	}
}

func TestMappingViewShowsUnifiedUserMappings(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedMappings(a, api.UserMappingsSnapshot{
		ActiveRevision:  30,
		RunningRevision: 29,
		Value: api.UserMappingsValue{Mappings: []api.UserMapping{
			{
				Type:   "mcp",
				Scope:  "mcp_server",
				Source: "ext-mcp-user",
				Target: "web-mcp-user",
			},
			{
				Type:   "digital_twin",
				Scope:  "main-bot",
				Source: "wx-user",
				Target: "web-user",
			},
		}},
		AccountOptions: []string{"main-bot", "review-bot"},
	})
	a.store.SetPage(state.PageMappings)
	tt := ui.NewTester(a.view, 1120, 760)

	for _, text := range []string{
		"用户映射", "映射列表", "MCP", "数字分身", "MCP Server",
		"ext-mcp-user", "web-mcp-user", "main-bot", "wx-user", "web-user",
		"编辑用户映射", "保存候选",
	} {
		if !tt.HasText(text) {
			t.Errorf("view has no %q; texts: %q", text, tt.Texts())
		}
	}
	a.store.SelectMapping(1)
	tt.Frame()
	draft := a.store.Snapshot().Mappings.Draft
	draft.Target = "web-user-new"
	a.store.UpdateMappingDraft(draft)
	if !a.store.Snapshot().Mappings.Dirty {
		t.Fatal("mapping edit did not mark page dirty")
	}
}

func TestMappingSavePublishesUnifiedValue(t *testing.T) {
	key := bytes.Repeat([]byte{0x73}, 32)
	var saved api.UserMappingsValue
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/admin/v1/config/mappings" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Value api.UserMappingsValue `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode mapping body: %v", err)
		}
		saved = body.Value
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"data":{"revision":31,"activeRevision":30,"runningRevision":29,"pendingRestart":true}}`)
	}))
	defer server.Close()

	a := testApp(api.Overview{}, nil)
	a.newClient = func(context.Context) (*api.Client, error) {
		return api.New(server.URL, key)
	}
	seedMappings(a, api.UserMappingsSnapshot{
		ActiveRevision:  30,
		RunningRevision: 29,
		Value: api.UserMappingsValue{Mappings: []api.UserMapping{{
			Type:   "digital_twin",
			Scope:  "main-bot",
			Source: "wx-user",
			Target: "web-user",
		}}},
		AccountOptions: []string{"main-bot"},
	})
	a.store.SetPage(state.PageMappings)
	tt := ui.NewTester(a.view, 1120, 760)
	a.store.SelectMapping(0)
	draft := a.store.Snapshot().Mappings.Draft
	draft.Target = "web-user-new"
	a.store.UpdateMappingDraft(draft)
	tt.Frame()
	if err := tt.Click("保存候选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return a.store.Snapshot().Mappings.CandidateRevision == 31
	})
	if len(saved.Mappings) != 1 ||
		saved.Mappings[0].Type != "digital_twin" ||
		saved.Mappings[0].Scope != "main-bot" ||
		saved.Mappings[0].Target != "web-user-new" {
		t.Fatalf("saved mappings = %+v", saved)
	}
}

func TestMappingViewFitsMinimumWindow(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedMappings(a, api.UserMappingsSnapshot{
		ActiveRevision:  30,
		RunningRevision: 30,
		Value: api.UserMappingsValue{Mappings: []api.UserMapping{{
			Type:   "digital_twin",
			Scope:  "main-bot",
			Source: "wx-user",
			Target: "web-user",
		}}},
		AccountOptions: []string{"main-bot"},
	})
	a.store.SetPage(state.PageMappings)
	tt := ui.NewTester(a.view, 760, 520)
	for _, text := range []string{"编辑用户映射"} {
		rect, ok := tt.Find(text)
		if !ok || rect.W <= 0 || rect.H <= 0 {
			t.Fatalf("%q is not visible at minimum window: %+v, found=%v", text, rect, ok)
		}
	}
}

func TestMCPViewSavesStdioEnvSecret(t *testing.T) {
	key := bytes.Repeat([]byte{0x63}, 32)
	var saveBody struct {
		Value   api.MCPValue      `json:"value"`
		Secrets map[string]string `json:"secrets"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPut && r.URL.Path == "/admin/v1/config/mcp" {
			if err := json.NewDecoder(r.Body).Decode(&saveBody); err != nil {
				t.Errorf("decode MCP body: %v", err)
			}
			io.WriteString(w, `{"data":{"revision":10,"activeRevision":9,"runningRevision":9,"pendingRestart":false}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	a := testApp(api.Overview{}, nil)
	a.newClient = func(context.Context) (*api.Client, error) {
		return api.New(server.URL, key)
	}
	seedMCP(a, api.MCPSnapshot{
		ActiveRevision:  9,
		RunningRevision: 9,
		Value: api.MCPValue{MCP: []api.MCPServer{{
			Name:    "tools",
			Enabled: true,
			Command: "npx",
			Env:     map[string]string{"TOKEN": ""},
		}}},
		ConfiguredSecrets: []string{"mcp.tools.env.TOKEN"},
	})
	a.store.SetPage(state.PageMCP)
	tt := ui.NewTester(a.view, 1120, 1100)
	a.store.UpdateMCPDraft(state.MCPDraft{
		OriginalName: "tools",
		Name:         "tools",
		Mode:         "stdio",
		Enabled:      true,
		Command:      "npx",
		Args:         "-y\ntools",
		Env: []state.KeyValueDraft{
			{Key: "TOKEN"},
			{Key: "API_KEY", Value: "new-secret"},
		},
	})
	tt.Frame()
	if err := tt.Click("保存候选"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && a.store.Snapshot().MCP.CandidateRevision != 10 {
		time.Sleep(10 * time.Millisecond)
	}
	if page := a.store.Snapshot().MCP; page.CandidateRevision != 10 {
		t.Fatalf("candidate was not saved: %+v", page)
	}
	if saveBody.Secrets["mcp.tools.env.API_KEY"] != "new-secret" ||
		saveBody.Value.MCP[0].Env["API_KEY"] != "" ||
		saveBody.Value.MCP[0].Command != "npx" {
		t.Fatalf("MCP save body = %+v", saveBody)
	}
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

func TestConnectionSettingsSavesAddressAndKeepsExistingKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, adminClientFile)
	key := bytes.Repeat([]byte{0x52}, 32)
	encodedKey := base64.StdEncoding.EncodeToString(key)
	initial := `{"base_url":"http://127.0.0.1:9091","admin_auth_key":"` + encodedKey + `"}`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	a := testApp(api.Overview{}, errors.New("management API unavailable"))
	a.clientPath = func() (string, error) { return path, nil }
	a.load = func(context.Context) (api.Overview, error) { return api.Overview{}, nil }
	tt := ui.NewTester(a.view, 760, 680)

	if !tt.HasText("连接设置") {
		t.Fatalf("connection settings entry is missing: %q", tt.Texts())
	}
	if err := tt.Click("连接设置"); err != nil {
		t.Fatal(err)
	}
	if !a.settingsOpen || !a.settingsHasKey || a.settingsAuthKey != "" {
		t.Fatalf("settings did not load existing key state: %+v", a)
	}
	for _, text := range []string{"REST 服务端地址", "认证密钥", "已保存认证密钥", path} {
		if !tt.HasText(text) {
			t.Errorf("settings dialog has no %q; texts: %q", text, tt.Texts())
		}
	}

	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("https://admin.example.com")
	if err := tt.Click("保存修改"); err != nil {
		t.Fatal(err)
	}
	if a.settingsOpen || a.settingsErr != "" {
		t.Fatalf("settings did not close after save: open=%v err=%q", a.settingsOpen, a.settingsErr)
	}

	cfg, err := readClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseURL != "https://admin.example.com" {
		t.Fatalf("base_url = %q", cfg.BaseURL)
	}
	if cfg.AdminAuthKey != encodedKey {
		t.Fatalf("admin_auth_key changed: %q", cfg.AdminAuthKey)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("config mode = %o, want 600", got)
	}
}

func TestConnectionSettingsRejectsInvalidAddressAndMissingKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), adminClientFile)
	a := testApp(api.Overview{}, nil)
	a.clientPath = func() (string, error) { return path, nil }
	a.openConnectionSettings()
	if a.settingsBaseURL != defaultAdminBaseURL {
		t.Fatalf("default base URL = %q", a.settingsBaseURL)
	}

	a.settingsBaseURL = "ftp://admin.example.com"
	a.settingsAuthKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x53}, 32))
	a.saveConnectionSettings()
	if !a.settingsOpen || !strings.Contains(a.settingsErr, "http") {
		t.Fatalf("invalid address was accepted: open=%v err=%q", a.settingsOpen, a.settingsErr)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("invalid settings wrote a file: %v", err)
	}

	a.settingsBaseURL = defaultAdminBaseURL
	a.settingsAuthKey = ""
	a.settingsHasKey = false
	a.saveConnectionSettings()
	if !strings.Contains(a.settingsErr, "认证密钥") {
		t.Fatalf("missing key error = %q", a.settingsErr)
	}
}

func TestChannelViewShowsTabsWxComAccountsAndSecrets(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value: api.ChannelsValue{Channels: api.Channels{
			WxCom: api.WxComChannel{
				Enabled: true,
				Accounts: map[string]api.WxComAccount{
					"main-bot": {
						Enabled:      true,
						BotID:        "bot-100",
						Secret:       "[REDACTED]",
						AllowedIDs:   []string{"user-1"},
						DefaultAgent: "main",
						DigitalTwin:  &api.DigitalTwin{Enabled: true, FixedUser: "employee-1"},
					},
				},
			},
		}},
		ConfiguredSecrets: []string{"channels.wxcom.accounts.main-bot.secret"},
		AgentOptions:      []string{"main", "review"},
		ChannelOptions:    []string{"wxcom", "wxcom:main-bot"},
	})
	a.store.SetPage(state.PageChannels)
	tt := ui.NewTester(a.view, 1120, 760)
	for _, text := range []string{
		"Channel 配置", "企业微信", "飞书", "Telegram", "WhatsApp", "CLI", "会话绑定",
		"企业微信账号", "main-bot", "bot-100", "编辑 main-bot", "已配置", "数字分身",
		"分身模式", "只读", "可操作", "离线降级", "转普通助手", "直接失败", "固定映射用户",
	} {
		if !tt.HasText(text) {
			t.Errorf("view has no %q; texts: %q", text, tt.Texts())
		}
	}
	if draft := a.store.Snapshot().Channels.Draft.Account; draft.AllowedIDs != "user-1" ||
		draft.DefaultAgent != "main" || !draft.SecretConfigured ||
		draft.Mode != api.DigitalTwinModeRead || draft.FixedUser != "employee-1" {
		t.Fatalf("wxcom draft = %+v", draft)
	}
}

func TestChannelViewKeepsInspectorVisibleAtMinimumWindow(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value: api.ChannelsValue{Channels: api.Channels{
			WxCom: api.WxComChannel{
				Enabled: true,
				Accounts: map[string]api.WxComAccount{
					"main-bot": {Enabled: true, BotID: "bot-100", DefaultAgent: "main"},
				},
			},
		}},
		AgentOptions: []string{"main"},
	})
	a.store.SetPage(state.PageChannels)
	tt := ui.NewTester(a.view, 760, 520)
	tt.Frame()
	rect, ok := tt.Find("编辑 main-bot")
	if !ok || rect.W <= 0 || rect.H <= 0 {
		t.Fatalf("channel inspector is not visible at minimum window: %+v, found=%v", rect, ok)
	}
}

func TestChannelsValueWritesSecretsAndPreservesAdvancedFields(t *testing.T) {
	page := state.ChannelPage{
		ConfiguredSecrets: map[string]bool{
			"channels.feishu.app_secret":          true,
			"channels.wxcom.accounts.main.secret": true,
			"channels.telegram.token":             true,
		},
		Draft: state.ChannelsDraft{
			Value: api.ChannelsValue{Channels: api.Channels{
				WxCom: api.WxComChannel{
					Enabled: true,
					Accounts: map[string]api.WxComAccount{
						"main": {
							Enabled:      true,
							BotID:        "bot-1",
							WSURL:        "wss://custom.example.com",
							MaxReconnect: 7,
							DigitalTwin: &api.DigitalTwin{
								Enabled: true,
								Mode:    api.DigitalTwinModeAction,
							},
						},
					},
				},
				Feishu: api.FeishuChannel{AppSecret: "feishu-new"},
			}},
			Account: state.WxComAccountDraft{
				OriginalID:       "main",
				ID:               "main",
				Enabled:          true,
				BotID:            "bot-1",
				Secret:           "wxcom-new",
				SecretConfigured: true,
				DigitalTwin:      true,
				Mode:             api.DigitalTwinModeAction,
			},
			ClearSecrets: map[string]bool{
				"channels.telegram.token": true,
			},
		},
	}
	value, secrets, clearSecrets := channelsValue(page)
	if secrets["channels.feishu.app_secret"] != "feishu-new" ||
		secrets["channels.wxcom.accounts.main.secret"] != "wxcom-new" {
		t.Fatalf("secrets = %+v", secrets)
	}
	if len(clearSecrets) != 1 || clearSecrets[0] != "channels.telegram.token" {
		t.Fatalf("clear secrets = %q", clearSecrets)
	}
	account := value.Channels.WxCom.Accounts["main"]
	if account.Secret != "" || account.WSURL != "wss://custom.example.com" ||
		account.MaxReconnect != 7 || value.Channels.Feishu.AppSecret != "" ||
		account.DigitalTwin == nil || account.DigitalTwin.Mode != api.DigitalTwinModeAction {
		t.Fatalf("value leaked or lost fields: %+v", value)
	}
}

func TestChannelViewPersistsDigitalTwinActionMode(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value: api.ChannelsValue{Channels: api.Channels{
			WxCom: api.WxComChannel{
				Enabled: true,
				Accounts: map[string]api.WxComAccount{
					"main-bot": {
						Enabled:      true,
						BotID:        "bot-100",
						DefaultAgent: "main",
						DigitalTwin: &api.DigitalTwin{
							Enabled: true,
							Mode:    api.DigitalTwinModeRead,
						},
					},
				},
			},
		}},
		AgentOptions:   []string{"main"},
		ChannelOptions: []string{"wxcom", "wxcom:main-bot"},
	})
	a.store.SetPage(state.PageChannels)
	tt := ui.NewTester(a.view, 1120, 760)
	if err := tt.Click("可操作"); err != nil {
		t.Fatal(err)
	}
	page := a.store.Snapshot().Channels
	if page.Draft.Account.Mode != api.DigitalTwinModeAction {
		t.Fatalf("可操作没有写回账号草稿: %+v", page.Draft.Account)
	}
	value, _, _ := channelsValue(page)
	if got := value.Channels.WxCom.Accounts["main-bot"].DigitalTwin; got == nil ||
		got.Mode != api.DigitalTwinModeAction {
		t.Fatalf("保存值丢失分身模式: %+v", got)
	}
}

func TestChannelViewPersistsDigitalTwinOfflineFallback(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value: api.ChannelsValue{Channels: api.Channels{
			WxCom: api.WxComChannel{
				Enabled: true,
				Accounts: map[string]api.WxComAccount{
					"main-bot": {
						Enabled:      true,
						BotID:        "bot-100",
						DefaultAgent: "main",
						DigitalTwin: &api.DigitalTwin{
							Enabled: true,
							Mode:    api.DigitalTwinModeRead,
						},
					},
				},
			},
		}},
		AgentOptions:   []string{"main"},
		ChannelOptions: []string{"wxcom", "wxcom:main-bot"},
	})
	a.store.SetPage(state.PageChannels)
	tt := ui.NewTester(a.view, 1120, 760)
	if page := a.store.Snapshot().Channels; page.Draft.Account.OfflineFallback != api.DigitalTwinOfflineFallbackAgent {
		t.Fatalf("未配置离线降级时草稿应默认转普通助手: %+v", page.Draft.Account)
	}
	if err := tt.Click("直接失败"); err != nil {
		t.Fatal(err)
	}
	page := a.store.Snapshot().Channels
	if page.Draft.Account.OfflineFallback != api.DigitalTwinOfflineFallbackFail {
		t.Fatalf("直接失败没有写回账号草稿: %+v", page.Draft.Account)
	}
	value, _, _ := channelsValue(page)
	if got := value.Channels.WxCom.Accounts["main-bot"].DigitalTwin; got == nil ||
		got.OfflineFallback != api.DigitalTwinOfflineFallbackFail {
		t.Fatalf("保存值丢失离线降级方式: %+v", got)
	}
}

func TestChannelViewPersistsDigitalTwinFixedUser(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value: api.ChannelsValue{Channels: api.Channels{
			WxCom: api.WxComChannel{
				Enabled: true,
				Accounts: map[string]api.WxComAccount{
					"main-bot": {
						Enabled:      true,
						BotID:        "bot-100",
						DefaultAgent: "main",
						DigitalTwin: &api.DigitalTwin{
							Enabled: true,
							Mode:    api.DigitalTwinModeRead,
						},
					},
				},
			},
		}},
		AgentOptions:   []string{"main"},
		ChannelOptions: []string{"wxcom", "wxcom:main-bot"},
	})
	a.store.SetPage(state.PageChannels)
	tt := ui.NewTester(a.view, 1120, 1400)
	tt.Frame()
	if err := tt.Click("固定映射用户"); err != nil {
		t.Fatal(err)
	}
	tt.Type("employee-1")
	page := a.store.Snapshot().Channels
	if page.Draft.Account.FixedUser != "employee-1" {
		t.Fatalf("固定映射用户没有写回账号草稿: %+v", page.Draft.Account)
	}
	value, _, _ := channelsValue(page)
	if got := value.Channels.WxCom.Accounts["main-bot"].DigitalTwin; got == nil ||
		got.FixedUser != "employee-1" {
		t.Fatalf("保存值丢失固定映射用户: %+v", got)
	}
}

func TestChannelSaveRejectsDuplicateNewAccount(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value: api.ChannelsValue{Channels: api.Channels{
			WxCom: api.WxComChannel{
				Enabled: true,
				Accounts: map[string]api.WxComAccount{
					"main": {Enabled: true},
				},
			},
		}},
	})
	a.store.SetPage(state.PageChannels)
	a.store.NewWxComAccount()
	a.store.UpdateChannelsDraft(state.ChannelsDraft{
		Value:   a.store.Snapshot().Channels.Draft.Value,
		Account: state.WxComAccountDraft{New: true, ID: "main"},
	})
	tt := ui.NewTester(a.view, 1120, 760)
	if err := tt.Click("保存候选"); err != nil {
		t.Fatal(err)
	}
	page := a.store.Snapshot().Channels
	if !strings.Contains(page.Err, "config_invalid") ||
		len(page.FieldErrors) != 1 ||
		page.FieldErrors[0].Message != "账号 ID 已存在" {
		t.Fatalf("duplicate account error = %+v", page)
	}
}

func TestChannelViewRendersBindingFieldError(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value: api.ChannelsValue{Channels: api.Channels{
			ThreadBindings: []api.ThreadBinding{{
				SessionKey:    "telegram:chat-1",
				TargetChannel: "missing",
				TargetAgent:   "main",
			}},
		}},
	})
	a.store.SetPage(state.PageChannels)
	a.store.BeginChannelAction()
	a.store.FailChannelAction(&api.APIError{
		Status:  http.StatusUnprocessableEntity,
		Code:    "config_invalid",
		Message: "配置校验失败",
		Fields: []api.ErrorField{{
			Path:    "channels.thread_bindings[0].target_channel",
			Message: `channel "missing" is not enabled or defined`,
		}},
	})
	tt := ui.NewTester(a.view, 1120, 760)
	if !tt.HasText("config_invalid") ||
		!tt.HasText(`channels.thread_bindings[0].target_channel: channel "missing" is not enabled or defined`) {
		t.Fatalf("binding field error is missing: %q", tt.Texts())
	}
}

func TestBindingDraftAddUpdateAndDelete(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value:           api.ChannelsValue{},
	})
	a.store.NewBinding()
	page := a.store.Snapshot().Channels
	if len(page.Draft.Value.Channels.ThreadBindings) != 1 || !page.Dirty {
		t.Fatalf("new binding = %+v", page)
	}
	draft := page.Draft
	draft.Value.Channels.ThreadBindings[0] = api.ThreadBinding{
		SessionKey:    "telegram:chat-1",
		TargetChannel: "telegram",
		TargetAgent:   "main",
		Priority:      5,
	}
	a.store.UpdateChannelsDraft(draft)
	if binding := a.store.Snapshot().Channels.Draft.Value.Channels.ThreadBindings[0]; binding.Priority != 5 {
		t.Fatalf("binding = %+v", binding)
	}
	a.store.DeleteBinding(0)
	page = a.store.Snapshot().Channels
	if len(page.Draft.Value.Channels.ThreadBindings) != 0 || page.SelectedBinding != -1 {
		t.Fatalf("binding was not deleted: %+v", page)
	}
}

func TestRuntimeViewShowsGroupsNumbersAndSecrets(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedRuntime(a, api.RuntimeSnapshot{
		ActiveRevision:  23,
		RunningRevision: 22,
		Value: api.RuntimeValue{
			WebSocket: &api.WebSocket{
				Enabled:       true,
				Host:          "127.0.0.1",
				Port:          8765,
				Path:          "/ws",
				ReadTimeout:   60,
				WriteTimeout:  10,
				MaxClients:    100,
				MaxUploadSize: 50 << 20,
				FileTTL:       86400,
				PageRouter: &api.PageRouter{
					Enabled:    true,
					Model:      "decision-model-preview",
					Timeout:    8,
					MaxActions: 40,
					APIKey:     "[REDACTED]",
				},
			},
			Delegation: &api.Delegation{Enabled: true},
			TwinRunner: &api.TwinRunner{
				Enabled:               true,
				BaseURL:               "http://127.0.0.1:8770",
				Secret:                "[REDACTED]",
				ReadyTimeoutSeconds:   12,
				RequestTimeoutSeconds: 14,
				IdleCloseSeconds:      900,
			},
			MCPServer: &api.MCPServerConfig{
				Name:         "buibui",
				Port:         9090,
				BaseURL:      "http://localhost",
				Issuer:       "https://localhost",
				Audience:     "http://127.0.0.1:9090",
				ClientID:     "mcp-client",
				ClientSecret: "[REDACTED]",
			},
			DockerImage: "codex:latest",
		},
		ConfiguredSecrets: []string{
			"websocket.page_router.api_key",
			"twin_runner.secret",
			"mcp_server.clientSecret",
		},
	})
	a.store.SetPage(state.PageRuntime)
	tt := ui.NewTester(a.view, 1120, 1400)
	for _, text := range []string{
		"运行参数", "WebSocket", "基础配置", "Docker 镜像", "数字分身", "页面路由", "MCP Server",
		"数字分身 Runner", "服务端兜底", "服务端 Base URL", "服务端 Secret",
		"Ready 超时（秒）", "控制超时（秒）", "空闲关闭（秒）",
		"单文件上限（MB）", "最大连接数", "最大动作数", "客户端 ID", "SSO客户端密钥", "已配置", "待重启",
	} {
		if !tt.HasText(text) {
			t.Errorf("view has no %q; texts: %q", text, tt.Texts())
		}
	}
	if tt.HasText("Allowed Channels") {
		t.Fatalf("数字分身不应再显示来源白名单: %q", tt.Texts())
	}
	page := a.store.Snapshot().Runtime
	if page.Draft.Value.DockerImage != "codex:latest" ||
		page.Draft.Value.WebSocket.PageRouter.APIKey != "" ||
		page.Draft.Value.TwinRunner == nil ||
		!page.Draft.Value.TwinRunner.Enabled ||
		page.Draft.Value.TwinRunner.BaseURL != "http://127.0.0.1:8770" ||
		page.Draft.Value.TwinRunner.Secret != "" ||
		page.Draft.Value.TwinRunner.ReadyTimeoutSeconds != 12 ||
		page.Draft.Value.TwinRunner.RequestTimeoutSeconds != 14 ||
		page.Draft.Value.TwinRunner.IdleCloseSeconds != 900 ||
		page.Draft.Value.MCPServer.ClientSecret != "" {
		t.Fatalf("runtime draft retained redacted secrets or lost twin runner: %+v", page.Draft.Value)
	}
}

func TestRuntimeValueWritesSecretsAndClears(t *testing.T) {
	page := state.RuntimePage{
		Draft: state.RuntimeDraft{
			Value: api.RuntimeValue{
				WebSocket: &api.WebSocket{
					PageRouter: &api.PageRouter{APIKey: "new-api-key"},
				},
				TwinRunner: &api.TwinRunner{
					Secret:                "new-runner-secret",
					ReadyTimeoutSeconds:   10,
					RequestTimeoutSeconds: 15,
					IdleCloseSeconds:      600,
				},
				MCPServer: &api.MCPServerConfig{ClientSecret: "new-client-secret"},
			},
			ClearSecrets: map[string]bool{
				"websocket.page_router.api_key": false,
			},
		},
	}
	value, secrets, clearSecrets := runtimeValue(page)
	if secrets["websocket.page_router.api_key"] != "new-api-key" ||
		secrets["twin_runner.secret"] != "new-runner-secret" ||
		secrets["mcp_server.clientSecret"] != "new-client-secret" {
		t.Fatalf("secrets = %+v", secrets)
	}
	if value.WebSocket.PageRouter.APIKey != "" ||
		value.TwinRunner == nil ||
		value.TwinRunner.Secret != "" ||
		value.MCPServer.ClientSecret != "" {
		t.Fatalf("runtime value leaked secrets: %+v", value)
	}
	if len(clearSecrets) != 0 {
		t.Fatalf("clear secrets = %q", clearSecrets)
	}

	clearPage := state.RuntimePage{
		Draft: state.RuntimeDraft{
			Value: api.RuntimeValue{WebSocket: &api.WebSocket{PageRouter: &api.PageRouter{}}},
			ClearSecrets: map[string]bool{
				"websocket.page_router.api_key": true,
			},
		},
	}
	_, _, cleared := runtimeValue(clearPage)
	if len(cleared) != 1 || cleared[0] != "websocket.page_router.api_key" {
		t.Fatalf("cleared secrets = %q", cleared)
	}
}

func TestSecretInputsMarkChannelAndRuntimeDirty(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value:           api.ChannelsValue{},
	})
	draft := a.store.Snapshot().Channels.Draft
	draft.Value.Channels.Feishu.AppSecret = "new-secret"
	a.store.UpdateChannelsDraft(draft)
	if !a.store.Snapshot().Channels.Dirty {
		t.Fatal("channel secret input did not mark draft dirty")
	}

	a.store.SetPage(state.PageRuntime)
	seedRuntime(a, api.RuntimeSnapshot{
		ActiveRevision:  23,
		RunningRevision: 23,
		Value: api.RuntimeValue{
			WebSocket:  &api.WebSocket{PageRouter: &api.PageRouter{}},
			TwinRunner: &api.TwinRunner{},
			MCPServer:  &api.MCPServerConfig{},
		},
	})
	runtimeDraft := a.store.Snapshot().Runtime.Draft
	runtimeDraft.Value.WebSocket.PageRouter.APIKey = "new-api-key"
	a.store.UpdateRuntimeDraft(runtimeDraft)
	if !a.store.Snapshot().Runtime.Dirty {
		t.Fatal("runtime page router secret input did not mark draft dirty")
	}
	a.store.DiscardRuntimeDraft()
	runtimeDraft = a.store.Snapshot().Runtime.Draft
	runtimeDraft.Value.WebSocket.PageRouter.APIKey = "another-api-key"
	a.store.UpdateRuntimeDraft(runtimeDraft)
	if !a.store.Snapshot().Runtime.Dirty {
		t.Fatal("runtime secret input did not mark draft dirty")
	}
}

func TestChannelDraftStaysCleanWithAdvancedAccountFields(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value: api.ChannelsValue{Channels: api.Channels{
			WxCom: api.WxComChannel{
				Enabled: true,
				Accounts: map[string]api.WxComAccount{
					"main": {
						Enabled:           true,
						BotID:             "bot-1",
						WSURL:             "wss://custom.example.com",
						HeartbeatInterval: 30,
						MaxReconnect:      5,
						DigitalTwin: &api.DigitalTwin{
							Enabled: true,
						},
					},
				},
			},
		}},
	})
	a.store.SelectWxComAccount("main")
	if a.store.Snapshot().Channels.Dirty {
		t.Fatal("advanced account fields marked the loaded draft dirty")
	}
	draft := a.store.Snapshot().Channels.Draft
	draft.Value.Channels.Telegram.Enabled = true
	a.store.UpdateChannelsDraft(draft)
	draft.Value.Channels.Telegram.Enabled = false
	a.store.UpdateChannelsDraft(draft)
	if a.store.Snapshot().Channels.Dirty {
		t.Fatal("reverting a channel field left the draft dirty")
	}
}

func TestChannelTabEditsReachStore(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value:           api.ChannelsValue{},
		AgentOptions:    []string{"main"},
	})
	a.store.SetPage(state.PageChannels)
	a.store.SetChannelTab(1)
	tt := ui.NewTester(a.view, 1120, 760)
	tt.Frame()
	if err := tt.Click("App ID"); err != nil {
		t.Fatal(err)
	}
	tt.Type("cli_abc")
	page := a.store.Snapshot().Channels
	if page.Draft.Value.Channels.Feishu.AppID != "cli_abc" || !page.Dirty {
		t.Fatalf("feishu edit did not reach store: %+v", page.Draft.Value.Channels.Feishu)
	}
}

func TestWxComInspectorEditsReachStore(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value: api.ChannelsValue{Channels: api.Channels{
			WxCom: api.WxComChannel{
				Enabled: true,
				Accounts: map[string]api.WxComAccount{
					"main": {Enabled: true, BotID: "bot-1", DefaultAgent: "main"},
				},
			},
		}},
		AgentOptions: []string{"main"},
	})
	a.store.SetPage(state.PageChannels)
	tt := ui.NewTester(a.view, 1120, 760)
	if err := tt.Click("授权账户"); err != nil {
		t.Fatal(err)
	}
	tt.Type("user-9")
	page := a.store.Snapshot().Channels
	if !strings.Contains(page.Draft.Account.AllowedIDs, "user-9") || !page.Dirty {
		t.Fatalf("wxcom inspector edit did not reach store: %+v", page.Draft.Account)
	}
}

func TestRuntimeFormEditsReachStore(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedRuntime(a, api.RuntimeSnapshot{
		ActiveRevision:  23,
		RunningRevision: 23,
		Value: api.RuntimeValue{
			WebSocket:  &api.WebSocket{PageRouter: &api.PageRouter{Model: "decision-model-preview"}},
			TwinRunner: &api.TwinRunner{ReadyTimeoutSeconds: 10, RequestTimeoutSeconds: 15},
			MCPServer:  &api.MCPServerConfig{},
		},
	})
	a.store.SetPage(state.PageRuntime)
	tt := ui.NewTester(a.view, 1120, 1800)
	tt.Frame()
	if err := tt.Click("模型"); err != nil {
		t.Fatal(err)
	}
	tt.Type("-test")
	if err := tt.Click("Docker 镜像"); err != nil {
		t.Fatal(err)
	}
	tt.Type("codex:test")
	if err := tt.Click("空闲关闭（秒）"); err != nil {
		t.Fatal(err)
	}
	tt.Type("9")
	page := a.store.Snapshot().Runtime
	if !strings.Contains(page.Draft.Value.WebSocket.PageRouter.Model, "-test") ||
		page.Draft.Value.DockerImage != "codex:test" ||
		page.Draft.Value.TwinRunner.IdleCloseSeconds == 600 ||
		!page.Dirty {
		t.Fatalf("runtime edit did not reach store: %+v", page.Draft.Value)
	}
}

func TestRuntimeViewSavesTwinRunnerTimeouts(t *testing.T) {
	key := bytes.Repeat([]byte{0x67}, 32)
	type saveBody struct {
		Value        api.RuntimeValue  `json:"value"`
		Secrets      map[string]string `json:"secrets"`
		ClearSecrets []string          `json:"clear_secrets"`
		Note         string            `json:"note"`
	}
	var saved []saveBody
	revision := uint64(7)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/admin/v1/config/runtime" {
			http.NotFound(w, r)
			return
		}
		var body saveBody
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode runtime body: %v", err)
		}
		saved = append(saved, body)
		revision++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"revision":        revision,
			"activeRevision":  7,
			"runningRevision": 7,
			"pendingRestart":  true,
		}})
	}))
	defer server.Close()

	a := testApp(api.Overview{}, nil)
	a.newClient = func(context.Context) (*api.Client, error) {
		return api.New(server.URL, key)
	}
	seedRuntime(a, api.RuntimeSnapshot{
		ActiveRevision:  7,
		RunningRevision: 7,
		WorkingRevision: 7,
		Value: api.RuntimeValue{
			WebSocket:  &api.WebSocket{PageRouter: &api.PageRouter{}},
			TwinRunner: &api.TwinRunner{ReadyTimeoutSeconds: 10, RequestTimeoutSeconds: 15, IdleCloseSeconds: 600},
			MCPServer:  &api.MCPServerConfig{},
		},
	})
	a.store.SetPage(state.PageRuntime)
	tt := ui.NewTester(a.view, 1120, 1800)
	if !tt.HasText("数字分身 Runner") || !tt.HasText("空闲关闭（秒）") {
		t.Fatalf("runtime view lacks twin runner fields: %q", tt.Texts())
	}

	draft := a.store.Snapshot().Runtime.Draft
	draft.Value.TwinRunner.Enabled = true
	draft.Value.TwinRunner.BaseURL = "http://127.0.0.1:8770"
	draft.Value.TwinRunner.Secret = "runner-secret"
	draft.Value.TwinRunner.ReadyTimeoutSeconds = 11
	draft.Value.TwinRunner.RequestTimeoutSeconds = 13
	draft.Value.TwinRunner.IdleCloseSeconds = 900
	a.store.UpdateRuntimeDraft(draft)
	tt.Frame()
	if err := tt.Click("保存候选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return a.store.Snapshot().Runtime.CandidateRevision == 8
	})
	if len(saved) != 1 {
		t.Fatalf("saved request count = %d, want 1", len(saved))
	}
	first := saved[0]
	if first.Value.TwinRunner == nil ||
		!first.Value.TwinRunner.Enabled ||
		first.Value.TwinRunner.BaseURL != "http://127.0.0.1:8770" ||
		first.Value.TwinRunner.Secret != "" ||
		first.Value.TwinRunner.ReadyTimeoutSeconds != 11 ||
		first.Value.TwinRunner.RequestTimeoutSeconds != 13 ||
		first.Value.TwinRunner.IdleCloseSeconds != 900 ||
		first.Secrets["twin_runner.secret"] != "runner-secret" ||
		len(first.ClearSecrets) != 0 {
		t.Fatalf("save body = %+v", first)
	}
}

func TestChannelSaveDropsDeletedAccountSecretStatus(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value: api.ChannelsValue{Channels: api.Channels{
			WxCom: api.WxComChannel{
				Enabled: true,
				Accounts: map[string]api.WxComAccount{
					"main": {Enabled: true, BotID: "bot-1"},
				},
			},
		}},
		ConfiguredSecrets: []string{"channels.wxcom.accounts.main.secret"},
	})
	a.store.DeleteWxComAccount("main")
	page := a.store.Snapshot().Channels
	value, secrets, clearSecrets := channelsValue(page)
	a.store.FinishChannelsSave(api.ModuleSaveResult{
		Revision:        22,
		ActiveRevision:  21,
		RunningRevision: 21,
	}, value, secrets, clearSecrets, "")
	if a.store.Snapshot().Channels.ConfiguredSecrets["channels.wxcom.accounts.main.secret"] {
		t.Fatal("deleted account kept a configured Secret status")
	}
}

func TestChannelDeleteSavesCandidateRevision(t *testing.T) {
	key := bytes.Repeat([]byte{0x64}, 32)
	var saveBody struct {
		Value api.ChannelsValue `json:"value"`
		Note  string            `json:"note"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPut || r.URL.Path != "/admin/v1/config/channels" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("If-Match"); got != `"21"` {
			t.Errorf("If-Match = %q", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&saveBody); err != nil {
			t.Errorf("decode channels body: %v", err)
		}
		io.WriteString(w, `{"data":{"revision":22,"activeRevision":21,"runningRevision":21,"pendingRestart":false}}`)
	}))
	defer server.Close()

	a := testApp(api.Overview{}, nil)
	a.newClient = func(context.Context) (*api.Client, error) {
		return api.New(server.URL, key)
	}
	seedChannels(a, api.ChannelsSnapshot{
		ActiveRevision:  21,
		RunningRevision: 21,
		Value: api.ChannelsValue{Channels: api.Channels{
			WxCom: api.WxComChannel{
				Enabled: true,
				Accounts: map[string]api.WxComAccount{
					"main": {Enabled: true, BotID: "bot-1"},
				},
			},
		}},
	})
	a.store.SetPage(state.PageChannels)
	tt := ui.NewTester(a.view, 1120, 760)
	a.store.DeleteWxComAccount("main")
	draft := a.store.Snapshot().Channels.Draft
	draft.Note = "remove account"
	a.store.UpdateChannelsDraft(draft)
	tt.Frame()
	if err := tt.Click("保存候选"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return a.store.Snapshot().Channels.CandidateRevision == 22
	})
	if len(saveBody.Value.Channels.WxCom.Accounts) != 0 ||
		saveBody.Note != "remove account" {
		t.Fatalf("channel save body = %+v", saveBody)
	}
}

func TestChannelAndRuntimeSaveRequireLoadedConfig(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	called := false
	a.newClient = func(context.Context) (*api.Client, error) {
		called = true
		return nil, errors.New("client should not be created")
	}
	a.store.SetPage(state.PageChannels)
	a.saveChannels()
	a.store.SetPage(state.PageRuntime)
	a.saveRuntime()
	if called {
		t.Fatal("save without loaded config created an API client")
	}
	if a.store.Snapshot().Channels.Busy || a.store.Snapshot().Runtime.Busy {
		t.Fatal("save without loaded config entered busy state")
	}
}

func TestRuntimeViewUsesRuntimeErrorTitle(t *testing.T) {
	a := testApp(api.Overview{}, nil)
	seedRuntime(a, api.RuntimeSnapshot{
		ActiveRevision:  23,
		RunningRevision: 23,
		Value: api.RuntimeValue{
			WebSocket: &api.WebSocket{PageRouter: &api.PageRouter{}},
			MCPServer: &api.MCPServerConfig{},
		},
	})
	a.store.SetPage(state.PageRuntime)
	a.store.BeginRuntimeAction()
	a.store.FailRuntimeAction(&api.APIError{
		Status:  http.StatusUnprocessableEntity,
		Code:    "config_invalid",
		Message: "配置校验失败",
		Fields: []api.ErrorField{{
			Path:    "websocket.port",
			Message: "port is invalid",
		}},
	})
	tt := ui.NewTester(a.view, 1120, 1400)
	if !tt.HasText("运行参数操作失败") || tt.HasText("Channel 配置操作失败") {
		t.Fatalf("runtime error banner title is wrong: %q", tt.Texts())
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

func seedProviders(a *app, snapshot api.ProvidersSnapshot) {
	if !a.store.BeginProvidersLoad() {
		panic("provider load already in progress")
	}
	a.store.FinishProviders(snapshot, nil)
}

func seedMCP(a *app, snapshot api.MCPSnapshot) {
	if !a.store.BeginMCPLoad() {
		panic("MCP load already in progress")
	}
	a.store.FinishMCP(snapshot, nil)
}

func seedMappings(a *app, snapshot api.UserMappingsSnapshot) {
	if !a.store.BeginMappingsLoad() {
		panic("mapping load already in progress")
	}
	a.store.FinishMappings(snapshot, nil)
}

func seedChannels(a *app, snapshot api.ChannelsSnapshot) {
	if !a.store.BeginChannelsLoad() {
		panic("channel load already in progress")
	}
	a.store.FinishChannels(snapshot, nil)
}

func seedTasks(a *app, snapshot api.TasksSnapshot) {
	if !a.store.BeginTasksLoad() {
		panic("task load already in progress")
	}
	a.store.FinishTasks(snapshot, nil)
}

func seedRuntime(a *app, snapshot api.RuntimeSnapshot) {
	if !a.store.BeginRuntimeLoad() {
		panic("runtime load already in progress")
	}
	a.store.FinishRuntime(snapshot, nil)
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
