package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/kinwyb/buibuiCodex/config-admin/internal/api"
	"github.com/kinwyb/buibuiCodex/config-admin/internal/state"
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
